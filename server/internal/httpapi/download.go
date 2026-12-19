package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/httpx"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
)

var snapshotIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// downloadHandler 实现 GET /repositories/{id}/snapshots/{sid}/download（docs/03 §6.1）。
// 响应是边从仓库读取边生成的压缩包，不经过生成的代码：响应头要等 restic 开始输出时才写，
// 在这之前出错（仓库忙、连不上）还能返回统一的错误体。
func (s *Server) downloadHandler(w http.ResponseWriter, r *http.Request) {
	writeErr := func(err error) { httpErr(w, r, s, err) }
	if !s.auth.Initialized() {
		writeErr(errSetupRequired)
		return
	}
	if _, err := s.authenticate(r.Context(), w, r); err != nil {
		writeErr(err)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(apierr.BadRequest("invalid repository id"))
		return
	}
	sid := chi.URLParam(r, "sid")
	if !snapshotIDPattern.MatchString(sid) {
		writeErr(apierr.BadRequest("snapshot id must be the full 64-character id").WithDetails(map[string]any{"field": "sid"}))
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = restic.ArchiveZip
	}
	check := r.URL.Query().Get("check") == "true"
	_, planName := s.planName(r.Context(), id.String(), sid)
	contentType := map[string]string{restic.ArchiveZip: "application/zip", restic.ArchiveTar: "application/x-tar"}[format]
	err = s.repos.Download(r.Context(), repository.DownloadRequest{RepositoryID: id.String(), SnapshotID: sid, PlanName: planName, Format: format, CheckOnly: check},
		func(filename string) {
			h := w.Header()
			h.Set("Content-Type", contentType)
			h.Set("Content-Disposition", contentDisposition(filename))
			// 压缩包是边读边生成的，事先不知道大小；不让反向代理缓冲
			h.Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			s.log.Info("snapshot download", "repository", id.String(), "snapshot", sid, "format", format, "ip", httpx.ClientIP(r.Context()))
		}, w)
	var interrupted *repository.DownloadInterrupted
	switch {
	case err == nil && check:
		w.WriteHeader(http.StatusNoContent)
	case err == nil:
	case errors.As(err, &interrupted):
		// 响应头已经发出，只能断开连接，浏览器显示下载失败
		panic(http.ErrAbortHandler)
	case r.Context().Err() != nil:
		// 客户端在开始前就走了
	default:
		writeErr(err)
	}
}

// contentDisposition 生成下载文件名：filename 给只认 ASCII 的客户端，filename* 是 UTF-8 的原名（RFC 6266）。
func contentDisposition(name string) string {
	ascii := make([]rune, 0, len(name))
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			r = '_'
		}
		ascii = append(ascii, r)
	}
	var enc strings.Builder
	for _, b := range []byte(name) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("-._~", b) >= 0 {
			enc.WriteByte(b)
		} else {
			fmt.Fprintf(&enc, "%%%02X", b)
		}
	}
	return fmt.Sprintf("attachment; filename=\"%s\"; filename*=UTF-8''%s", string(ascii), enc.String())
}
