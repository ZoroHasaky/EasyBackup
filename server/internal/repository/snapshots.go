package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db/store"
	"easybackup/internal/events"
	"easybackup/internal/restic"
	"easybackup/internal/storage"
)

// 快照的业务错误码
var (
	ErrSnapshotNotFound = apierr.NotFound("snapshot not found")
	ErrBusy             = apierr.New(http.StatusConflict, "repository_busy", "another operation is running on this repository; try again when it finishes")
)

// Snapshot 是快照缓存里的一项（docs/03 §4.4）。
type Snapshot struct {
	ID           string
	ShortID      string
	RepositoryID string
	Time         time.Time
	Hostname     string
	Paths        []string
	Tags         []string
	// PlanID 由 eb-plan-<任务 ID> 标签得出，其他工具生成的快照为空
	PlanID  string
	Pinned  bool
	Summary *restic.BackupSummary
}

func decodeSnapshot(row store.Snapshot) Snapshot {
	sn := Snapshot{
		ID: row.SnapshotID, ShortID: row.ShortID, RepositoryID: row.RepositoryID, Time: time.UnixMilli(row.Time).UTC(),
		Hostname: row.Hostname, PlanID: row.PlanID, Pinned: row.Pinned != 0, Paths: []string{}, Tags: []string{},
	}
	_ = json.Unmarshal([]byte(row.PathsJson), &sn.Paths)
	_ = json.Unmarshal([]byte(row.TagsJson), &sn.Tags)
	if row.SummaryJson != "" && row.SummaryJson != "{}" {
		var sum restic.BackupSummary
		if json.Unmarshal([]byte(row.SummaryJson), &sum) == nil {
			sn.Summary = &sum
		}
	}
	return sn
}

// Locks 返回对这个仓库操作时要持有的锁：仓库锁，带 OAuth 令牌的存储再加存储锁（docs/03 §5.2）。
func Locks(r *Repo, st *storage.Storage) []string {
	locks := []string{"repo:" + r.ID}
	if st.HasOAuthToken() {
		locks = append(locks, "storage:"+st.ID)
	}
	return locks
}

// Conn 是对一个仓库的一次连接，用完调用 Close（写回刷新过的令牌、删除临时配置）。
type Conn struct {
	Repo    *Repo
	Storage *storage.Storage
	Session *storage.Session
	svc     *Service
	ctx     context.Context
}

func (c *Conn) Close() { c.svc.closeSession(c.ctx, c.Storage, c.Session) }

// Open 连接仓库。runner 为空时用默认的（标准错误不写进运行日志）。
func (s *Service) Open(ctx context.Context, id string, runner *restic.Runner) (*Conn, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return nil, err
	}
	sess, err := s.session(ctx, st, r.Path, r.Password, r.Options, runner)
	if err != nil {
		return nil, err
	}
	return &Conn{Repo: r, Storage: st, Session: sess, svc: s, ctx: ctx}, nil
}

// LocksOf 返回对仓库 id 操作时要持有的锁。
func (s *Service) LocksOf(ctx context.Context, id string) ([]string, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := s.storages.Get(ctx, r.StorageID)
	if err != nil {
		return nil, err
	}
	return Locks(r, st), nil
}

// RefreshSnapshots 从仓库读出全部快照，整体替换这个仓库的缓存（docs/03 §4.4），并推送 repository.updated。
func (s *Service) RefreshSnapshots(ctx context.Context, c *Conn) error {
	list, err := c.Session.Repo.Snapshots(ctx, restic.SnapshotFilter{})
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(q *store.Queries) error {
		if err := q.DeleteRepositorySnapshots(ctx, c.Repo.ID); err != nil {
			return err
		}
		for _, sn := range list {
			// 源文件检查的临时快照检查完就删，不进缓存，界面上看不到（docs/05 §14.3）
			if restic.IsScrub(sn.Tags) {
				continue
			}
			paths, _ := json.Marshal(nonNil(sn.Paths))
			tags, _ := json.Marshal(nonNil(sn.Tags))
			sum := []byte("{}")
			if sn.Summary != nil {
				sum, _ = json.Marshal(sn.Summary)
			}
			pinned := int64(0)
			if slices.Contains(sn.Tags, restic.TagKeep) {
				pinned = 1
			}
			if err := q.InsertSnapshot(ctx, store.InsertSnapshotParams{
				RepositoryID: c.Repo.ID, SnapshotID: sn.ID, ShortID: sn.ShortID, Time: sn.Time.UnixMilli(), Hostname: sn.Hostname,
				PathsJson: string(paths), TagsJson: string(tags), PlanID: restic.PlanOf(sn.Tags), Pinned: pinned, SummaryJson: string(sum),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.events.Publish(events.Event{Type: events.RepositoryUpdated, Data: map[string]any{"id": c.Repo.ID, "snapshots": true}})
	return nil
}

func nonNil(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// RepositorySnapshots 返回仓库的快照缓存，按时间倒序。
func (s *Service) RepositorySnapshots(ctx context.Context, id string) ([]Snapshot, error) {
	if _, err := s.db.Queries().GetRepository(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := s.db.Queries().ListRepositorySnapshots(ctx, id)
	if err != nil {
		return nil, err
	}
	return decodeSnapshots(rows), nil
}

// PlanSnapshots 返回任务在各个仓库里的快照，按时间倒序。
func (s *Service) PlanSnapshots(ctx context.Context, planID string) ([]Snapshot, error) {
	rows, err := s.db.Queries().ListPlanSnapshots(ctx, planID)
	if err != nil {
		return nil, err
	}
	return decodeSnapshots(rows), nil
}

func decodeSnapshots(rows []store.Snapshot) []Snapshot {
	out := make([]Snapshot, len(rows))
	for i, row := range rows {
		out[i] = decodeSnapshot(row)
	}
	return out
}

// withRepoLock 不经过队列，拿上仓库的锁后执行一个几秒就完成的操作（锁定、删除快照）。仓库忙时返回 ErrBusy。
func (s *Service) withRepoLock(ctx context.Context, id string, f func(c *Conn) error) error {
	locks, err := s.LocksOf(ctx, id)
	if err != nil {
		return err
	}
	release, ok := s.engine.TryLock(locks...)
	if !ok {
		return ErrBusy
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := s.Open(ctx, id, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	return f(c)
}

// validSnapshotID 是 restic 完整的快照 ID：64 位小写十六进制。
func validSnapshotID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (s *Service) snapshotExists(ctx context.Context, repoID, snapshotID string) error {
	if !validSnapshotID(snapshotID) {
		return apierr.BadRequest("snapshot id must be the full 64-character id").WithDetails(map[string]any{"field": "sid"})
	}
	_, err := s.db.Queries().GetSnapshot(ctx, store.GetSnapshotParams{RepositoryID: repoID, SnapshotID: snapshotID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSnapshotNotFound
	}
	return err
}

// SetPinned 锁定或取消锁定快照（eb-keep 标签，docs/03 §4.3）。restic 改标签时快照 ID 会变，返回新的快照。
func (s *Service) SetPinned(ctx context.Context, repoID, snapshotID string, pinned bool) (*Snapshot, error) {
	if err := s.snapshotExists(ctx, repoID, snapshotID); err != nil {
		return nil, err
	}
	newID := snapshotID
	err := s.withRepoLock(ctx, repoID, func(c *Conn) error {
		id, err := c.Session.Repo.Tag(ctx, snapshotID, restic.TagKeep, pinned)
		if err != nil {
			return s.unreachable(c.Storage, err)
		}
		newID = id
		return s.RefreshSnapshots(ctx, c)
	})
	if err != nil {
		return nil, err
	}
	row, err := s.db.Queries().GetSnapshot(ctx, store.GetSnapshotParams{RepositoryID: repoID, SnapshotID: newID})
	if err != nil {
		return nil, err
	}
	sn := decodeSnapshot(row)
	s.log.Info("snapshot pin changed", "repository", repoID, "snapshot", snapshotID, "new", newID, "pinned", pinned)
	return &sn, nil
}

// DeleteSnapshot 删除一个快照（restic forget，只删记录，空间由清理回收，docs/03 §4.3）。
func (s *Service) DeleteSnapshot(ctx context.Context, repoID, snapshotID string) error {
	if err := s.snapshotExists(ctx, repoID, snapshotID); err != nil {
		return err
	}
	err := s.withRepoLock(ctx, repoID, func(c *Conn) error {
		if err := c.Session.Repo.Forget(ctx, []string{snapshotID}, false); err != nil {
			return s.unreachable(c.Storage, err)
		}
		return s.RefreshSnapshots(ctx, c)
	})
	if err != nil {
		return err
	}
	s.log.Info("snapshot deleted", "repository", repoID, "snapshot", snapshotID)
	return nil
}

// Runner 返回默认的 restic 启动器（备份时复制一份，把标准错误接到运行日志）。
func (s *Service) Runner() *restic.Runner { return s.storages.Runner() }

// Redact 屏蔽文本里登记过的凭据。
func (s *Service) Redact(msg string) string { return s.redact(msg) }
