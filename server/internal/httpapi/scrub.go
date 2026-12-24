package httpapi

import (
	"context"

	"github.com/google/uuid"

	"easybackup/internal/engine"
	"easybackup/internal/plan"
)

// 源文件检查（docs/05 §14）

func toScrubSettings(p *plan.Plan) ScrubSettings {
	out := ScrubSettings{Enabled: p.Scrub.Enabled, Cron: p.Scrub.Cron}
	if id, err := uuid.Parse(p.Scrub.RepositoryID); err == nil {
		out.RepositoryId = &id
	}
	return out
}

func fromScrubSettings(in *ScrubSettings) *plan.Scrub {
	if in == nil {
		return nil
	}
	sc := &plan.Scrub{Enabled: in.Enabled, Cron: in.Cron}
	if in.RepositoryId != nil {
		sc.RepositoryID = in.RepositoryId.String()
	}
	return sc
}

// addScrub 把检查的设置、下次的时刻和最近一次的结果填进任务的响应。
func (s *Server) addScrub(ctx context.Context, p *plan.Plan, out *Plan) error {
	sc := toScrubSettings(p)
	out.Scrub = &sc
	if id, err := uuid.Parse(p.ScrubTarget()); err == nil {
		out.ScrubRepositoryId = &id
	}
	if next := s.plans.NextScrub(p.ID); !next.IsZero() {
		out.NextScrubAt = &next
	}
	last, err := s.plans.LastScrub(ctx, p.ID)
	if err != nil {
		return err
	}
	if last != nil {
		r := toRun(last.Record)
		out.LastScrub = &r
	}
	return nil
}

func (s *Server) ScrubPlan(ctx context.Context, req ScrubPlanRequestObject) (ScrubPlanResponseObject, error) {
	id, err := s.plans.StartScrub(ctx, req.Id.String(), engine.TriggerManual)
	if err != nil {
		return nil, err
	}
	rec, err := s.engine.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return ScrubPlan202JSONResponse(toRun(rec)), nil
}

func (s *Server) RestoreScrubSuspects(ctx context.Context, req RestoreScrubSuspectsRequestObject) (RestoreScrubSuspectsResponseObject, error) {
	id, err := s.plans.RestoreSuspects(ctx, req.Id.String(), deref(req.Body.Files))
	if err != nil {
		return nil, err
	}
	rec, err := s.engine.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return RestoreScrubSuspects202JSONResponse(toRun(rec)), nil
}

func toScrubIgnores(list []plan.ScrubIgnore) []ScrubIgnore {
	out := make([]ScrubIgnore, len(list))
	for i, ig := range list {
		id, _ := uuid.Parse(ig.ID)
		out[i] = ScrubIgnore{Id: id, Path: ig.Path, Size: ig.Size, Mtime: ig.Mtime, CreatedAt: ig.CreatedAt}
	}
	return out
}

func (s *Server) ListScrubIgnores(ctx context.Context, req ListScrubIgnoresRequestObject) (ListScrubIgnoresResponseObject, error) {
	list, err := s.plans.ListIgnores(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return ListScrubIgnores200JSONResponse(toScrubIgnores(list)), nil
}

func (s *Server) AddScrubIgnores(ctx context.Context, req AddScrubIgnoresRequestObject) (AddScrubIgnoresResponseObject, error) {
	list, err := s.plans.AddIgnores(ctx, req.Id.String(), deref(req.Body.Files))
	if err != nil {
		return nil, err
	}
	return AddScrubIgnores200JSONResponse(toScrubIgnores(list)), nil
}

func (s *Server) DeleteScrubIgnore(ctx context.Context, req DeleteScrubIgnoreRequestObject) (DeleteScrubIgnoreResponseObject, error) {
	if err := s.plans.DeleteIgnore(ctx, req.Id.String(), req.IgnoreId.String()); err != nil {
		return nil, err
	}
	return DeleteScrubIgnore204Response{}, nil
}

func (s *Server) ReplaceSources(ctx context.Context, req ReplaceSourcesRequestObject) (ReplaceSourcesResponseObject, error) {
	id, err := s.plans.ReplaceSources(ctx, req.Id.String(), deref(req.Body.Files))
	if err != nil {
		return nil, err
	}
	rec, err := s.engine.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return ReplaceSources202JSONResponse(toRun(rec)), nil
}
