package httpapi

import (
	"context"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/engine"
	"easybackup/internal/notify"
	"easybackup/internal/plan"
	"easybackup/internal/repository"
	"easybackup/internal/scheduler"
	"easybackup/internal/sysinfo"
)

func (s *Server) ListDirectory(_ context.Context, req ListDirectoryRequestObject) (ListDirectoryResponseObject, error) {
	root := s.sourceRoot
	if req.Params.Root == ListDirectoryParamsRootRestore {
		root = s.restoreRoot
	} else if req.Params.Root != ListDirectoryParamsRootSources {
		return nil, apierr.BadRequest("root must be sources or restore").WithDetails(map[string]any{"field": "root"})
	}
	clean, list, err := sysinfo.Browse(root, deref(req.Params.Path))
	if err != nil {
		return nil, err
	}
	out := ListDirectory200JSONResponse{Root: root, Path: clean, Entries: make([]DirEntry, len(list))}
	for i, e := range list {
		out.Entries[i] = DirEntry{Name: e.Name, Path: e.Path, ReadOnly: e.ReadOnly, HasChildren: e.HasChildren}
	}
	return out, nil
}

func (s *Server) PreviewSchedule(_ context.Context, req PreviewScheduleRequestObject) (PreviewScheduleResponseObject, error) {
	n := deref(req.Params.Count)
	if n <= 0 {
		n = 3
	}
	next, err := scheduler.Next(req.Params.Cron, time.Now().In(s.loc), min(n, 10))
	if err != nil {
		return nil, apierr.BadRequest("cron: " + err.Error()).WithDetails(map[string]any{"field": "cron"})
	}
	return PreviewSchedule200JSONResponse{Timezone: s.timezone, Next: next}, nil
}

func (s *Server) toPlan(ctx context.Context, p *plan.Plan) (Plan, error) {
	id, _ := uuid.Parse(p.ID)
	out := Plan{
		Id: id, Name: p.Name, Enabled: p.Enabled, Sources: p.Sources, Excludes: p.Excludes, Cron: p.Cron,
		Options: PlanOptions{ExcludeCaches: &p.Options.ExcludeCaches, OneFileSystem: &p.Options.OneFileSystem, IgnoreInode: &p.Options.IgnoreInode},
		Retention: Retention{Last: &p.Retention.Last, Hourly: &p.Retention.Hourly, Daily: &p.Retention.Daily,
			Weekly: &p.Retention.Weekly, Monthly: &p.Retention.Monthly, Yearly: &p.Retention.Yearly},
		Targets: make([]PlanTarget, len(p.Targets)), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	for i, t := range p.Targets {
		rid, _ := uuid.Parse(t.RepositoryID)
		out.Targets[i] = PlanTarget{RepositoryId: rid, RepositoryName: t.RepositoryName}
	}
	events := make([]NotifyRuleEvents, len(p.Notify.Events))
	for i, e := range p.Notify.Events {
		events[i] = NotifyRuleEvents(e)
	}
	out.Notify = NotifyRule{Channels: uuids(p.Notify.Channels), Events: &events}
	if next := s.plans.NextRun(p.ID); !next.IsZero() {
		out.NextRunAt = &next
	}
	last, err := s.plans.Last(ctx, p.ID)
	if err != nil {
		return Plan{}, err
	}
	if last != nil {
		out.LastRun = &PlanLastRun{GroupId: last.GroupID, Status: GroupStatus(last.Status), QueuedAt: last.QueuedAt, FinishedAt: last.FinishedAt}
	}
	if err := s.addScrub(ctx, p, &out); err != nil {
		return Plan{}, err
	}
	return out, nil
}

func fromPlanInput(b *PlanInput) plan.Input {
	in := plan.Input{Name: b.Name, Enabled: b.Enabled == nil || *b.Enabled, Sources: b.Sources, Excludes: deref(b.Excludes), Cron: deref(b.Cron)}
	if o := b.Options; o != nil {
		in.Options = plan.Options{ExcludeCaches: deref(o.ExcludeCaches), OneFileSystem: deref(o.OneFileSystem), IgnoreInode: deref(o.IgnoreInode)}
	}
	if k := b.Retention; k != nil {
		in.Retention = plan.Retention{Last: deref(k.Last), Hourly: deref(k.Hourly), Daily: deref(k.Daily),
			Weekly: deref(k.Weekly), Monthly: deref(k.Monthly), Yearly: deref(k.Yearly)}
	}
	for _, t := range b.Targets {
		in.Targets = append(in.Targets, t.String())
	}
	if n := b.Notify; n != nil {
		// 没有传 events 时用默认值（ValidateRule 补上），传了空数组表示不通知任何结果
		rule := notify.Rule{Channels: strs(n.Channels)}
		if n.Events != nil {
			rule.Events = []string{}
			for _, e := range *n.Events {
				rule.Events = append(rule.Events, string(e))
			}
		}
		in.Notify = &rule
	}
	in.Scrub = fromScrubSettings(b.Scrub)
	return in
}

func (s *Server) ListPlans(ctx context.Context, _ ListPlansRequestObject) (ListPlansResponseObject, error) {
	list, err := s.plans.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListPlans200JSONResponse, len(list))
	for i, p := range list {
		if out[i], err = s.toPlan(ctx, p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) GetPlan(ctx context.Context, req GetPlanRequestObject) (GetPlanResponseObject, error) {
	p, err := s.plans.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	out, err := s.toPlan(ctx, p)
	return GetPlan200JSONResponse(out), err
}

func (s *Server) CreatePlan(ctx context.Context, req CreatePlanRequestObject) (CreatePlanResponseObject, error) {
	p, err := s.plans.Create(ctx, fromPlanInput(req.Body))
	if err != nil {
		return nil, err
	}
	out, err := s.toPlan(ctx, p)
	return CreatePlan201JSONResponse(out), err
}

func (s *Server) UpdatePlan(ctx context.Context, req UpdatePlanRequestObject) (UpdatePlanResponseObject, error) {
	p, err := s.plans.Update(ctx, req.Id.String(), fromPlanInput(req.Body))
	if err != nil {
		return nil, err
	}
	out, err := s.toPlan(ctx, p)
	return UpdatePlan200JSONResponse(out), err
}

func (s *Server) SetPlanEnabled(ctx context.Context, req SetPlanEnabledRequestObject) (SetPlanEnabledResponseObject, error) {
	p, err := s.plans.SetEnabled(ctx, req.Id.String(), req.Body.Enabled)
	if err != nil {
		return nil, err
	}
	out, err := s.toPlan(ctx, p)
	return SetPlanEnabled200JSONResponse(out), err
}

func (s *Server) DeletePlan(ctx context.Context, req DeletePlanRequestObject) (DeletePlanResponseObject, error) {
	if err := s.plans.Delete(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return DeletePlan204Response{}, nil
}

func (s *Server) RunPlan(ctx context.Context, req RunPlanRequestObject) (RunPlanResponseObject, error) {
	group, ids, err := s.plans.Run(ctx, req.Id.String(), engine.TriggerManual)
	if err != nil {
		return nil, err
	}
	out := RunPlan202JSONResponse{GroupId: group, Runs: make([]Run, 0, len(ids))}
	for _, id := range ids {
		rec, err := s.engine.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out.Runs = append(out.Runs, toRun(rec))
	}
	return out, nil
}

func toSnapshot(sn repository.Snapshot) Snapshot {
	rid, _ := uuid.Parse(sn.RepositoryID)
	out := Snapshot{
		Id: sn.ID, ShortId: sn.ShortID, RepositoryId: rid, Time: sn.Time, Hostname: sn.Hostname,
		Paths: sn.Paths, Tags: sn.Tags, Pinned: sn.Pinned,
	}
	if sn.PlanID != "" {
		out.PlanId = &sn.PlanID
	}
	if b := sn.Summary; b != nil {
		out.Summary = &SnapshotSummary{
			FilesNew: b.FilesNew, FilesChanged: b.FilesChanged, FilesUnmodified: b.FilesUnmodified, DataAdded: b.DataAdded,
			DataAddedPacked: &b.DataAddedPacked, TotalFilesProcessed: b.TotalFilesProcessed, TotalBytesProcessed: b.TotalBytesProcessed,
		}
	}
	return out
}

func toSnapshots(list []repository.Snapshot) []Snapshot {
	out := make([]Snapshot, len(list))
	for i, sn := range list {
		out[i] = toSnapshot(sn)
	}
	return out
}

func (s *Server) ListPlanSnapshots(ctx context.Context, req ListPlanSnapshotsRequestObject) (ListPlanSnapshotsResponseObject, error) {
	if _, err := s.plans.Get(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	list, err := s.repos.PlanSnapshots(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return ListPlanSnapshots200JSONResponse(toSnapshots(list)), nil
}

func (s *Server) ListRepositorySnapshots(ctx context.Context, req ListRepositorySnapshotsRequestObject) (ListRepositorySnapshotsResponseObject, error) {
	list, err := s.repos.RepositorySnapshots(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return ListRepositorySnapshots200JSONResponse(toSnapshots(list)), nil
}

func (s *Server) DeleteSnapshot(ctx context.Context, req DeleteSnapshotRequestObject) (DeleteSnapshotResponseObject, error) {
	if err := s.repos.DeleteSnapshot(ctx, req.Id.String(), req.Sid); err != nil {
		return nil, err
	}
	return DeleteSnapshot204Response{}, nil
}

func (s *Server) PinSnapshot(ctx context.Context, req PinSnapshotRequestObject) (PinSnapshotResponseObject, error) {
	sn, err := s.repos.SetPinned(ctx, req.Id.String(), req.Sid, true)
	if err != nil {
		return nil, err
	}
	return PinSnapshot200JSONResponse(toSnapshot(*sn)), nil
}

func (s *Server) UnpinSnapshot(ctx context.Context, req UnpinSnapshotRequestObject) (UnpinSnapshotResponseObject, error) {
	sn, err := s.repos.SetPinned(ctx, req.Id.String(), req.Sid, false)
	if err != nil {
		return nil, err
	}
	return UnpinSnapshot200JSONResponse(toSnapshot(*sn)), nil
}

func (s *Server) CancelPlan(ctx context.Context, req CancelPlanRequestObject) (CancelPlanResponseObject, error) {
	if err := s.plans.Cancel(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return CancelPlan202Response{}, nil
}
