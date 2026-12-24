package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPreviewHeaders(t *testing.T) {
	for _, c := range []struct {
		name     string
		download bool
		ct, disp string
	}{
		{"/sources/photos/a.JPG", false, "image/jpeg", "inline"},
		{"/sources/docs/b.pdf", false, "application/pdf", "inline"},
		{"/sources/docs/c.html", false, "application/octet-stream", "attachment"},
		{"/sources/docs/d.svg", false, "application/octet-stream", "attachment"},
		{"/sources/photos/e.cr2", false, "application/octet-stream", "attachment"},
		{"/sources/photos/a.jpg", true, "image/jpeg", "attachment"},
	} {
		rec := httptest.NewRecorder()
		previewHeaders(rec, c.name, c.download)
		h := rec.Header()
		sandbox := strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox")
		if h.Get("Content-Type") != c.ct || !strings.HasPrefix(h.Get("Content-Disposition"), c.disp+";") ||
			sandbox == (c.ct == "application/pdf" && c.disp == "inline") {
			t.Errorf("%s download=%v: %v", c.name, c.download, h)
		}
	}
}

func TestPreviewErrors(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	plan := "/api/v1/plans/" + uuid.NewString() + "/scrub/file?path=/sources/a.jpg"
	run := "/api/v1/runs/" + uuid.NewString() + "/file?path=/sources/a.jpg"
	if rec := ts.do(http.MethodGet, plan, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown plan: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, plan+"&version=x", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad version: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, run, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown run: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/runs/x/file?path=/a", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad run id: %d %s", rec.Code, rec.Body)
	}
	ts.cookie = nil
	for _, p := range []string{plan, run} {
		if rec := ts.do(http.MethodGet, p, "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("no session %s: %d %s", p, rec.Code, rec.Body)
		}
	}
}
