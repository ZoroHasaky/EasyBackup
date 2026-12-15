package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/logging"
	"easybackup/internal/secrets"
)

// sendTimeout 是一次发送的超时。
const sendTimeout = 15 * time.Second

// retryDelays 是发送失败后的等待时间：失败后重试 3 次（docs/03 §10.2）。
var retryDelays = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}

// Service 管理通知渠道并发送通知。
type Service struct {
	db     *db.DB
	box    *secrets.Box
	sec    *logging.Secrets
	log    *slog.Logger
	client *http.Client
	now    func() time.Time
	// InstanceName 返回实例名，写在通知的标题里
	InstanceName func(context.Context) string

	// wg 等待后台的发送（停止服务时）
	wg sync.WaitGroup
}

func NewService(d *db.DB, box *secrets.Box, sec *logging.Secrets, log *slog.Logger) *Service {
	return &Service{db: d, box: box, sec: sec, log: log, now: time.Now,
		// 代理取自容器的 HTTP_PROXY、HTTPS_PROXY（http.DefaultTransport 的做法）
		client:       &http.Client{Timeout: sendTimeout, Transport: http.DefaultTransport.(*http.Transport).Clone()},
		InstanceName: func(context.Context) string { return "EasyBackup" },
	}
}

func secretAAD(id string) []byte { return secrets.AAD("notify_channels", id, "secret") }

func (s *Service) decode(row store.NotifyChannel) (*Channel, error) {
	c := &Channel{ID: row.ID, Name: row.Name, Type: row.Type, Enabled: row.Enabled != 0, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	if err := json.Unmarshal([]byte(row.ConfigJson), &c.Config); err != nil {
		return nil, fmt.Errorf("notify channel %s config: %w", row.ID, err)
	}
	plain, err := s.box.Open(row.SecretEnc, secretAAD(row.ID))
	if err != nil {
		return nil, fmt.Errorf("notify channel %s: %w", row.ID, err)
	}
	if err := json.Unmarshal(plain, &c.Secret); err != nil {
		return nil, fmt.Errorf("notify channel %s secret: %w", row.ID, err)
	}
	s.register(c)
	return c, nil
}

// register 登记渠道的凭据，日志里出现时替换掉（docs/03 §13）。
func (s *Service) register(c *Channel) {
	if s.sec != nil {
		s.sec.Add(c.Secret.values()...)
	}
}

func (s *Service) List(ctx context.Context) ([]*Channel, error) {
	rows, err := s.db.Queries().ListNotifyChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Channel, 0, len(rows))
	for _, r := range rows {
		c, err := s.decode(r)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Channel, error) {
	row, err := s.db.Queries().GetNotifyChannel(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.decode(row)
}

func (s *Service) Create(ctx context.Context, c *Channel) (*Channel, error) {
	if err := c.normalize(); err != nil {
		return nil, err
	}
	c.ID = uuid.NewString()
	cfg, secret, err := c.marshal()
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	err = s.db.Queries().CreateNotifyChannel(ctx, store.CreateNotifyChannelParams{
		ID: c.ID, Name: c.Name, Type: c.Type, ConfigJson: string(cfg), SecretEnc: s.box.Seal(secret, secretAAD(c.ID)),
		Enabled: boolInt(c.Enabled), CreatedAt: now, UpdatedAt: now,
	})
	if isUnique(err) {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	c.CreatedAt, c.UpdatedAt = now, now
	s.register(c)
	return c, nil
}

func (s *Service) Update(ctx context.Context, id string, update *Channel) (*Channel, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	c, err := Merge(cur, update)
	if err != nil {
		return nil, err
	}
	if err := c.normalize(); err != nil {
		return nil, err
	}
	cfg, secret, err := c.marshal()
	if err != nil {
		return nil, err
	}
	c.UpdatedAt = s.now().UnixMilli()
	err = s.db.Queries().UpdateNotifyChannel(ctx, store.UpdateNotifyChannelParams{
		Name: c.Name, ConfigJson: string(cfg), SecretEnc: s.box.Seal(secret, secretAAD(id)), Enabled: boolInt(c.Enabled),
		UpdatedAt: c.UpdatedAt, ID: id,
	})
	if isUnique(err) {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	s.register(c)
	return c, nil
}

func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) (*Channel, error) {
	n, err := s.db.Queries().SetNotifyChannelEnabled(ctx, store.SetNotifyChannelEnabledParams{
		Enabled: boolInt(enabled), UpdatedAt: s.now().UnixMilli(), ID: id,
	})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, id)
}

// Delete 删除渠道。任务的通知设置里引用它的条目在读取时忽略（docs/03 §10.2）。
func (s *Service) Delete(ctx context.Context, id string) error {
	n, err := s.db.Queries().DeleteNotifyChannel(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Prepare 校验一个还没有保存的渠道（用表单内容发送测试）。existingID 不为空时，没有填的敏感字段用原值补上。
func (s *Service) Prepare(ctx context.Context, c *Channel, existingID string) (*Channel, error) {
	if existingID != "" {
		cur, err := s.Get(ctx, existingID)
		if err != nil {
			return nil, err
		}
		if c, err = Merge(cur, c); err != nil {
			return nil, err
		}
	}
	if err := c.normalize(); err != nil {
		return nil, err
	}
	s.register(c)
	return c, nil
}

// TestResult 是发送测试的结果。
type TestResult struct {
	OK         bool
	Message    string
	DurationMs int64
}

// Test 发一条测试消息，不重试。渠道停用时也发。
func (s *Service) Test(ctx context.Context, c *Channel) TestResult {
	start := s.now()
	inst := s.InstanceName(ctx)
	m := Message{Event: EventTest, Level: LevelInfo, Instance: inst, Plan: "",
		Title: fmt.Sprintf("[%s] 测试通知", inst),
		Text:  fmt.Sprintf("这是 EasyBackup 发出的测试消息，渠道“%s”可以正常使用。\n时间：%s", c.Name, start.Format("2006-01-02 15:04:05"))}
	err := s.send(ctx, c, m)
	res := TestResult{OK: err == nil, DurationMs: s.now().Sub(start).Milliseconds()}
	if err != nil {
		res.Message = s.sec.Redact(err.Error())
	}
	return res
}

// send 通过一个渠道发送一次。
func (s *Service) send(ctx context.Context, c *Channel, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	now := s.now()
	if c.Type == TypeSMTP {
		return sendMail(ctx, c, buildMail(c, m, now), sendTimeout)
	}
	r, err := buildRequest(c, m, now)
	if err != nil {
		return err
	}
	return do(ctx, s.client, r)
}

// Send 在后台把消息发给这些渠道。ctx 结束后不再重试，各渠道并行。找不到或停用的渠道跳过；失败时重试 3 次，仍然失败则写进日志。
// 不返回错误：通知不影响备份的结果（docs/03 §10.2）。
func (s *Service) Send(ctx context.Context, channelIDs []string, m Message) {
	seen := map[string]bool{}
	for _, id := range channelIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		c, err := s.Get(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			s.log.Warn("notification channel", "id", id, "err", err)
			continue
		}
		if !c.Enabled {
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.sendRetry(ctx, c, m)
		}()
	}
}

func (s *Service) sendRetry(ctx context.Context, c *Channel, m Message) {
	for attempt := 0; ; attempt++ {
		// 第一次发送不随 ctx 取消（有超时）：停止服务前刚结束的备份也能发出通知；之后的重试随 ctx 结束
		sendCtx := ctx
		if attempt == 0 {
			sendCtx = context.WithoutCancel(ctx)
		}
		err := s.send(sendCtx, c, m)
		if err == nil {
			s.log.Info("notification sent", "channel", c.Name, "event", m.Event)
			return
		}
		if attempt == len(retryDelays) || ctx.Err() != nil {
			s.log.Warn("notification failed", "channel", c.Name, "event", m.Event, "attempts", attempt+1, "err", s.sec.Redact(err.Error()))
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryDelays[attempt]):
		}
	}
}

// Wait 等待后台的发送结束。
func (s *Service) Wait() { s.wg.Wait() }

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
