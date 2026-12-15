package scheduler

import (
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("no tzdata")
	}
	from := time.Date(2026, 12, 15, 1, 30, 0, 0, loc)
	got, err := Next("0 2 * * *", from, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got[0].Equal(time.Date(2026, 12, 15, 2, 0, 0, 0, loc)) || !got[2].Equal(time.Date(2026, 12, 17, 2, 0, 0, 0, loc)) {
		t.Fatalf("%v", got)
	}
	if got, _ := Next("@hourly", from, 1); !got[0].Equal(time.Date(2026, 12, 15, 2, 0, 0, 0, loc)) {
		t.Fatalf("@hourly %v", got)
	}
	for _, bad := range []string{"", "* * *", "0 25 * * *", "CRON_TZ=UTC 0 2 * * *", "*/5 * * * * *"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestScheduler(t *testing.T) {
	s := New(time.UTC, slog.New(slog.NewTextHandler(io.Discard, nil)))
	fired := make(chan struct{}, 4)
	if err := s.Set("plan:1", "* * * * *", func() { fired <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if s.NextRun("plan:1").IsZero() {
		t.Fatal("no next run before start")
	}
	if err := s.Set("plan:2", "bad", func() {}); err == nil {
		t.Fatal("bad spec accepted")
	}
	s.Set("plan:1", "", nil)
	if !s.NextRun("plan:1").IsZero() {
		t.Fatal("empty spec did not remove")
	}
	s.Start()
	s.Stop()
}
