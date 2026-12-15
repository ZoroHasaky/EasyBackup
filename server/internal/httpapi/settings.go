package httpapi

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/auth"
	"easybackup/internal/db"
	"easybackup/internal/engine"
	"easybackup/internal/notify"
)

func uuids(ids []string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			out = append(out, u)
		}
	}
	return out
}

func strs(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func (s *Server) settings(ctx context.Context) (Settings, error) {
	out := Settings{InstanceName: auth.DefaultInstanceName, Concurrency: s.engine.Concurrency(), LogRetentionDays: engine.DefaultLogRetentionDays}
	var channels []string
	for _, f := range []struct {
		key string
		v   any
	}{{auth.SettingInstanceName, &out.InstanceName}, {engine.SettingLogRetentionDays, &out.LogRetentionDays}, {notify.SettingMaintenanceChannels, &channels}} {
		if err := s.db.GetSetting(ctx, f.key, f.v); err != nil && !errors.Is(err, db.ErrNotFound) {
			return Settings{}, err
		}
	}
	out.MaintenanceChannels = uuids(channels)
	return out, nil
}

func (s *Server) GetSettings(ctx context.Context, _ GetSettingsRequestObject) (GetSettingsResponseObject, error) {
	out, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	return GetSettings200JSONResponse(out), nil
}

func (s *Server) UpdateSettings(ctx context.Context, req UpdateSettingsRequestObject) (UpdateSettingsResponseObject, error) {
	b := req.Body
	field := func(f, msg string) error { return apierr.BadRequest(msg).WithDetails(map[string]any{"field": f}) }
	name := strings.TrimSpace(b.InstanceName)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return nil, field("instanceName", "instance name must be 1-64 characters")
	}
	if b.Concurrency < 1 || b.Concurrency > engine.MaxWorkers {
		return nil, field("concurrency", "concurrency must be 1-8")
	}
	if b.LogRetentionDays < 1 || b.LogRetentionDays > 3650 {
		return nil, field("logRetentionDays", "log retention must be 1-3650 days")
	}
	rule := notify.Rule{Channels: strs(b.MaintenanceChannels)}
	if err := s.notify.ValidateRule(ctx, &rule); err != nil {
		return nil, apierr.From(err).WithDetails(map[string]any{"field": "maintenanceChannels"})
	}
	for _, kv := range []struct {
		key string
		v   any
	}{{auth.SettingInstanceName, name}, {engine.SettingConcurrency, b.Concurrency}, {engine.SettingLogRetentionDays, b.LogRetentionDays},
		{notify.SettingMaintenanceChannels, rule.Channels}} {
		if err := s.db.PutSetting(ctx, kv.key, kv.v); err != nil {
			return nil, err
		}
	}
	s.engine.SetConcurrency(b.Concurrency)
	out, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	return UpdateSettings200JSONResponse(out), nil
}
