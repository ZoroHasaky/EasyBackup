package logging

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	cases := map[string]string{
		"https://user:s3cret@dav.example.com/backup": "https://***@dav.example.com/backup",
		"PUT https://admin@10.0.0.2/dav":             "PUT https://***@10.0.0.2/dav",
		"https://s3.example.com/bucket":              "https://s3.example.com/bucket",
		"no url here":                                "no url here",
		"url /x?a=1&access_token=eyJh.b.c done":      "url /x?a=1&access_token=*** done",
		"https://oapi.dingtalk.com/robot/send?access_token=abc&timestamp=1&sign=xyz": "https://oapi.dingtalk.com/robot/send?access_token=***&timestamp=1&sign=***",
		"header Authorization: Bearer s3cretTok more":                                "header Authorization: *** more",
		`req {"authorization":"Basic dXNlcjpwYXNz"}`:                                 `req {"authorization":"***"}`,
		"Cookie: easybackup_session=abcdef; other":                                   "Cookie: ***; other",
		// restic、rclone 的环境变量
		"env RESTIC_PASSWORD=hunter2 AWS_SECRET_ACCESS_KEY=abc/def RCLONE_CONFIG=/run/x": "env RESTIC_PASSWORD=*** AWS_SECRET_ACCESS_KEY=*** RCLONE_CONFIG=/run/x",
		"tokens counted: 3": "tokens counted: 3",
		"curl -H X ebk_Qx3l9VtYb0aZ1-_kLmNoPqRsTuVwXyZ0123456789ab /api": "curl -H X *** /api",
		"ebk_short": "ebk_short",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSecretsRedact(t *testing.T) {
	var s Secrets
	s.Add("abc", "AKIAEXAMPLE", "AKIAEXAMPLE-longer", "AKIAEXAMPLE")
	if len(s.values) != 2 {
		t.Fatalf("values %q: short and duplicate values must be skipped", s.values)
	}
	got := s.Redact("Fatal: auth failed for AKIAEXAMPLE-longer and AKIAEXAMPLE, abc stays")
	if got != "Fatal: auth failed for *** and ***, abc stays" {
		t.Fatalf("got %q", got)
	}
	var none *Secrets
	if none.Redact("RESTIC_PASSWORD=x1") != "RESTIC_PASSWORD=***" {
		t.Fatal("nil Secrets should still apply pattern redaction")
	}
}

func TestLoggerRedactsEverything(t *testing.T) {
	var buf bytes.Buffer
	sec := &Secrets{}
	sec.Add("wJalrXUtnFEMI")
	log := New(&buf, slog.LevelDebug, sec).With("endpoint", "https://a:b@dav1/x")
	log.Info("restic: s3 rejected key wJalrXUtnFEMI",
		"password", "hunter2",
		"secretAccessKey", "hunter3",
		"repoPassword", "hunter4",
		"master_key", "hunter5",
		"err", errors.New("dial https://admin:hunter6@dav2: refused"),
		"args", []string{"--option", "x=wJalrXUtnFEMI"},
		slog.Group("storage", "url", "https://x:y@dav3/z"),
	)
	out := buf.String()
	for _, secret := range []string{"hunter2", "hunter3", "hunter4", "hunter5", "hunter6", "wJalrXUtnFEMI", "a:b@", "x:y@"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log leaked %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, "s3 rejected key ***") || !strings.Contains(out, "password=***") {
		t.Fatalf("unexpected output: %s", out)
	}
}
