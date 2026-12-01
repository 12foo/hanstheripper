// Package event carries state changes and progress reports to the interface.
//
// Events are hints, not the source of truth. A client that connects late, or
// that misses an event because the stream was slow, reads the current state
// from the API instead. Progress is throttled before it is published, so a
// fast encode does not flood the event stream.
package event

import (
	"context"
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
func New() Bus { return nopBus{} }

// nopBus drops everything. It is the placeholder until the SSE endpoint
// exists.
type nopBus struct{}

var _ Bus = nopBus{}

func (nopBus) Publish(Event) {}

func (nopBus) Subscribe(ctx context.Context) (<-chan Event, func()) {
	ch := make(chan Event)
	return ch, func() {}
}
