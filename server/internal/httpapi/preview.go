package httpapi

import (
	"errors"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/repository"
)

// 预览源文件检查报告的文件（docs/05 §14.12）。浏览器能直接显示的类型（图片、PDF、音视频、纯文本）内联返回，
// 其余一律作为附件下载。HTML、SVG 之类能执行脚本的不在名单里；响应带 CSP sandbox，即使内联打开也是隔离的来源。

// previewTypes 是按扩展名内联显示的类型。
var previewTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".bmp": "image/bmp", ".heic": "image/heic", ".heif": "image/heif",
	".pdf": "application/pdf",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac", ".wav": "audio/wav", ".ogg": "audio/ogg",
	".txt": "text/plain; charset=utf-8", ".log": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8",
	".csv": "text/plain; charset=utf-8", ".json": "text/plain; charset=utf-8",
}

// previewType 返回内联显示的类型，不能内联时返回空。
func previewType(name string) string { return previewTypes[strings.ToLower(path.Ext(name))] }

// previewHeaders 写预览的响应头。download 为 true 或类型不在名单里时作为附件。
func previewHeaders(w http.ResponseWriter, name string, download bool) {
	h := w.Header()
	ct := previewType(name)
	disp := "inline"
	if ct == "" || download {
		disp = "attachment"
		if ct == "" {
			ct = "application/octet-stream"
		}
	}
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", strings.Replace(contentDisposition(path.Base(name)), "attachment", disp, 1))
	// 单独打开时是隔离的来源，不能执行脚本。PDF 例外：Chrome 不在 sandbox 里显示 PDF，沿用全站的策略（不能执行脚本、不能被嵌入）
	if ct != "application/pdf" || disp != "inline" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'")
	}
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
}

// scrubFileHandler 实现 GET /plans/{id}/scrub/file?path=…&version=current|baseline：
// current 是源目录里现在的文件，baseline 是检查的基准快照里的版本。
func (s *Server) scrubFileHandler(w http.ResponseWriter, r *http.Request) {
	if !s.previewAuth(w, r) {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpErr(w, r, s, apierr.BadRequest("invalid plan id"))
		return
	}
	file, download := r.URL.Query().Get("path"), r.URL.Query().Get("download") == "true"
	switch v := r.URL.Query().Get("version"); v {
	case "current", "":
		p, err := s.plans.SourceFile(r.Context(), id.String(), file)
		if err != nil {
			httpErr(w, r, s, err)
			return
		}
		s.serveLocal(w, r, p, file, download)
	case "baseline":
		err := s.plans.DumpBaseline(r.Context(), id.String(), file, func() {
			previewHeaders(w, file, download)
			w.WriteHeader(http.StatusOK)
		}, w)
		var interrupted *repository.DownloadInterrupted
		switch {
		case err == nil, r.Context().Err() != nil:
		case errors.As(err, &interrupted):
			panic(http.ErrAbortHandler)
		default:
			httpErr(w, r, s, err)
		}
	default:
		httpErr(w, r, s, apierr.BadRequest("version must be current or baseline").WithDetails(map[string]any{"field": "version"}))
	}
}

// restoredFileHandler 实现 GET /runs/{id}/file?path=…：一次只恢复几个文件的恢复里恢复出来的文件。
func (s *Server) restoredFileHandler(w http.ResponseWriter, r *http.Request) {
	if !s.previewAuth(w, r) {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpErr(w, r, s, apierr.BadRequest("invalid run id"))
		return
	}
	file := r.URL.Query().Get("path")
	p, err := s.plans.RestoredFile(r.Context(), id.String(), file)
	if err != nil {
		httpErr(w, r, s, err)
		return
	}
	s.serveLocal(w, r, p, file, r.URL.Query().Get("download") == "true")
}

func (s *Server) previewAuth(w http.ResponseWriter, r *http.Request) bool {
	if !s.auth.Initialized() {
		httpErr(w, r, s, errSetupRequired)
		return false
	}
	if _, err := s.authenticate(r.Context(), w, r); err != nil {
		httpErr(w, r, s, err)
		return false
	}
	return true
}

// serveLocal 返回本机文件，支持 Range（视频可以拖动）。读不了时（坏道）返回 422 file_unreadable。
func (s *Server) serveLocal(w http.ResponseWriter, r *http.Request, p, name string, download bool) {
	f, err := os.Open(p) // #nosec G304 -- 路径由 plan 包核对过：检查报告的源文件或本次恢复出来的文件
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httpErr(w, r, s, apierr.NotFound("the file no longer exists"))
			return
		}
		httpErr(w, r, s, errFileUnreadable(err))
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		httpErr(w, r, s, apierr.BadRequest("not a regular file"))
		return
	}
	// 先读一下开头，读不了时还能返回错误
	if _, err := f.ReadAt(make([]byte, 1), 0); err != nil && fi.Size() > 0 {
		httpErr(w, r, s, errFileUnreadable(err))
		return
	}
	previewHeaders(w, name, download)
	s.log.Info("file preview", "path", p, "download", download)
	// ServeContent 处理 Range；类型已经设好，它不会再按内容猜
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

func errFileUnreadable(err error) error {
	return apierr.New(http.StatusUnprocessableEntity, "file_unreadable", "the file cannot be read: "+err.Error())
}
