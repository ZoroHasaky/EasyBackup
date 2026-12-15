package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/engine"
	"easybackup/internal/events"
)

// maxLogChunk 是一次读取运行日志的上限。运行中的日志由客户端按 offset 增量读取。
const maxLogChunk = 1 << 20

func toRun(r *engine.Record) Run {
	id, _ := uuid.Parse(r.ID)
	out := Run{
		Id: id, Kind: RunKind(r.Kind), Trigger: RunTrigger(r.Trigger), Status: RunStatus(r.Status), QueuedAt: r.QueuedAt,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Summary: map[string]any{},
	}
	opt := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	out.PlanId, out.RepositoryId, out.GroupId = opt(r.PlanID), opt(r.RepositoryID), opt(r.GroupID)
	out.SnapshotId, out.Error = opt(r.SnapshotID), opt(r.Error)
	_ = json.Unmarshal(r.Summary, &out.Summary)
	return out
}

func (s *Server) ListRuns(ctx context.Context, req ListRunsRequestObject) (ListRunsResponseObject, error) {
	p := req.Params
	f := engine.Filter{Limit: deref(p.Limit)}
	if p.Kind != nil {
		f.Kind = string(*p.Kind)
	}
	if p.Status != nil {
		f.Status = string(*p.Status)
	}
	if p.RepositoryId != nil {
		f.RepositoryID = p.RepositoryId.String()
	}
	if p.PlanId != nil {
		f.PlanID = p.PlanId.String()
	}
	if p.Before != nil {
		f.Before = *p.Before
	}
	list, err := s.engine.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make(ListRuns200JSONResponse, len(list))
	for i, r := range list {
		out[i] = toRun(r)
	}
	return out, nil
}

func (s *Server) GetRun(ctx context.Context, req GetRunRequestObject) (GetRunResponseObject, error) {
	r, err := s.engine.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return GetRun200JSONResponse(toRun(r)), nil
}

func (s *Server) GetRunLog(ctx context.Context, req GetRunLogRequestObject) (GetRunLogResponseObject, error) {
	id := req.Id.String()
	if _, err := s.engine.Get(ctx, id); err != nil {
		return nil, err
	}
	offset := deref(req.Params.Offset)
	if offset < 0 {
		return nil, apierr.BadRequest("offset must not be negative")
	}
	f, err := os.Open(s.engine.LogPath(id))
	if errors.Is(err, os.ErrNotExist) {
		var zero int64
		return GetRunLog200TextResponse{Headers: GetRunLog200ResponseHeaders{XLogSize: &zero}}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if offset > size {
		offset = size
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLogChunk))
	if err != nil {
		return nil, err
	}
	end := offset + int64(len(b))
	return GetRunLog200TextResponse{Body: string(b), Headers: GetRunLog200ResponseHeaders{XLogSize: &end}}, nil
}

func (s *Server) CancelRun(ctx context.Context, req CancelRunRequestObject) (CancelRunResponseObject, error) {
	if err := s.engine.Cancel(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return CancelRun202Response{}, nil
}

// sseKeepalive 是没有事件时发注释行的间隔，防止反向代理因为空闲断开连接。
const sseKeepalive = 25 * time.Second

// events 是 GET /api/v1/events：Server-Sent Events（docs/02 §4.3、docs/03 §12）。手写 handler，
// 鉴权规则与其他接口相同。浏览器的 EventSource 断开后自动重连，重连后客户端应重新拉取完整状态。
func (s *Server) eventsHandler(w http.ResponseWriter, r *http.Request) {
	writeErr := func(err error) { httpErr(w, r, s, err) }
	if !s.auth.Initialized() {
		writeErr(errSetupRequired)
		return
	}
	if _, err := s.authenticate(r.Context(), w, r); err != nil {
		writeErr(err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(apierr.Internal(errors.New("streaming not supported")))
		return
	}
	sub, unsub := s.broker.Subscribe()
	defer unsub()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx 不缓冲
	w.WriteHeader(http.StatusOK)
	// 先发一行注释，让浏览器立即触发 open 事件
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	tick := time.NewTicker(sseKeepalive)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-sub:
			if !ok {
				return
			}
			if rec, ok := ev.Data.(*engine.Record); ok {
				ev.Data = toRun(rec)
			}
			b, err := events.Encode(ev)
			if err != nil {
				s.log.Warn("encode event", "type", ev.Type, "err", err)
				continue
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
