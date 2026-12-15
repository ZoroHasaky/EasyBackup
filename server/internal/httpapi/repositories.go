package httpapi

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"easybackup/internal/engine"
	"easybackup/internal/httpx"
	"easybackup/internal/repository"
	"easybackup/internal/storage"
)

func toRepoOptions(o storage.RepoOptions) RepositoryOptions {
	p := func(n int) *int {
		if n == 0 {
			return nil
		}
		return &n
	}
	return RepositoryOptions{LimitUploadKiB: p(o.LimitUploadKiB), LimitDownloadKiB: p(o.LimitDownloadKiB), Connections: p(o.Connections), PackSizeMiB: p(o.PackSizeMiB)}
}

func fromRepoOptions(o *RepositoryOptions) storage.RepoOptions {
	if o == nil {
		return storage.RepoOptions{}
	}
	return storage.RepoOptions{LimitUploadKiB: deref(o.LimitUploadKiB), LimitDownloadKiB: deref(o.LimitDownloadKiB),
		Connections: deref(o.Connections), PackSizeMiB: deref(o.PackSizeMiB)}
}

// toRepository 转成接口的类型。storages 是按 ID 索引的存储，用来填名称、类型和仓库地址。
func toRepository(r *repository.Repo, storages map[string]*storage.Storage) Repository {
	id, _ := uuid.Parse(r.ID)
	sid, _ := uuid.Parse(r.StorageID)
	out := Repository{
		Id: id, Name: r.Name, StorageId: sid, Path: r.Path, Options: toRepoOptions(r.Options),
		PruneCron: r.PruneCron, CheckCron: r.CheckCron, CheckReadPercent: r.CheckReadPercent,
		StatsAt: r.StatsAt, LastCheckAt: r.LastCheckAt, KitDownloadedAt: r.KitDownloadedAt,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if st := storages[r.StorageID]; st != nil {
		out.StorageName, out.StorageType, out.Url = st.Name, StorageType(st.Type), storage.RepoURL(st, r.Path)
	}
	if r.ResticID != "" {
		out.ResticId = &r.ResticID
	}
	if r.LastCheckStatus != "" {
		st := RepositoryLastCheckStatus(r.LastCheckStatus)
		out.LastCheckStatus = &st
	}
	if r.Stats != nil {
		out.Stats = &RepositoryStats{TotalSize: r.Stats.TotalSize, TotalUncompressedSize: r.Stats.TotalUncompressedSize, SnapshotsCount: r.Stats.SnapshotsCount}
	}
	return out
}

func (s *Server) storageIndex(ctx context.Context) (map[string]*storage.Storage, error) {
	list, _, err := s.storages.List(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]*storage.Storage, len(list))
	for _, st := range list {
		m[st.ID] = st
	}
	return m, nil
}

// decorate 补上使用仓库的任务数和下一次清理、校验的时刻。
func (s *Server) decorate(ctx context.Context, out []Repository) error {
	rows, err := s.db.Queries().CountPlansByRepository(ctx)
	if err != nil {
		return err
	}
	n := map[string]int{}
	for _, r := range rows {
		n[r.RepositoryID] = int(r.N)
	}
	for i := range out {
		id := out[i].Id.String()
		c := n[id]
		out[i].Plans = &c
		prune, check := s.repos.NextMaintenance(id)
		if !prune.IsZero() {
			out[i].NextPruneAt = &prune
		}
		if !check.IsZero() {
			out[i].NextCheckAt = &check
		}
	}
	return nil
}

func (s *Server) ListRepositories(ctx context.Context, _ ListRepositoriesRequestObject) (ListRepositoriesResponseObject, error) {
	list, err := s.repos.List(ctx)
	if err != nil {
		return nil, err
	}
	idx, err := s.storageIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListRepositories200JSONResponse, len(list))
	for i, r := range list {
		out[i] = toRepository(r, idx)
	}
	return out, s.decorate(ctx, out)
}

func (s *Server) getRepository(ctx context.Context, id string) (Repository, error) {
	r, err := s.repos.Get(ctx, id)
	if err != nil {
		return Repository{}, err
	}
	idx, err := s.storageIndex(ctx)
	if err != nil {
		return Repository{}, err
	}
	out := []Repository{toRepository(r, idx)}
	return out[0], s.decorate(ctx, out)
}

func (s *Server) GetRepository(ctx context.Context, req GetRepositoryRequestObject) (GetRepositoryResponseObject, error) {
	r, err := s.getRepository(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return GetRepository200JSONResponse(r), nil
}

func (s *Server) ProbeRepository(ctx context.Context, req ProbeRepositoryRequestObject) (ProbeRepositoryResponseObject, error) {
	b := req.Body
	res, err := s.repos.Probe(ctx, b.StorageId.String(), b.Path, b.Password)
	if err != nil {
		return nil, err
	}
	out := ProbeRepository200JSONResponse{State: RepositoryProbeState(res.State), Url: res.RepoURL, Defaults: toRepoOptions(res.Defaults)}
	if res.Message != "" {
		out.Message = &res.Message
	}
	return out, nil
}

func (s *Server) GenerateRepositoryPassword(context.Context, GenerateRepositoryPasswordRequestObject) (GenerateRepositoryPasswordResponseObject, error) {
	return GenerateRepositoryPassword200JSONResponse{Password: repository.GeneratePassword()}, nil
}

func (s *Server) CreateRepository(ctx context.Context, req CreateRepositoryRequestObject) (CreateRepositoryResponseObject, error) {
	b := req.Body
	creq := repository.CreateRequest{Name: b.Name, StorageID: b.StorageId.String(), Path: b.Path, Password: b.Password}
	if b.Options != nil {
		o := fromRepoOptions(b.Options)
		creq.Options = &o
	}
	r, created, err := s.repos.Create(ctx, creq)
	if err != nil {
		return nil, err
	}
	idx, err := s.storageIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := CreateRepository201JSONResponse{Repository: toRepository(r, idx), Created: created}
	// 默认同时放进自检（docs/03 §3.1 第 4 步）
	if b.Selftest == nil || *b.Selftest {
		runID, err := s.repos.StartSelftest(ctx, r.ID, engine.TriggerManual)
		if err != nil {
			return nil, err
		}
		u, _ := uuid.Parse(runID)
		out.SelftestRunId = &u
	}
	return out, nil
}

func (s *Server) UpdateRepository(ctx context.Context, req UpdateRepositoryRequestObject) (UpdateRepositoryResponseObject, error) {
	b := req.Body
	_, err := s.repos.Update(ctx, req.Id.String(), repository.UpdateRequest{
		Name: b.Name, Options: fromRepoOptions(&b.Options), PruneCron: b.PruneCron, CheckCron: b.CheckCron, CheckReadPercent: b.CheckReadPercent,
	})
	if err != nil {
		return nil, err
	}
	r, err := s.getRepository(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return UpdateRepository200JSONResponse(r), nil
}

func (s *Server) DeleteRepository(ctx context.Context, req DeleteRepositoryRequestObject) (DeleteRepositoryResponseObject, error) {
	if err := s.repos.Delete(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return DeleteRepository204Response{}, nil
}

func (s *Server) SelftestRepository(ctx context.Context, req SelftestRepositoryRequestObject) (SelftestRepositoryResponseObject, error) {
	runID, err := s.repos.StartSelftest(ctx, req.Id.String(), engine.TriggerManual)
	if err != nil {
		return nil, err
	}
	rec, err := s.engine.Get(ctx, runID)
	if err != nil {
		return nil, err
	}
	return SelftestRepository202JSONResponse(toRun(rec)), nil
}

func (s *Server) RefreshRepository(ctx context.Context, req RefreshRepositoryRequestObject) (RefreshRepositoryResponseObject, error) {
	if err := s.repos.RefreshStats(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return RefreshRepository202Response{}, nil
}

// GetRecoveryKit 导出恢复凭据：先重新验证管理员密码（docs/03 §9），响应不缓存（docs/03 §3.4，noStore 中间件已设置）。
func (s *Server) GetRecoveryKit(ctx context.Context, req GetRecoveryKitRequestObject) (GetRecoveryKitResponseObject, error) {
	if err := s.auth.VerifyPassword(ctx, principal(ctx), req.Body.Password, httpx.ClientIP(ctx)); err != nil {
		return nil, err
	}
	text, filename, err := s.repos.Kit(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	s.log.Info("recovery kit exported", "repository", req.Id.String(), "ip", httpx.ClientIP(ctx))
	cd := fmt.Sprintf("attachment; filename=%q", filename)
	return GetRecoveryKit200TextResponse{Body: text, Headers: GetRecoveryKit200ResponseHeaders{ContentDisposition: &cd}}, nil
}

func (s *Server) queuedRun(ctx context.Context, runID string) (Run, error) {
	rec, err := s.engine.Get(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	return toRun(rec), nil
}

func (s *Server) PruneRepository(ctx context.Context, req PruneRepositoryRequestObject) (PruneRepositoryResponseObject, error) {
	id, err := s.repos.StartPrune(ctx, req.Id.String(), engine.TriggerManual)
	if err != nil {
		return nil, err
	}
	r, err := s.queuedRun(ctx, id)
	return PruneRepository202JSONResponse(r), err
}

func (s *Server) CheckRepository(ctx context.Context, req CheckRepositoryRequestObject) (CheckRepositoryResponseObject, error) {
	id, err := s.repos.StartCheck(ctx, req.Id.String(), engine.TriggerManual)
	if err != nil {
		return nil, err
	}
	r, err := s.queuedRun(ctx, id)
	return CheckRepository202JSONResponse(r), err
}

func (s *Server) UnlockRepository(ctx context.Context, req UnlockRepositoryRequestObject) (UnlockRepositoryResponseObject, error) {
	if err := s.repos.Unlock(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return UnlockRepository204Response{}, nil
}

// planName 返回快照所属任务的名称，恢复到新目录时用作目录名的开头。
func (s *Server) planName(ctx context.Context, repoID, sid string) (string, string) {
	list, err := s.repos.RepositorySnapshots(ctx, repoID)
	if err != nil {
		return "", ""
	}
	for _, sn := range list {
		if sn.ID == sid && sn.PlanID != "" {
			if p, err := s.plans.Get(ctx, sn.PlanID); err == nil {
				return p.ID, p.Name
			}
			return sn.PlanID, ""
		}
	}
	return "", ""
}

func (s *Server) PrepareRestore(ctx context.Context, req PrepareRestoreRequestObject) (PrepareRestoreResponseObject, error) {
	_, name := s.planName(ctx, req.Id.String(), req.Sid)
	p, err := s.repos.PrepareRestore(ctx, req.Id.String(), req.Sid, name)
	if err != nil {
		return nil, err
	}
	return PrepareRestore200JSONResponse{
		Snapshot: toSnapshot(p.Snapshot), TotalSize: p.TotalSize, NewTarget: p.NewTarget, RestoreFree: p.RestoreFree,
		SourcesWritable: p.SourcesWritable, SourceFree: p.SourceFree,
	}, nil
}

func (s *Server) RestoreSnapshot(ctx context.Context, req RestoreSnapshotRequestObject) (RestoreSnapshotResponseObject, error) {
	planID, name := s.planName(ctx, req.Id.String(), req.Sid)
	id, err := s.repos.StartRestore(ctx, repository.RestoreRequest{
		RepositoryID: req.Id.String(), SnapshotID: req.Sid, PlanID: planID, PlanName: name,
		Target: string(req.Body.Target), Verify: deref(req.Body.Verify),
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("restore queued", "repository", req.Id.String(), "snapshot", req.Sid, "target", req.Body.Target, "ip", httpx.ClientIP(ctx))
	r, err := s.queuedRun(ctx, id)
	return RestoreSnapshot202JSONResponse(r), err
}
