package httpapi

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/engine"
)

// GetOverview 汇总概览页的数字和提示（docs/04 §2.4）。数据量是个人 NAS 的规模（几十个任务和仓库），逐个查询即可。
func (s *Server) GetOverview(ctx context.Context, _ GetOverviewRequestObject) (GetOverviewResponseObject, error) {
	var out Overview
	out.Alerts, out.Active = []Alert{}, []Run{}

	plans, err := s.plans.List(ctx)
	if err != nil {
		return nil, err
	}
	out.Plans.Total = len(plans)
	scrubs, err := s.plans.LastScrubs(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		id, _ := uuid.Parse(p.ID)
		if p.Enabled {
			out.Plans.Enabled++
		}
		if next := s.plans.NextRun(p.ID); !next.IsZero() && (out.NextRun == nil || next.Before(out.NextRun.At)) {
			out.NextRun = &struct {
				At       time.Time `json:"at"`
				PlanId   uuid.UUID `json:"planId"`
				PlanName string    `json:"planName"`
			}{At: next, PlanId: id, PlanName: p.Name}
		}
		last, err := s.plans.Last(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if last != nil && (last.Status == engine.StatusFailed || last.Status == engine.GroupPartial) {
			gid, st := last.GroupID, GroupStatus(last.Status)
			at := last.QueuedAt
			if last.FinishedAt != nil {
				at = *last.FinishedAt
			}
			out.Alerts = append(out.Alerts, Alert{Kind: PlanFailed, Id: id, Name: p.Name, GroupId: &gid, Status: &st, At: &at})
		}
		// 最近一次源文件检查有发现或失败（docs/05 §14.5）。问题处理掉以后，下一次检查没有发现，提示就消失
		if sc := scrubs[p.ID]; sc != nil && (sc.Record.Status == engine.StatusWarning || sc.Record.Status == engine.StatusFailed) {
			rid, at, n := sc.Record.ID, sc.Record.QueuedAt, 0
			if sc.Record.FinishedAt != nil {
				at = *sc.Record.FinishedAt
			}
			if sc.Summary != nil {
				n = sc.Summary.SuspectCount + sc.Summary.FileErrors
			}
			st := GroupStatus(sc.Record.Status)
			out.Alerts = append(out.Alerts, Alert{Kind: ScrubFound, Id: id, Name: p.Name, RunId: &rid, Status: &st, At: &at, Count: &n})
		}
	}

	repos, err := s.repos.List(ctx)
	if err != nil {
		return nil, err
	}
	out.Repositories = len(repos)
	for _, r := range repos {
		id, _ := uuid.Parse(r.ID)
		if r.Stats != nil {
			out.TotalSize += r.Stats.TotalSize
		}
		if r.LastCheckStatus == "failed" {
			out.Alerts = append(out.Alerts, Alert{Kind: CheckFailed, Id: id, Name: r.Name, At: r.LastCheckAt})
		}
		if r.KitDownloadedAt == nil {
			out.Alerts = append(out.Alerts, Alert{Kind: KitMissing, Id: id, Name: r.Name})
		}
	}

	q := s.db.Queries()
	counts, err := q.CountRunsSince(ctx, sql.NullInt64{Int64: time.Now().Add(-24 * time.Hour).UnixMilli(), Valid: true})
	if err != nil {
		return nil, err
	}
	for _, c := range counts {
		switch c.Status {
		case engine.StatusSuccess:
			out.Last24h.Success = int(c.N)
		case engine.StatusWarning:
			out.Last24h.Warning = int(c.N)
		case engine.StatusFailed:
			out.Last24h.Failed = int(c.N)
		}
	}
	active, err := s.engine.ListActive(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range active {
		out.Active = append(out.Active, toRun(r))
	}
	return GetOverview200JSONResponse(out), nil
}
