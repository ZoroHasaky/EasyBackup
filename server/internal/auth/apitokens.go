package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db/store"
)

// API 令牌（docs/03 §9）：脚本用 Authorization: Bearer 调用接口。带固定前缀，便于在脚本和日志里认出它。
const (
	APITokenPrefix = "ebk_"
	maxAPITokens   = 20
	// 列表里显示令牌的前几个字符，帮助辨认是哪一个
	apiTokenShown = len(APITokenPrefix) + 6
)

var (
	ErrTokenNameTaken = apierr.New(http.StatusConflict, "token_name_taken", "an API token with this name already exists")
	ErrTooManyTokens  = apierr.New(http.StatusConflict, "too_many_tokens", "at most 20 API tokens")
	ErrTokenNotFound  = apierr.NotFound("API token not found")
)

// APIToken 是列表里的一个令牌，不含令牌本身。
type APIToken struct {
	ID         string
	Name       string
	Prefix     string
	CreatedAt  int64
	LastUsedAt *int64
}

// CreateAPIToken 生成一个令牌，返回它的记录和令牌本身。令牌本身只在这里出现一次，数据库只存哈希。
func (s *Service) CreateAPIToken(ctx context.Context, name string) (APIToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return APIToken{}, "", apierr.BadRequest("name must be 1-64 characters").WithDetails(map[string]any{"field": "name"})
	}
	raw, _ := newToken()
	token := APITokenPrefix + raw
	t := APIToken{ID: uuid.NewString(), Name: name, Prefix: token[:apiTokenShown], CreatedAt: s.now().UnixMilli()}
	err := s.db.Tx(ctx, func(q *store.Queries) error {
		rows, err := q.ListAPITokens(ctx)
		if err != nil {
			return err
		}
		if len(rows) >= maxAPITokens {
			return ErrTooManyTokens
		}
		for _, r := range rows {
			if r.Name == name {
				return ErrTokenNameTaken
			}
		}
		return q.CreateAPIToken(ctx, store.CreateAPITokenParams{ID: t.ID, Name: name, TokenHash: hashToken(token), Prefix: t.Prefix, CreatedAt: t.CreatedAt})
	})
	if err != nil {
		return APIToken{}, "", err
	}
	s.log.Info("api token created", "name", name)
	return t, token, nil
}

// ListAPITokens 按生成时间列出全部令牌。
func (s *Service) ListAPITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.q.ListAPITokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]APIToken, len(rows))
	for i, r := range rows {
		out[i] = APIToken{ID: r.ID, Name: r.Name, Prefix: r.Prefix, CreatedAt: r.CreatedAt}
		if r.LastUsedAt.Valid {
			v := r.LastUsedAt.Int64
			out[i].LastUsedAt = &v
		}
	}
	return out, nil
}

// DeleteAPIToken 吊销一个令牌，立即生效。
func (s *Service) DeleteAPIToken(ctx context.Context, id string) error {
	n, err := s.q.DeleteAPIToken(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrTokenNotFound
	}
	s.log.Info("api token deleted", "id", id)
	return nil
}

// AuthenticateAPIToken 校验 Bearer 令牌。请求方是唯一的管理员（首版只有一个管理员）。
// 最后使用时间最多每 5 分钟写一次数据库。
func (s *Service) AuthenticateAPIToken(ctx context.Context, token string) (*Principal, error) {
	if !strings.HasPrefix(token, APITokenPrefix) {
		return nil, ErrUnauthorized
	}
	t, err := s.q.GetAPITokenByHash(ctx, hashToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	u, err := s.q.GetOnlyUser(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !t.LastUsedAt.Valid || now.Sub(time.UnixMilli(t.LastUsedAt.Int64)) >= touchInterval {
		if err := s.q.TouchAPIToken(ctx, store.TouchAPITokenParams{LastUsedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true}, ID: t.ID}); err != nil {
			s.log.Warn("touch api token", "err", err)
		}
	}
	return &Principal{User: u, TokenID: t.ID}, nil
}
