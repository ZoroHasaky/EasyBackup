package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/go-chi/chi/v5"

	"easybackup/internal/apierr"
	"easybackup/internal/auth"
	"easybackup/internal/db"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/httpx"
	"easybackup/internal/notify"
	"easybackup/internal/plan"
	"easybackup/internal/repository"
	"easybackup/internal/storage"
	"easybackup/internal/sysinfo"
	"easybackup/internal/version"
	"easybackup/internal/webui"
)

// APIVersion 是 API 大版本号，对应路径前缀 /api/v1。/system/info 中返回。
const APIVersion = 1

const (
	basePath = "/api/v1"
	// maxBodyBytes 是接口请求体的上限。目前没有需要上传文件的接口。
	maxBodyBytes = 1 << 20
)

type Deps struct {
	DB       *db.DB
	Auth     *auth.Service
	Storages *storage.Service
	Repos    *repository.Service
	Plans    *plan.Service
	Notify   *notify.Service
	Engine   *engine.Engine
	Events   *events.Broker
	Log      *slog.Logger
	// SourceRoot、RestoreRoot 在初始化向导中列出（docs/04 §2.11）
	SourceRoot  string
	RestoreRoot string
	// Timezone 是容器的 TZ，只读
	Timezone string
	// DataDir、CacheDir、KeySource 在系统页显示（docs/04 §2.10）
	DataDir   string
	CacheDir  string
	KeySource string
}

// Server 实现由 api/openapi.yaml 生成的 StrictServerInterface。
type Server struct {
	db          *db.DB
	auth        *auth.Service
	storages    *storage.Service
	repos       *repository.Service
	plans       *plan.Service
	notify      *notify.Service
	engine      *engine.Engine
	broker      *events.Broker
	log         *slog.Logger
	sourceRoot  string
	restoreRoot string
	timezone    string
	dataDir     string
	cacheDir    string
	keySource   string
	// loc 是 timezone 对应的时区，cron 的预览按它计算，与调度器一致（docs/03 §5.1）
	loc *time.Location
}

func NewServer(d Deps) *Server {
	tz := d.Timezone
	if tz == "" || tz == "Local" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc, tz = time.UTC, "UTC"
	}
	return &Server{db: d.DB, auth: d.Auth, storages: d.Storages, repos: d.Repos, plans: d.Plans, notify: d.Notify, engine: d.Engine, broker: d.Events, log: d.Log,
		sourceRoot: d.SourceRoot, restoreRoot: d.RestoreRoot, timezone: tz, loc: loc,
		dataDir: d.DataDir, cacheDir: d.CacheDir, keySource: d.KeySource}
}

func (s *Server) GetSystemInfo(ctx context.Context, _ GetSystemInfoRequestObject) (GetSystemInfoResponseObject, error) {
	name := auth.DefaultInstanceName
	if err := s.db.GetSetting(ctx, auth.SettingInstanceName, &name); err != nil && !errors.Is(err, db.ErrNotFound) {
		return nil, err
	}
	return GetSystemInfo200JSONResponse{
		Name:          name,
		Version:       version.Version,
		ApiVersion:    APIVersion,
		SetupRequired: !s.auth.Initialized(),
	}, nil
}

func (s *Server) GetSetupStatus(_ context.Context, _ GetSetupStatusRequestObject) (GetSetupStatusResponseObject, error) {
	if s.auth.Initialized() {
		return GetSetupStatus200JSONResponse{SetupRequired: false}, nil
	}
	dirs, err := sysinfo.ListDirs(s.sourceRoot)
	if err != nil {
		s.log.Warn("list source dirs", "dir", s.sourceRoot, "err", err)
		dirs = []sysinfo.Dir{}
	}
	sources := make([]MountedDir, len(dirs))
	for i, d := range dirs {
		sources[i] = MountedDir{Name: d.Name, ReadOnly: d.ReadOnly}
	}
	locked := s.auth.SetupLocked()
	writable := sysinfo.Writable(s.restoreRoot)
	return GetSetupStatus200JSONResponse{
		SetupRequired: true, CodeLocked: &locked, Timezone: &s.timezone,
		SourceRoot: &s.sourceRoot, Sources: &sources, RestoreRoot: &s.restoreRoot, RestoreWritable: &writable,
	}, nil
}

// healthz 供 easybackup healthcheck（Docker HEALTHCHECK）调用：数据库能拿到写锁才算健康（docs/03 §12）。
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.db.CheckWritable(ctx); err != nil {
		s.log.Warn("health check failed", "check", "database", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("unhealthy\n"))
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// NewRouter 组装全部路由：/api/v1 下是接口，/healthz 是健康检查，其余路径是 Web 前端。
func NewRouter(s *Server, trustedProxies []netip.Prefix) http.Handler {
	writeErr := func(w http.ResponseWriter, r *http.Request, err error) { httpx.WriteError(w, r, s.log, err) }
	notFound := func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, r, apierr.NotFound("no such endpoint"))
	}
	methodNotAllowed := func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, r, apierr.New(http.StatusMethodNotAllowed, apierr.CodeMethodNotAllowed, "method not allowed"))
	}

	r := chi.NewRouter()
	r.Use(httpx.RealIP(trustedProxies), httpx.AccessLog(s.log), httpx.Recover(s.log), httpx.SecurityHeaders)
	r.MethodNotAllowed(methodNotAllowed)
	r.Get("/healthz", s.healthz)

	r.Route(basePath, func(api chi.Router) {
		api.Use(httpx.LimitBody(maxBodyBytes), noStore, httpx.RequireJSON(s.log))
		api.NotFound(notFound)
		api.MethodNotAllowed(methodNotAllowed)
		// 实时推送是长连接的流，不经过生成的代码
		api.Get("/events", s.eventsHandler)
		api.Get("/openapi.yaml", openapiHandler)
		// 下载快照是流式的压缩包，也不经过生成的代码
		api.Get("/repositories/{id}/snapshots/{sid}/download", s.downloadHandler)
		// 预览源文件检查报告的文件、恢复出来的文件：原样返回文件内容（docs/05 §14.12）
		api.Get("/plans/{id}/scrub/file", s.scrubFileHandler)
		api.Get("/runs/{id}/file", s.restoredFileHandler)
		strict := NewStrictHandlerWithOptions(s, []StrictMiddlewareFunc{s.authMiddleware}, StrictHTTPServerOptions{
			// 请求体解析失败：超过大小限制时是 413，其余是 400
			RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
				if e := apierr.From(err); e.Code == apierr.CodePayloadTooLarge {
					writeErr(w, r, e)
					return
				}
				writeErr(w, r, apierr.BadRequest(err.Error()))
			},
			ResponseErrorHandlerFunc: writeErr,
		})
		HandlerWithOptions(strict, ChiServerOptions{
			BaseRouter: api,
			// 路径参数、查询参数格式不对
			ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
				writeErr(w, r, apierr.BadRequest(err.Error()))
			},
		})
	})
	r.Handle("/*", webui.Handler())
	return r
}

// httpErr 用统一的错误体写错误，手写的 handler 用。
func httpErr(w http.ResponseWriter, r *http.Request, s *Server, err error) {
	httpx.WriteError(w, r, s.log, err)
}

// noStore 禁止缓存接口响应。
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
