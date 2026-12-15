package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/logging"
	"easybackup/internal/restic"
	"easybackup/internal/secrets"
)

// testTimeout 是测试连接的超时。restic 连不上 S3 端点时会一直重试，不能等它自己结束（docs/03 §2.4）。
const testTimeout = 30 * time.Second

// Service 管理存储：增删改查、测试连接、令牌写回。
type Service struct {
	db      *db.DB
	box     *secrets.Box
	sec     *logging.Secrets
	engines Engines
	runner  *restic.Runner
	log     *slog.Logger
	now     func() time.Time

	// tokenMu 串行化 rclone 令牌的写回：同一个存储同一时间只运行一个操作由调度器保证（docs/03 §5.2），
	// 这里只保证读改写数据库时不交错
	tokenMu sync.Mutex
}

func NewService(d *db.DB, box *secrets.Box, sec *logging.Secrets, e Engines, runner *restic.Runner, log *slog.Logger) *Service {
	return &Service{db: d, box: box, sec: sec, engines: e, runner: runner, log: log, now: time.Now}
}

func secretAAD(id string) []byte { return secrets.AAD("storages", id, "secret") }

func (s *Service) decode(row store.Storage) (*Storage, error) {
	st := &Storage{ID: row.ID, Name: row.Name, Type: row.Type, BasePath: row.BasePath, Proxy: row.Proxy, TPSLimit: row.TpsLimit,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	if err := json.Unmarshal([]byte(row.ConfigJson), &st.Config); err != nil {
		return nil, fmt.Errorf("storage %s config: %w", row.ID, err)
	}
	plain, err := s.box.Open(row.SecretEnc, secretAAD(row.ID))
	if err != nil {
		return nil, fmt.Errorf("storage %s: %w", row.ID, err)
	}
	if err := json.Unmarshal(plain, &st.Secret); err != nil {
		return nil, fmt.Errorf("storage %s secret: %w", row.ID, err)
	}
	s.register(st)
	return st, nil
}

// register 登记这个存储的凭据，日志里出现时替换掉（docs/03 §13）。
func (s *Service) register(st *Storage) {
	if s.sec == nil {
		return
	}
	s.sec.Add(st.Secret.SecretKey, st.Secret.Password)
	if st.Type == TypeRclone {
		// 整段配置里可能有 token、client_secret、pass 等，逐个值登记
		for _, line := range strings.Split(st.Secret.Rclone, "\n") {
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) != "type" {
				s.sec.Add(strings.TrimSpace(v))
			}
		}
	}
}

// List 返回全部存储和每个存储被多少个仓库使用。
func (s *Service) List(ctx context.Context) ([]*Storage, map[string]int64, error) {
	rows, err := s.db.Queries().ListStorages(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := make([]*Storage, 0, len(rows))
	for _, r := range rows {
		st, err := s.decode(r)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, st)
	}
	counts, err := s.usage(ctx)
	return out, counts, err
}

func (s *Service) usage(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.Queries().CountRepositoriesByStorage(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]int64, len(rows))
	for _, r := range rows {
		m[r.StorageID] = r.N
	}
	return m, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Storage, error) {
	row, err := s.db.Queries().GetStorage(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.decode(row)
}

// Create 校验并保存新的存储。
func (s *Service) Create(ctx context.Context, st *Storage) (*Storage, error) {
	if err := st.normalize(); err != nil {
		return nil, err
	}
	st.ID = uuid.NewString()
	cfg, secret, err := st.marshal()
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	err = s.db.Queries().CreateStorage(ctx, store.CreateStorageParams{
		ID: st.ID, Name: st.Name, Type: st.Type, ConfigJson: string(cfg), SecretEnc: s.box.Seal(secret, secretAAD(st.ID)),
		BasePath: st.BasePath, Proxy: st.Proxy, TpsLimit: st.TPSLimit, CreatedAt: now, UpdatedAt: now,
	})
	if isUnique(err) {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	st.CreatedAt, st.UpdatedAt = now, now
	s.register(st)
	return st, nil
}

// Merge 用 update 覆盖 cur：类型不能改；没有填的敏感字段保持原值（docs/03 §12“只写不读”）。
func Merge(cur, update *Storage) (*Storage, error) {
	if update.Type != "" && update.Type != cur.Type {
		return nil, invalid("type", "type cannot be changed")
	}
	out := *update
	out.ID, out.Type, out.CreatedAt = cur.ID, cur.Type, cur.CreatedAt
	if out.Secret.SecretKey == "" {
		out.Secret.SecretKey = cur.Secret.SecretKey
	}
	if out.Secret.Password == "" {
		out.Secret.Password = cur.Secret.Password
	}
	if out.Secret.Rclone == "" {
		out.Secret.Rclone = cur.Secret.Rclone
	}
	return &out, nil
}

// Update 修改存储。仓库地址由存储决定，修改 Endpoint、Bucket、基础路径会让已有仓库指向别处，
// 这种情况由调用方（界面）提示，这里不阻止：用户可能是在改正填错的地址。
func (s *Service) Update(ctx context.Context, id string, update *Storage) (*Storage, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := Merge(cur, update)
	if err != nil {
		return nil, err
	}
	if err := st.normalize(); err != nil {
		return nil, err
	}
	cfg, secret, err := st.marshal()
	if err != nil {
		return nil, err
	}
	st.UpdatedAt = s.now().UnixMilli()
	err = s.db.Queries().UpdateStorage(ctx, store.UpdateStorageParams{
		Name: st.Name, ConfigJson: string(cfg), SecretEnc: s.box.Seal(secret, secretAAD(id)),
		BasePath: st.BasePath, Proxy: st.Proxy, TpsLimit: st.TPSLimit, UpdatedAt: st.UpdatedAt, ID: id,
	})
	if isUnique(err) {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	s.register(st)
	return st, nil
}

// Delete 删除存储。还有仓库使用它时不能删除。
func (s *Service) Delete(ctx context.Context, id string) error {
	counts, err := s.usage(ctx)
	if err != nil {
		return err
	}
	if counts[id] > 0 {
		return ErrInUse.WithDetails(map[string]any{"repositories": counts[id]})
	}
	n, err := s.db.Queries().DeleteStorage(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Prepare 校验一个还没有保存的存储（测试连接用表单内容测试，不保存）。
// existingID 不为空时，没有填的敏感字段用这个存储的原值补上。
func (s *Service) Prepare(ctx context.Context, st *Storage, existingID string) (*Storage, error) {
	if existingID != "" {
		cur, err := s.Get(ctx, existingID)
		if err != nil {
			return nil, err
		}
		if st, err = Merge(cur, st); err != nil {
			return nil, err
		}
	}
	if err := st.normalize(); err != nil {
		return nil, err
	}
	s.register(st)
	return st, nil
}

// TestResult 是测试连接的结果。
type TestResult struct {
	OK bool
	// Message 是失败时 restic 和 rclone 的报错，原样显示（docs/03 §12）
	Message    string
	DurationMs int64
}

// Test 测试连接：对存储下一个随机的探测路径执行 restic cat config。退出码 10 说明地址、凭据、网络都正常（docs/03 §2.4）。
func (s *Service) Test(ctx context.Context, st *Storage) TestResult {
	start := s.now()
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	var last string
	runner := *s.runner
	runner.Stderr = func(line string) { last = line }
	sess, err := Connect(ctx, s.engines, &runner, st, probePath(), "probe-only-not-a-real-password", RepoOptions{})
	if err != nil {
		return TestResult{Message: err.Error()}
	}
	defer sess.Close()
	err = sess.Repo.Probe(ctx)
	res := TestResult{DurationMs: s.now().Sub(start).Milliseconds()}
	switch {
	case restic.ExitCode(err) == restic.ExitNoRepo:
		res.OK = true
	case errors.Is(err, restic.ErrCanceled) && ctx.Err() == context.DeadlineExceeded:
		res.Message = fmt.Sprintf("no response within %d seconds", int(testTimeout.Seconds()))
		if last != "" {
			res.Message += ": " + last
		}
	case err == nil:
		// 探测路径是随机的，按说不会已经有仓库；即使有，也说明连接正常
		res.OK = true
	default:
		res.Message = err.Error()
	}
	return res
}

// probePath 是测试连接用的随机路径，用完不留下任何东西：cat config 只读。
func probePath() string {
	b := make([]byte, 6)
	rand.Read(b)
	return ".easybackup-probe-" + hex.EncodeToString(b)
}

// SaveToken 把 rclone 刷新过的 OAuth 令牌加密写回数据库（docs/03 §2.3）。
func (s *Service) SaveToken(ctx context.Context, id, token string) error {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	st, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	text, err := WithToken(st.Secret.Rclone, token)
	if err != nil {
		return err
	}
	st.Secret.Rclone = text
	_, secret, err := st.marshal()
	if err != nil {
		return err
	}
	if err := s.db.Queries().UpdateStorageSecret(ctx, store.UpdateStorageSecretParams{
		SecretEnc: s.box.Seal(secret, secretAAD(id)), UpdatedAt: s.now().UnixMilli(), ID: id,
	}); err != nil {
		return err
	}
	s.register(st)
	s.log.Info("rclone token refreshed and saved", "storage", st.Name)
	return nil
}

// Engines 返回 restic、rclone 的位置，仓库服务连接时用。
func (s *Service) Engines() Engines { return s.engines }

// SetEngines 换掉 restic、rclone 的位置。测试用（替身 rclone）。
func (s *Service) SetEngines(e Engines) { s.engines = e }

// Runner 返回 restic 的启动器。
func (s *Service) Runner() *restic.Runner { return s.runner }

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
