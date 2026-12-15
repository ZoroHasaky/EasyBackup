// Package events 是实时推送的中转站：各模块发布事件，SSE 连接订阅（docs/03 §12）。
//
// 事件：run.updated（状态变化）、run.progress（进度，每秒最多一次）、repository.updated（统计、校验结果）、
// alert.updated（概览页的提示）。订阅者处理慢时丢弃旧事件，不阻塞发布方。
package events

import (
	"encoding/json"
	"sync"
	"time"
)

// 事件类型
const (
	RunUpdated        = "run.updated"
	RunProgress       = "run.progress"
	RepositoryUpdated = "repository.updated"
	AlertUpdated      = "alert.updated"
)

// Event 是一条推送。Data 编码成 JSON 放在 SSE 的 data 行里。
type Event struct {
	Type string
	Data any
}

// subBuffer 是每个订阅者的缓冲。满了时丢弃这一条，客户端收到下一条 run.updated 或重连后会拉取完整状态。
const subBuffer = 64

// Broker 把事件分发给所有订阅者。零值不可用，用 New 创建。
type Broker struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
	// lastProgress 按运行 ID 记录上一次发出进度的时间，进度每秒最多推送一次
	lastProgress map[string]time.Time
	now          func() time.Time
}

func New() *Broker {
	return &Broker{subs: map[chan Event]struct{}{}, lastProgress: map[string]time.Time{}, now: time.Now}
}

// Subscribe 返回事件通道和退订函数。
func (b *Broker) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, subBuffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

// Publish 发给所有订阅者，不阻塞。
func (b *Broker) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Progress 发布一个运行的进度，同一个运行每秒最多一次。最后一次进度（final）总是发出。
func (b *Broker) Progress(runID string, data any, final bool) {
	b.mu.Lock()
	now := b.now()
	last, ok := b.lastProgress[runID]
	if !final && ok && now.Sub(last) < time.Second {
		b.mu.Unlock()
		return
	}
	if final {
		delete(b.lastProgress, runID)
	} else {
		b.lastProgress[runID] = now
	}
	b.mu.Unlock()
	b.Publish(Event{Type: RunProgress, Data: data})
}

// Subscribers 返回当前的订阅者数，测试和系统页用。
func (b *Broker) Subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// Encode 把事件写成 SSE 的格式：event 行和 data 行。
func Encode(e Event) ([]byte, error) {
	data, err := json.Marshal(e.Data)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(e.Type)+len(data)+16)
	out = append(out, "event: "...)
	out = append(out, e.Type...)
	out = append(out, "\ndata: "...)
	out = append(out, data...)
	out = append(out, "\n\n"...)
	return out, nil
}
