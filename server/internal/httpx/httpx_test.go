package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"easybackup/internal/apierr"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16"), netip.MustParsePrefix("10.0.0.1/32")}
	for _, tc := range []struct {
		name, remote string
		xff          []string
		trusted      []netip.Prefix
		want         string
	}{
		{"direct", "192.168.1.20:5000", nil, trusted, "192.168.1.20"},
		{"spoofed header from untrusted peer is ignored", "203.0.113.9:5000", []string{"1.2.3.4"}, trusted, "203.0.113.9"},
		{"no trusted proxies configured", "172.17.0.1:5000", []string{"1.2.3.4"}, nil, "172.17.0.1"},
		{"one trusted proxy", "172.17.0.1:5000", []string{"198.51.100.7"}, trusted, "198.51.100.7"},
		{"client-supplied entries left of the real client are ignored", "172.17.0.1:5000", []string{"6.6.6.6, 198.51.100.7, 10.0.0.1"}, trusted, "198.51.100.7"},
		{"multiple header lines", "172.17.0.1:5000", []string{"6.6.6.6", "198.51.100.7"}, trusted, "198.51.100.7"},
		{"malformed entry stops at last trusted hop", "172.17.0.1:5000", []string{"198.51.100.7, garbage, 10.0.0.1"}, trusted, "10.0.0.1"},
		{"only trusted hops", "172.17.0.1:5000", []string{"10.0.0.1"}, trusted, "10.0.0.1"},
		{"ipv4-mapped ipv6", "[::ffff:192.168.1.20]:5000", nil, trusted, "192.168.1.20"},
		{"ipv6", "[fd00::5]:5000", nil, trusted, "fd00::5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			var got netip.Addr
			RealIP(tc.trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = ClientIP(r.Context())
			})).ServeHTTP(httptest.NewRecorder(), r)
			if got.String() != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestIsSecure(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.17.0.1/32")}
	for _, tc := range []struct {
		name, remote, proto string
		want                bool
	}{
		{"plain http", "192.168.1.20:5000", "", false},
		{"header from untrusted peer is ignored", "192.168.1.20:5000", "https", false},
		{"trusted proxy https", "172.17.0.1:5000", "https", true},
		{"trusted proxy http", "172.17.0.1:5000", "http", false},
		{"last value wins", "172.17.0.1:5000", "https, http", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remote
			if tc.proto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			var got bool
			RealIP(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = IsSecure(r.Context())
			})).ServeHTTP(httptest.NewRecorder(), r)
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var b body
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("not an error body: %q", rec.Body)
	}
	return b.Error
}

func TestWriteError(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	r := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)

	rec := httptest.NewRecorder()
	WriteError(rec, r, log, apierr.Conflict("username taken").WithDetails(map[string]any{"field": "username"}))
	if e := decode(t, rec); rec.Code != http.StatusConflict || e.Code != "conflict" || e.Details["field"] != "username" {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	WriteError(rec, r, log, errors.New("disk I/O error at /data/easybackup.db"))
	if e := decode(t, rec); rec.Code != http.StatusInternalServerError || e.Code != "internal" || strings.Contains(rec.Body.String(), "/data") {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "disk I/O error") {
		t.Fatalf("internal error should be logged: %s", logs.String())
	}
}

func TestRecover(t *testing.T) {
	h := Recover(quiet)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if e := decode(t, rec); rec.Code != http.StatusInternalServerError || e.Code != "internal" {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestLimitBody(t *testing.T) {
	var readErr error
	h := LimitBody(8)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
		WriteError(w, r, quiet, readErr)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("0123456789")))
	if e := decode(t, rec); rec.Code != http.StatusRequestEntityTooLarge || e.Code != "payload_too_large" {
		t.Fatalf("status %d body %s (read err %v)", rec.Code, rec.Body, readErr)
	}
}

func TestRequireJSON(t *testing.T) {
	h := RequireJSON(quiet)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method, ct string
		want       int
	}{
		{http.MethodGet, "", http.StatusNoContent},
		{http.MethodPost, "application/json", http.StatusNoContent},
		{http.MethodPut, "application/json; charset=utf-8", http.StatusNoContent},
		{http.MethodDelete, "application/json", http.StatusNoContent},
		{http.MethodPost, "", http.StatusUnsupportedMediaType},
		{http.MethodPost, "text/plain", http.StatusUnsupportedMediaType},
		{http.MethodPost, "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
		{http.MethodDelete, "", http.StatusUnsupportedMediaType},
	} {
		r := httptest.NewRequest(tc.method, "/", strings.NewReader("{}"))
		if tc.ct != "" {
			r.Header.Set("Content-Type", tc.ct)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("%s %q: %d, want %d", tc.method, tc.ct, rec.Code, tc.want)
		}
		if rec.Code == http.StatusUnsupportedMediaType && decode(t, rec).Code != "unsupported_media_type" {
			t.Errorf("%s %q: wrong error code", tc.method, tc.ct)
		}
	}
}
