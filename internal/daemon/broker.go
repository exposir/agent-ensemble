// [INPUT]: 依赖同包 Event、标准库 encoding/json、fmt、sync 与 time
// [OUTPUT]: 导出 Broker（256 帧订阅缓冲、512 帧环形回放、单调 ID 与溢出 resync）、SubscribeFrom、CurrentID 与 MarshalEventSSE
// [POS]: internal/daemon 的 SSE 广播与续传核心，为 /api/events 提供 Last-Event-ID 补发、缺口 resync 与结构化帧序列化
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package daemon

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const (
	brokerSubBuffer = 256
	brokerRingSize  = 512
)

type Broker struct {
	mu        sync.Mutex
	subs      map[chan Event]struct{}
	nextID    uint64
	ring      [brokerRingSize]Event
	ringPos   int
	ringCount int
}

func NewBroker() *Broker {
	return &Broker{subs: make(map[chan Event]struct{})}
}

func (b *Broker) Subscribe() chan Event {
	ch, _, _ := b.SubscribeFrom(0)
	return ch
}

// SubscribeFrom registers a subscriber and replays buffered frames newer than lastID.
// ok=false signals a gap or unknown cursor; the subscriber is still registered for live frames.
func (b *Broker) SubscribeFrom(lastID uint64) (ch chan Event, replay []Event, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch = make(chan Event, brokerSubBuffer)
	b.subs[ch] = struct{}{}
	if lastID == 0 {
		return ch, nil, true
	}
	replay, ok = b.framesAfterLocked(lastID)
	return ch, replay, ok
}

func (b *Broker) Unsubscribe(ch chan Event) {
	if ch == nil {
		return
	}
	b.mu.Lock()
	if _, exists := b.subs[ch]; exists {
		delete(b.subs, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *Broker) CurrentID() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.nextID
}

func (b *Broker) framesAfterLocked(lastID uint64) ([]Event, bool) {
	if lastID > b.nextID {
		return nil, false
	}
	if b.ringCount == 0 {
		return nil, lastID == 0 || lastID == b.nextID
	}
	oldestIdx := (b.ringPos - b.ringCount + brokerRingSize) % brokerRingSize
	oldestID := b.ring[oldestIdx].ID
	if lastID+1 < oldestID {
		return nil, false
	}
	out := make([]Event, 0, b.ringCount)
	for i := 0; i < b.ringCount; i++ {
		ev := b.ring[(oldestIdx+i)%brokerRingSize]
		if ev.ID > lastID {
			out = append(out, ev)
		}
	}
	return out, true
}

func (b *Broker) Publish(ev Event) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	ev.ID = b.nextID
	b.ring[b.ringPos] = ev
	b.ringPos = (b.ringPos + 1) % brokerRingSize
	if b.ringCount < brokerRingSize {
		b.ringCount++
	}
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
			b.drainAndResyncLocked(ch, ev)
		}
	}
}

func (b *Broker) drainAndResyncLocked(ch chan Event, trigger Event) {
drain:
	for {
		select {
		case <-ch:
		default:
			break drain
		}
	}
	resync := Event{
		ID:        trigger.ID,
		Type:      "resync",
		Timestamp: trigger.Timestamp,
		Message:   "event stream overflowed; resync overview required",
	}
	select {
	case ch <- resync:
	default:
	}
}

func MarshalEventSSE(ev Event) string {
	b, _ := json.Marshal(ev)
	if ev.ID > 0 {
		return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, string(b))
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, string(b))
}
