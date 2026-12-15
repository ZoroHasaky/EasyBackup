package httpapi

import (
	"context"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/notify"
)

func toNotifyChannel(c *notify.Channel) NotifyChannel {
	id, _ := uuid.Parse(c.ID)
	cfg := c.Config
	out := NotifyConfig{}
	set := func(dst **string, v string) {
		if v != "" {
			*dst = &v
		}
	}
	set(&out.Host, cfg.Host)
	set(&out.Username, cfg.Username)
	set(&out.From, cfg.From)
	set(&out.Server, cfg.Server)
	set(&out.Group, cfg.Group)
	set(&out.ChatId, cfg.ChatID)
	set(&out.Method, cfg.Method)
	set(&out.ContentType, cfg.ContentType)
	set(&out.BodyTemplate, cfg.BodyTemplate)
	if cfg.Port != 0 {
		out.Port = &cfg.Port
	}
	if cfg.Security != "" {
		sec := NotifyConfigSecurity(cfg.Security)
		out.Security = &sec
	}
	if len(cfg.To) > 0 {
		out.To = &cfg.To
	}
	return NotifyChannel{
		Id: id, Name: c.Name, Type: NotifyChannelType(c.Type), Enabled: c.Enabled, Summary: cfg.Summary, Config: out,
		SecretSet: c.Secret.Set(), CreatedAt: time.UnixMilli(c.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(c.UpdatedAt).UTC(),
	}
}

func fromNotifyInput(in NotifyChannelInput) *notify.Channel {
	c := &notify.Channel{Name: in.Name, Type: string(in.Type), Enabled: in.Enabled == nil || *in.Enabled}
	if f := in.Config; f != nil {
		c.Config = notify.Config{
			Host: deref(f.Host), Port: deref(f.Port), Security: string(deref(f.Security)), Username: deref(f.Username),
			From: deref(f.From), To: deref(f.To), Server: deref(f.Server), Group: deref(f.Group), ChatID: deref(f.ChatId),
			Method: deref(f.Method), ContentType: deref(f.ContentType), BodyTemplate: deref(f.BodyTemplate),
		}
	}
	if s := in.Secret; s != nil {
		c.Secret = notify.Secret{
			Password: deref(s.Password), URL: deref(s.Url), SignSecret: deref(s.SignSecret), DeviceKey: deref(s.DeviceKey),
			BotToken: deref(s.BotToken), Topic: deref(s.Topic), Token: deref(s.Token), Headers: deref(s.Headers),
		}
	}
	return c
}

func (s *Server) ListNotifyChannels(ctx context.Context, _ ListNotifyChannelsRequestObject) (ListNotifyChannelsResponseObject, error) {
	list, err := s.notify.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListNotifyChannels200JSONResponse, len(list))
	for i, c := range list {
		out[i] = toNotifyChannel(c)
	}
	return out, nil
}

func (s *Server) CreateNotifyChannel(ctx context.Context, req CreateNotifyChannelRequestObject) (CreateNotifyChannelResponseObject, error) {
	c, err := s.notify.Create(ctx, fromNotifyInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return CreateNotifyChannel201JSONResponse(toNotifyChannel(c)), nil
}

func (s *Server) GetNotifyChannel(ctx context.Context, req GetNotifyChannelRequestObject) (GetNotifyChannelResponseObject, error) {
	c, err := s.notify.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return GetNotifyChannel200JSONResponse(toNotifyChannel(c)), nil
}

func (s *Server) UpdateNotifyChannel(ctx context.Context, req UpdateNotifyChannelRequestObject) (UpdateNotifyChannelResponseObject, error) {
	c, err := s.notify.Update(ctx, req.Id.String(), fromNotifyInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return UpdateNotifyChannel200JSONResponse(toNotifyChannel(c)), nil
}

func (s *Server) DeleteNotifyChannel(ctx context.Context, req DeleteNotifyChannelRequestObject) (DeleteNotifyChannelResponseObject, error) {
	if err := s.notify.Delete(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return DeleteNotifyChannel204Response{}, nil
}

func (s *Server) SetNotifyChannelEnabled(ctx context.Context, req SetNotifyChannelEnabledRequestObject) (SetNotifyChannelEnabledResponseObject, error) {
	c, err := s.notify.SetEnabled(ctx, req.Id.String(), req.Body.Enabled)
	if err != nil {
		return nil, err
	}
	return SetNotifyChannelEnabled200JSONResponse(toNotifyChannel(c)), nil
}

func (s *Server) TestNotifyChannelInput(ctx context.Context, req TestNotifyChannelInputRequestObject) (TestNotifyChannelInputResponseObject, error) {
	b := req.Body
	existing := ""
	if b.ChannelId != nil {
		existing = b.ChannelId.String()
	}
	c, err := s.notify.Prepare(ctx, fromNotifyInput(NotifyChannelInput{Name: b.Name, Type: b.Type, Config: b.Config, Secret: b.Secret}), existing)
	if err != nil {
		return nil, err
	}
	return TestNotifyChannelInput200JSONResponse(toNotifyTestResult(s.notify.Test(ctx, c))), nil
}

func (s *Server) TestNotifyChannel(ctx context.Context, req TestNotifyChannelRequestObject) (TestNotifyChannelResponseObject, error) {
	c, err := s.notify.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return TestNotifyChannel200JSONResponse(toNotifyTestResult(s.notify.Test(ctx, c))), nil
}

func toNotifyTestResult(r notify.TestResult) TestResult {
	return TestResult{Ok: r.OK, Message: r.Message, DurationMs: r.DurationMs}
}
