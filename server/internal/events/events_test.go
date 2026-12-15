package events

import (
	"testing"
	"time"
)

func TestBroker(t *testing.T) {
	b := New()
	clock := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return clock }
	a, unsubA := b.Subscribe()
	c, unsubC := b.Subscribe()
	if b.Subscribers() != 2 {
		t.Fatal("two subscribers")
	}
	b.Publish(Event{Type: RunUpdated, Data: map[string]string{"id": "r1"}})
	for _, ch := range []<-chan Event{a, c} {
		if e := <-ch; e.Type != RunUpdated {
			t.Fatalf("%+v", e)
		}
	}

	// 进度每秒最多一次；最后一次总是发出
	b.Progress("r1", 1, false)
	b.Progress("r1", 2, false)
	clock = clock.Add(1100 * time.Millisecond)
	b.Progress("r1", 3, false)
	b.Progress("r1", 4, true)
	var got []any
	for len(a) > 0 {
		got = append(got, (<-a).Data)
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 4 {
		t.Fatalf("progress %v", got)
	}

	// 慢的订阅者不阻塞发布
	for i := 0; i < subBuffer*2; i++ {
		b.Publish(Event{Type: RunUpdated})
	}
	unsubA()
	unsubA()
	unsubC()
	if b.Subscribers() != 0 {
		t.Fatal("unsubscribed")
	}
	if _, ok := <-a; ok {
		// 缓冲里还有事件，读完后通道关闭
		for range a {
		}
	}
}

func TestEncode(t *testing.T) {
	out, err := Encode(Event{Type: RunProgress, Data: map[string]any{"id": "r1", "percent": 0.5}})
	if err != nil || string(out) != "event: run.progress\ndata: {\"id\":\"r1\",\"percent\":0.5}\n\n" {
		t.Fatalf("%q %v", out, err)
	}
}
