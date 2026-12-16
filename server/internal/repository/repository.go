// Package repository 管理仓库（docs/03 §3）：检查、新建（初始化或连接已有的仓库）、选项、
// 自检、恢复凭据、统计和删除。仓库密码用主密钥加密后保存。
package repository

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/logging"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
	"easybackup/internal/secrets"
	"easybackup/internal/storage"
)

// 检查的结果（docs/03 §3.1）
const (
	ProbeEmpty         = "empty"          // 这个路径下还没有仓库，可以初始化
	ProbeExisting      = "existing"       // 已有仓库且密码正确，作为“连接已有仓库”
	ProbeWrongPassword = "wrong_password" // 已有仓库但密码不对
	ProbeError         = "error"          // 连不上、凭据错误等
)

// probeTimeout 是检查仓库的超时，和测试连接一样（docs/03 §2.4）。
const probeTimeout = 30 * time.Second

// 业务错误码
var (
	ErrNotFound      = apierr.NotFound("repository not found")
	ErrNameTaken     = apierr.New(http.StatusConflict, "repository_name_taken", "a repository with this name already exists")
	ErrPathTaken     = apierr.New(http.StatusConflict, "repository_path_taken", "this storage path is already added as a repository")
	ErrWrongPassword = apierr.New(http.StatusBadRequest, "repository_wrong_password", "a repository exists at this path but the password is wrong")
	ErrUnreachable   = apierr.New(http.StatusBadGateway, "repository_unreachable", "cannot reach the repository")
	ErrInUse         = apierr.New(http.StatusConflict, "repository_in_use", "repository is used by backup plans")
)

// Repo 是一个仓库（密码已解密）。
type Repo struct {
	ID               string
	Name             string
	StorageID        string
	Path             string
	Password         string
	ResticID         string
	Options          storage.RepoOptions
	PruneCron        string
	CheckCron        string
	CheckReadPercent int
	Stats            *restic.Stats
	StatsAt          *time.Time
	LastCheckAt      *time.Time
	LastCheckStatus  string
	KitDownloadedAt  *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Service 管理仓库。
type Service struct {
	db       *db.DB
	box      *secrets.Box
	sec      *logging.Secrets
	storages *storage.Service
	engine   *engine.Engine
	events   *events.Broker
	log      *slog.Logger
	now      func() time.Time
	// InstanceName 返回实例名，备份和自检时用作 --host（docs/03 §4.2）
	InstanceName func(ctx context.Context) string
	// Versions 是 restic、rclone 的版本，写进恢复凭据
	ResticVersion, RcloneVersion string

	roots    Roots
	schedule func(key, spec string, fn func()) error
	nextRun  func(key string) time.Time
}

func NewService(d *db.DB, box *secrets.Box, sec *logging.Secrets, st *storage.Service, eng *engine.Engine, ev *events.Broker, log *slog.Logger) *Service {
	return &Service{db: d, box: box, sec: sec, storages: st, engine: eng, events: ev, log: log, now: time.Now,
		InstanceName: func(context.Context) string { return "easybackup" }}
}

func passwordAAD(id string) []byte { return secrets.AAD("repositories", id, "password") }

func msPtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.UnixMilli(n.Int64).UTC()
	return &t
}

func (s *Service) decode(row store.Repository) (*Repo, error) {
	r := &Repo{
		ID: row.ID, Name: row.Name, StorageID: row.StorageID, Path: row.Path, ResticID: row.RepoID,
		PruneCron: row.PruneCron, CheckCron: row.CheckCron, CheckReadPercent: int(row.CheckReadPercent),
		StatsAt: msPtr(row.StatsAt), LastCheckAt: msPtr(row.LastCheckAt), LastCheckStatus: row.LastCheckStatus,
		KitDownloadedAt: msPtr(row.KitDownloadedAt), CreatedAt: time.UnixMilli(row.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC(),
	}
	if err := json.Unmarshal([]byte(row.OptionsJson), &r.Options); err != nil {
		return nil, fmt.Errorf("repository %s options: %w", row.ID, err)
	}
	if row.StatsJson != "" && row.StatsJson != "{}" {
		var st restic.Stats
		if err := json.Unmarshal([]byte(row.StatsJson), &st); err == nil {
			r.Stats = &st
		}
	}
	plain, err := s.box.Open(row.PasswordEnc, passwordAAD(row.ID))
	if err != nil {
		return nil, fmt.Errorf("repository %s: %w", row.ID, err)
	}
	r.Password = string(plain)
	if s.sec != nil {
		s.sec.Add(r.Password)
	}
	return r, nil
}

func (s *Service) List(ctx context.Context) ([]*Repo, error) {
	rows, err := s.db.Queries().ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Repo, 0, len(rows))
	for _, row := range rows {
		r, err := s.decode(row)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Repo, error) {
	row, err := s.db.Queries().GetRepository(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.decode(row)
}

// GeneratePassword 返回 32 个随机字符的仓库密码（docs/03 §3.1）。去掉了容易混淆的字符。
func GeneratePassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, 32)
	var b [1]byte
	limit := 256 - 256%len(alphabet)
	for i := range out {
		for {
			rand.Read(b[:])
			if int(b[0]) < limit {
				out[i] = alphabet[int(b[0])%len(alphabet)]
				break
			}
		}
	}
	return string(out)
}

func checkPassword(p string) error {
	if utf8.RuneCountInString(p) < 8 || len(p) > 256 {
		return apierr.BadRequest("password must be 8-256 characters").WithDetails(map[string]any{"field": "password"})
	}
	return nil
}

func checkOptions(o storage.RepoOptions) error {
	bad := func(field string) error {
		return apierr.BadRequest(field + " is out of range").WithDetails(map[string]any{"field": field})
	}
	switch {
	case o.LimitUploadKiB < 0 || o.LimitUploadKiB > 10_000_000:
		return bad("limitUploadKiB")
	case o.LimitDownloadKiB < 0 || o.LimitDownloadKiB > 10_000_000:
		return bad("limitDownloadKiB")
	case o.Connections < 0 || o.Connections > 64:
		return bad("connections")
	case o.PackSizeMiB < 0 || o.PackSizeMiB > 128:
		return bad("packSizeMiB")
	}
	return nil
}

// storageLock 给不进队列的同步操作（检查、新建）拿存储锁：配置里带 OAuth 令牌的存储同一时间只运行一个 rclone
// （docs/03 §2.3）。存储正忙时等到 ctx 结束，超时返回 ErrBusy。其他存储不用锁，返回空操作。
func (s *Service) storageLock(ctx context.Context, st *storage.Storage) (func(), error) {
	if !st.HasOAuthToken() {
		return func() {}, nil
	}
	release, ok := s.engine.Lock(ctx, "storage:"+st.ID)
	if !ok {
		return nil, ErrBusy
	}
	return release, nil
}

// session 准备一次对仓库的操作。
func (s *Service) session(ctx context.Context, st *storage.Storage, path, password string, opts storage.RepoOptions, runner *restic.Runner) (*storage.Session, error) {
	if runner == nil {
		runner = s.storages.Runner()
	}
	return storage.Connect(ctx, s.storages.Engines(), runner, st, path, password, opts)
}

// ProbeResult 是检查仓库的结果。
type ProbeResult struct {
	State    string
	Message  string
	RepoURL  string
	Defaults storage.RepoOptions
}

// Probe 检查存储下的一个路径：还没有仓库、已有仓库且密码正确、密码不对，还是连不上（docs/03 §3.1）。
func (s *Service) Probe(ctx context.Context, storageID, path, password string) (*ProbeResult, error) {
	st, err := s.storages.Get(ctx, storageID)
	if err != nil {
		return nil, err
	}
	p, err := storage.CleanPath(path)
	if err != nil {
		return nil, apierr.BadRequest(err.Error()).WithDetails(map[string]any{"field": "path"})
	}
	if err := checkPassword(password); err != nil {
		return nil, err
	}
	if s.sec != nil {
		s.sec.Add(password)
	}
	res := &ProbeResult{RepoURL: storage.RepoURL(st, p), Defaults: storage.DefaultRepoOptions(st.Type)}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	release, err := s.storageLock(ctx, st)
	if err != nil {
		return nil, err
	}
	defer release()
	sess, err := s.session(ctx, st, p, password, storage.RepoOptions{}, nil)
	if err != nil {
		return nil, err
	}
	defer s.closeSession(ctx, st, sess)
	err = sess.Repo.Probe(ctx)
	switch {
	case err == nil:
		res.State = ProbeExisting
	case restic.ExitCode(err) == restic.ExitNoRepo:
		res.State = ProbeEmpty
	case restic.ExitCode(err) == restic.ExitWrongPass:
		res.State = ProbeWrongPassword
		res.Message = err.Error()
	case errors.Is(err, restic.ErrCanceled) && ctx.Err() == context.DeadlineExceeded:
		res.State = ProbeError
		res.Message = fmt.Sprintf("no response within %d seconds", int(probeTimeout.Seconds()))
	default:
		res.State = ProbeError
		res.Message = err.Error()
	}
	return res, nil
}

// closeSession 关闭连接，rclone 刷新过 OAuth 令牌时写回（docs/03 §2.3）。
func (s *Service) closeSession(ctx context.Context, st *storage.Storage, sess *storage.Session) {
	if tok, err := sess.RefreshedToken(); err == nil && tok != "" {
		if err := s.storages.SaveToken(context.WithoutCancel(ctx), st.ID, tok); err != nil {
			s.log.Error("save refreshed rclone token", "storage", st.Name, "err", err)
		}
	}
	if err := sess.Close(); err != nil {
		s.log.Warn("remove temporary rclone config", "err", err)
	}
}

// CreateRequest 是新建仓库的参数。
type CreateRequest struct {
	Name      string
	StorageID string
	Path      string
	Password  string
	Options   *storage.RepoOptions
}

// Create 检查后初始化新仓库，或者连接已有的仓库（docs/03 §3.1）。返回仓库，以及它是不是新初始化的。
// 初始化和连接都是同步完成的（几秒）；自检由调用方另外放进队列。
func (s *Service) Create(ctx context.Context, req CreateRequest) (*Repo, bool, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return nil, false, apierr.BadRequest("name must be 1-64 characters").WithDetails(map[string]any{"field": "name"})
	}
	st, err := s.storages.Get(ctx, req.StorageID)
	if err != nil {
		return nil, false, err
	}
	p, err := storage.CleanPath(req.Path)
	if err != nil {
		return nil, false, apierr.BadRequest(err.Error()).WithDetails(map[string]any{"field": "path"})
	}
	if err := checkPassword(req.Password); err != nil {
		return nil, false, err
	}
	opts := storage.DefaultRepoOptions(st.Type)
	if req.Options != nil {
		opts = *req.Options
	}
	if err := checkOptions(opts); err != nil {
		return nil, false, err
	}
	if s.sec != nil {
		s.sec.Add(req.Password)
	}

	ctx2, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	release, err := s.storageLock(ctx2, st)
	if err != nil {
		return nil, false, err
	}
	defer release()
	sess, err := s.session(ctx2, st, p, req.Password, opts, nil)
	if err != nil {
		return nil, false, err
	}
	defer s.closeSession(ctx2, st, sess)
	created := false
	err = sess.Repo.Probe(ctx2)
	switch {
	case err == nil:
	case restic.ExitCode(err) == restic.ExitNoRepo:
		// 仓库格式用 restic 当前的默认版本（v2，支持压缩）
		if _, err := sess.Repo.Init(ctx2); err != nil {
			return nil, false, s.unreachable(st, err)
		}
		created = true
	case restic.ExitCode(err) == restic.ExitWrongPass:
		return nil, false, ErrWrongPassword
	default:
		return nil, false, s.unreachable(st, err)
	}
	resticID := s.readResticID(ctx2, sess)

	id := uuid.NewString()
	optsJSON, _ := json.Marshal(opts)
	now := s.now().UnixMilli()
	err = s.db.Queries().CreateRepository(ctx, store.CreateRepositoryParams{
		ID: id, Name: name, StorageID: st.ID, Path: p, PasswordEnc: s.box.Seal([]byte(req.Password), passwordAAD(id)),
		RepoID: resticID, OptionsJson: string(optsJSON), PruneCron: "0 3 * * 0", CheckCron: "0 3 * * 6",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "repositories.name"):
			return nil, false, ErrNameTaken
		case strings.Contains(err.Error(), "UNIQUE constraint failed"):
			return nil, false, ErrPathTaken
		}
		return nil, false, err
	}
	s.log.Info("repository added", "name", name, "storage", st.Name, "initialized", created)
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	s.scheduleRepo(r)
	// 连接已有仓库后读一次统计，界面上直接看得到占用和快照数
	go s.refreshStats(context.WithoutCancel(ctx), r)
	return r, created, nil
}

// readResticID 读 restic 的仓库 ID（cat config 里的 id）。读不到不影响新建，留空。
func (s *Service) readResticID(ctx context.Context, sess *storage.Session) string {
	c, err := sess.Repo.Config(ctx)
	if err != nil {
		return ""
	}
	return c.ID
}

func (s *Service) redact(msg string) string {
	if s.sec == nil {
		return logging.Redact(msg)
	}
	return s.sec.Redact(msg)
}

// unreachable 包装连不上仓库的错误。经 rclone 访问 WebDAV、OpenList 时，403 多半是账号没有写权限，
// 或者路径不在 OpenList 的挂载点下面，details.hint 给出这个提示，界面显示在报错下面。
func (s *Service) unreachable(st *storage.Storage, err error) error {
	details := map[string]any{"message": s.redact(err.Error())}
	if st != nil && strings.Contains(err.Error(), "403 Forbidden") {
		switch st.Type {
		case storage.TypeOpenList:
			details["hint"] = "openlist_forbidden"
		case storage.TypeWebDAV, storage.TypeRclone:
			details["hint"] = "webdav_forbidden"
		}
	}
	return ErrUnreachable.WithDetails(details)
}

// UpdateRequest 是修改仓库的参数：名称、选项、维护计划。存储和路径不能改（改了就是另一个仓库）。
type UpdateRequest struct {
	Name             string
	Options          storage.RepoOptions
	PruneCron        string
	CheckCron        string
	CheckReadPercent int
}

func (s *Service) Update(ctx context.Context, id string, req UpdateRequest) (*Repo, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return nil, apierr.BadRequest("name must be 1-64 characters").WithDetails(map[string]any{"field": "name"})
	}
	if err := checkOptions(req.Options); err != nil {
		return nil, err
	}
	if req.CheckReadPercent < 0 || req.CheckReadPercent > 100 {
		return nil, apierr.BadRequest("checkReadPercent must be 0-100").WithDetails(map[string]any{"field": "checkReadPercent"})
	}
	for field, spec := range map[string]string{"pruneCron": req.PruneCron, "checkCron": req.CheckCron} {
		if strings.TrimSpace(spec) == "" {
			continue
		}
		if _, err := scheduler.Parse(spec); err != nil {
			return nil, apierr.BadRequest(field + ": " + err.Error()).WithDetails(map[string]any{"field": field})
		}
	}
	optsJSON, _ := json.Marshal(req.Options)
	err := s.db.Queries().UpdateRepository(ctx, store.UpdateRepositoryParams{
		Name: name, OptionsJson: string(optsJSON), PruneCron: strings.TrimSpace(req.PruneCron), CheckCron: strings.TrimSpace(req.CheckCron),
		CheckReadPercent: int64(req.CheckReadPercent), UpdatedAt: s.now().UnixMilli(), ID: id,
	})
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.scheduleRepo(r)
	return r, nil
}

// Delete 只删除 EasyBackup 里的记录和本地缓存，不动远端的数据（docs/03 §3.5）。还被任务引用时不能删除。
func (s *Service) Delete(ctx context.Context, id string) error {
	r, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	plans, err := s.db.Queries().CountPlansOfRepository(ctx, id)
	if err != nil {
		return err
	}
	if plans > 0 {
		return ErrInUse.WithDetails(map[string]any{"plans": plans})
	}
	n, err := s.db.Queries().DeleteRepository(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	// restic 的缓存按仓库 ID 分目录，删掉这个仓库的缓存
	if r.ResticID != "" {
		dir := filepath.Join(s.storages.Engines().CacheDir, "restic", r.ResticID)
		if err := os.RemoveAll(dir); err != nil {
			s.log.Warn("remove repository cache", "dir", dir, "err", err)
		}
	}
	s.unscheduleRepo(id)
	s.log.Info("repository removed (remote data untouched)", "name", r.Name)
	return nil
}

// refreshStats 读一次快照列表和仓库统计（restic stats --mode raw-data），保存并推送 repository.updated。
func (s *Service) refreshStats(ctx context.Context, r *Repo) {
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// 和队列里的操作一样拿仓库锁和存储锁：同一个仓库上正在运行的操作结束后再读；
	// 带令牌的存储上同时只有一个 rclone（docs/03 §2.3）
	release, ok := s.engine.Lock(ctx, Locks(r, st)...)
	if !ok {
		return
	}
	defer release()
	sess, err := s.session(ctx, st, r.Path, r.Password, r.Options, nil)
	if err != nil {
		return
	}
	defer s.closeSession(ctx, st, sess)
	if err := s.RefreshSnapshots(ctx, &Conn{Repo: r, Storage: st, Session: sess, svc: s, ctx: ctx}); err != nil {
		s.log.Warn("repository snapshots", "repository", r.Name, "err", err)
	}
	s.SaveStats(ctx, r, sess)
}

// SaveStats 读一次仓库统计，保存并推送 repository.updated。失败只记日志。
func (s *Service) SaveStats(ctx context.Context, r *Repo, sess *storage.Session) {
	stats, err := sess.Repo.Stats(ctx)
	if err != nil {
		s.log.Warn("repository stats", "repository", r.Name, "err", err)
		return
	}
	b, _ := json.Marshal(stats)
	if err := s.db.Queries().UpdateRepositoryStats(ctx, store.UpdateRepositoryStatsParams{
		StatsJson: string(b), StatsAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, ID: r.ID,
	}); err != nil {
		s.log.Warn("save repository stats", "err", err)
		return
	}
	s.events.Publish(events.Event{Type: events.RepositoryUpdated, Data: map[string]any{"id": r.ID}})
}

// Kit 生成恢复凭据，并记下下载时间（docs/03 §3.4）。调用方负责先重新验证管理员密码。
func (s *Service) Kit(ctx context.Context, id string) (string, string, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return "", "", err
	}
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return "", "", err
	}
	k := Kit{
		InstanceName: s.InstanceName(ctx), RepoName: r.Name, RepoURL: storage.RepoURL(st, r.Path), Password: r.Password,
		Storage: st, ResticVersion: s.ResticVersion, RcloneVersion: s.RcloneVersion,
		GeneratedAt: s.now().Format("2006-01-02 15:04:05 MST"),
	}
	if st.Type != storage.TypeS3 {
		conf, err := st.RcloneConf(ctx, s.storages.Engines().Rclone)
		if err != nil {
			return "", "", err
		}
		k.RcloneConf = conf
	}
	if err := s.db.Queries().MarkKitDownloaded(ctx, store.MarkKitDownloadedParams{
		KitDownloadedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, ID: id,
	}); err != nil {
		return "", "", err
	}
	s.events.Publish(events.Event{Type: events.RepositoryUpdated, Data: map[string]any{"id": id}})
	filename := fmt.Sprintf("easybackup-recovery-%s.txt", safeName(r.Name))
	return k.Text(), filename, nil
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "repository"
	}
	return b.String()
}

// SelftestStep 是自检的一步。
type SelftestStep struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Message    string `json:"message,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// SelftestSummary 是自检的汇总，保存在运行记录的 summary 里。
type SelftestSummary struct {
	Steps []SelftestStep `json:"steps"`
}

// StartSelftest 把自检放进队列，返回运行 ID（docs/03 §3.3、§12）。
func (s *Service) StartSelftest(ctx context.Context, id, trigger string) (string, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return "", err
	}
	return s.engine.Enqueue(ctx, engine.Job{
		Kind: engine.KindSelftest, Trigger: trigger, RepositoryID: r.ID, Locks: Locks(r, st),
		Op: func(ctx context.Context, run *engine.Run) engine.Result { return s.selftest(ctx, run, r.ID) },
	})
}

// selftest 用真实链路验证写入、列目录、分段读取和删除（docs/03 §3.3）：
// 备份一个 1 MiB 的随机文件，恢复后比对 SHA-256，再删除这个快照并回收空间。
func (s *Service) selftest(ctx context.Context, run *engine.Run, id string) engine.Result {
	r, err := s.Get(ctx, id)
	if err != nil {
		return engine.Result{Err: err}
	}
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return engine.Result{Err: err}
	}
	work, err := os.MkdirTemp(filepath.Join(s.storages.Engines().CacheDir, "tmp"), "selftest-")
	if err != nil {
		if err := os.MkdirAll(filepath.Join(s.storages.Engines().CacheDir, "tmp"), 0o700); err != nil {
			return engine.Result{Err: err}
		}
		if work, err = os.MkdirTemp(filepath.Join(s.storages.Engines().CacheDir, "tmp"), "selftest-"); err != nil {
			return engine.Result{Err: err}
		}
	}
	defer os.RemoveAll(work)

	runner := &restic.Runner{Path: s.storages.Runner().Path, Stderr: func(line string) { run.Logf("%s", line) }}
	sess, err := s.session(ctx, st, r.Path, r.Password, r.Options, runner)
	if err != nil {
		return engine.Result{Err: err}
	}
	defer s.closeSession(ctx, st, sess)

	sum := &SelftestSummary{}
	step := func(name string, f func() error) error {
		run.Logf("selftest: %s", name)
		run.Progress(map[string]any{"step": name, "done": len(sum.Steps), "total": 3})
		start := time.Now()
		err := f()
		res := SelftestStep{Name: name, OK: err == nil, DurationMs: time.Since(start).Milliseconds()}
		if err != nil {
			res.Message = s.redact(err.Error())
		}
		sum.Steps = append(sum.Steps, res)
		return err
	}

	// 1. 生成 1 MiB 的随机文件并备份
	src := filepath.Join(work, "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		return engine.Result{Err: err}
	}
	data := make([]byte, 1<<20)
	rand.Read(data)
	want := sha256.Sum256(data)
	if err := os.WriteFile(filepath.Join(src, "selftest.bin"), data, 0o600); err != nil {
		return engine.Result{Err: err}
	}
	var snapshotID string
	if err := step("backup", func() error {
		summary, err := sess.Repo.Backup(ctx, restic.BackupRequest{Host: s.InstanceName(ctx), Tags: []string{restic.TagSelftest}, Paths: []string{src}})
		if err != nil {
			return err
		}
		if summary == nil || summary.SnapshotID == "" {
			return errors.New("backup finished without a snapshot id")
		}
		snapshotID = summary.SnapshotID
		return nil
	}); err != nil {
		return engine.Result{Summary: sum, Err: err}
	}

	// 2. 恢复到临时目录，比对 SHA-256
	if err := step("restore", func() error {
		target := filepath.Join(work, "restored")
		if _, err := sess.Repo.Restore(ctx, restic.RestoreRequest{SnapshotID: snapshotID, Target: target}); err != nil {
			return err
		}
		var got []byte
		err := filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == "selftest.bin" {
				got, err = os.ReadFile(p)
			}
			return err
		})
		if err != nil {
			return err
		}
		if sha256.Sum256(got) != want {
			return errors.New("restored data does not match: SHA-256 differs")
		}
		return nil
	}); err != nil {
		s.cleanupSelftest(ctx, sess, snapshotID, run)
		return engine.Result{Summary: sum, Err: err}
	}

	// 3. 删除这个快照并回收空间
	if err := step("forget", func() error { return sess.Repo.Forget(ctx, []string{snapshotID}, true) }); err != nil {
		return engine.Result{Summary: sum, Err: err}
	}
	go s.refreshStats(context.WithoutCancel(ctx), r)
	return engine.Result{Summary: sum}
}

// cleanupSelftest 在恢复失败后尽量删除自检的快照，不留在仓库里。
func (s *Service) cleanupSelftest(ctx context.Context, sess *storage.Session, snapshotID string, run *engine.Run) {
	if err := sess.Repo.Forget(context.WithoutCancel(ctx), []string{snapshotID}, true); err != nil {
		run.Logf("selftest: could not remove the test snapshot %s: %v", snapshotID, err)
	}
}

// RefreshStats 立即刷新统计（用户点“刷新”时，或连接已有仓库后）。
func (s *Service) RefreshStats(ctx context.Context, id string) error {
	r, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	go s.refreshStats(context.WithoutCancel(ctx), r)
	return nil
}
