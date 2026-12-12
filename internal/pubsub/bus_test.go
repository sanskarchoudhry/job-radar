package pubsub_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/pubsub"
)

func TestChannelBus(t *testing.T) {
	t.Run("fans out events to matching topic subscribers only", func(t *testing.T) {
		bus := pubsub.NewChannelBus()
		defer bus.Close()

		var eb domain.EventBus = bus

		sub1, unsub1 := eb.Subscribe(domain.EventJobScored, 2)
		defer unsub1()

		sub2, unsub2 := eb.Subscribe(domain.EventJobScored, 2)
		defer unsub2()

		highSub, unsubHigh := eb.Subscribe(domain.EventHighFitFound, 2)
		defer unsubHigh()

		ev := domain.Event{
			Type:      domain.EventJobScored,
			Timestamp: time.Now().UTC(),
			Job: domain.ScoredJob{
				RawJob: domain.RawJob{Title: "Backend Go Engineer"},
			},
		}

		if err := eb.Publish(context.Background(), ev); err != nil {
			t.Fatalf("publish failed: %v", err)
		}

		if got := <-sub1; got.Job.Title != "Backend Go Engineer" {
			t.Fatalf("sub1 got unexpected title: %q", got.Job.Title)
		}
		if got := <-sub2; got.Job.Title != "Backend Go Engineer" {
			t.Fatalf("sub2 got unexpected title: %q", got.Job.Title)
		}
		if len(highSub) != 0 {
			t.Fatalf("expected 0 events on unrelated topic, got %d", len(highSub))
		}
	})

	t.Run("unsubscribe closes subscriber channel safely", func(t *testing.T) {
		bus := pubsub.NewChannelBus()
		defer bus.Close()

		sub, unsub := bus.Subscribe(domain.EventJobScored, 1)
		unsub()
		unsub() // idempotent unsubscribe check

		if _, open := <-sub; open {
			t.Fatal("expected unsubscribed channel to be closed")
		}

		if err := bus.Publish(context.Background(), domain.Event{Type: domain.EventJobScored}); err != nil {
			t.Fatalf("publish after unsubscribe should not fail: %v", err)
		}
	})

	t.Run("close rejects future publishes and closes active subscribers", func(t *testing.T) {
		bus := pubsub.NewChannelBus()
		sub, _ := bus.Subscribe(domain.EventHighFitFound, 1)

		bus.Close()
		bus.Close() // idempotent close check

		if _, open := <-sub; open {
			t.Fatal("expected subscriber channel to close on bus.Close()")
		}

		err := bus.Publish(context.Background(), domain.Event{Type: domain.EventHighFitFound})
		if !errors.Is(err, pubsub.ErrBusClosed) {
			t.Fatalf("expected ErrBusClosed, got %v", err)
		}
	})

	t.Run("handles concurrent publish and subscribe safely", func(t *testing.T) {
		bus := pubsub.NewChannelBus()
		defer bus.Close()

		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ch, unsub := bus.Subscribe(domain.EventJobScored, 16)
				defer unsub()
				_ = bus.Publish(context.Background(), domain.Event{Type: domain.EventJobScored})
				select {
				case <-ch:
				default:
				}
			}()
		}
		wg.Wait()
	})
}
