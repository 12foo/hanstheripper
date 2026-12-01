// Package event carries state changes and progress reports to the interface.
//
// Events are hints, not the source of truth. A client that connects late, or
// that misses an event because the stream was slow, reads the current state
// from the API instead. Progress is throttled before it is published, so a
// fast encode does not flood the event stream.
package event

import (
	"context"
	"sync"
	"time"

	"hanstheripper/internal/domain"
)

// Type is the kind of an event.
type Type string

const (
	// DiscChanged says that a disc row changed; the client re-reads it.
	DiscChanged Type = "disc_changed"
	// TitleChanged says that a title row changed; the client re-reads it.
	TitleChanged Type = "title_changed"
	// ScanChanged says that the state of the drive scan changed; the client
	// re-reads the drive status.
	ScanChanged Type = "scan_changed"
	// Progress carries a progress report for one title.
	Progress Type = "progress"
)

// Event is one message on the stream.
type Event struct {
	Type     Type
	DiscID   string
	TitleID  int64
	Progress *domain.Progress
	// Stage names the stage that reported the progress, so a stalled stage
	// is visible without reading the title rows.
	Stage domain.Stage
	At    time.Time
}

// Bus fans events out to subscribers. Publish must not block: a subscriber
// that cannot keep up loses events and falls back to reading the state.
type Bus interface {
	Publish(Event)
	// Subscribe returns a channel of events and a function that releases the
	// subscription. The channel is closed when ctx is done or the release
	// function is called.
	Subscribe(ctx context.Context) (<-chan Event, func())
}

// New returns the in-process bus.
func New() Bus {
	return &bus{subscribers: map[int]chan Event{}}
}

// subscriberBuffer is how many events a slow subscriber may fall behind
// before it loses them. Losing events is safe by design: the client re-reads
// the state after every event it does receive, and the state is the truth.
const subscriberBuffer = 16

type bus struct {
	mu          sync.Mutex
	next        int
	subscribers map[int]chan Event
}

var _ Bus = (*bus)(nil)

func (b *bus) Publish(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, ch := range b.subscribers {
		select {
		case ch <- ev:
		default:
			// The subscriber is behind. Dropping the event costs it one
			// refresh, not correctness.
		}
	}
}

func (b *bus) Subscribe(ctx context.Context) (<-chan Event, func()) {
	ch := make(chan Event, subscriberBuffer)

	b.mu.Lock()
	id := b.next
	b.next++
	b.subscribers[id] = ch
	b.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subscribers, id)
			b.mu.Unlock()
			// The channel is closed under no lock here, but no sender can be
			// holding it any more: Publish only sees subscribers in the map
			// and it holds the lock while sending.
			close(ch)
		})
	}

	go func() {
		<-ctx.Done()
		release()
	}()

	return ch, release
}
