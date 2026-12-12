package pubsub

import (
	"context"
	"errors"
	"sync"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

var ErrBusClosed = errors.New("event bus is closed")

type ChannelBus struct {
	mu     sync.RWMutex
	closed bool
	nextID uint64
	subs   map[domain.EventType]map[uint64]chan domain.Event
}

var _ domain.EventBus = (*ChannelBus)(nil)

func NewChannelBus() *ChannelBus {
	return &ChannelBus{
		subs: make(map[domain.EventType]map[uint64]chan domain.Event),
	}
}

func (b *ChannelBus) Subscribe(topic domain.EventType, buffer int) (<-chan domain.Event, func()) {
	if buffer < 1 {
		buffer = 1
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan domain.Event, buffer)
	if b.closed {
		close(ch)
		return ch, func() {}
	}

	id := b.nextID
	b.nextID++

	if b.subs[topic] == nil {
		b.subs[topic] = make(map[uint64]chan domain.Event)
	}
	b.subs[topic][id] = ch

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if topicSubs, ok := b.subs[topic]; ok {
				if subCh, exists := topicSubs[id]; exists {
					delete(topicSubs, id)
					close(subCh)
				}
			}
		})
	}

	return ch, unsubscribe
}

func (b *ChannelBus) Publish(ctx context.Context, event domain.Event) error {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return ErrBusClosed
	}

	for _, ch := range b.subs[event.Type] {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ch <- event:
		}
	}
	return nil
}

func (b *ChannelBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}
	b.closed = true

	for topic, topicSubs := range b.subs {
		for id, ch := range topicSubs {
			close(ch)
			delete(topicSubs, id)
		}
		delete(b.subs, topic)
	}
}
