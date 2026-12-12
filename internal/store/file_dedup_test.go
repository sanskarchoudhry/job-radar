package store_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/store"
)

func TestFileDedupStore(t *testing.T) {
	t.Run("tracks unseen and marked URLs", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seen.json")
		s, err := store.NewFileDedupStore(path)
		if err != nil {
			t.Fatalf("unexpected init error: %v", err)
		}

		// Compile-time check that *FileDedupStore implements domain.DedupRepository
		var repo domain.DedupRepository = s

		url := "https://boards.greenhouse.io/razorpay/jobs/123"
		if repo.Has(url) {
			t.Fatalf("expected %s to be unseen initially", url)
		}

		repo.Mark(url)
		if !repo.Has(url) {
			t.Fatalf("expected %s to be marked as seen", url)
		}
	})

	t.Run("persists marked URLs across reloads", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seen.json")
		s1, err := store.NewFileDedupStore(path)
		if err != nil {
			t.Fatalf("unexpected init error: %v", err)
		}

		url := "https://jobs.lever.co/cred/abc-456"
		s1.Mark(url)
		if err := s1.Flush(); err != nil {
			t.Fatalf("flush failed: %v", err)
		}

		s2, err := store.NewFileDedupStore(path)
		if err != nil {
			t.Fatalf("reload failed: %v", err)
		}
		if !s2.Has(url) {
			t.Fatalf("expected reloaded store to contain %s", url)
		}
	})

	t.Run("handles concurrent reads and writes safely", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seen.json")
		s, err := store.NewFileDedupStore(path)
		if err != nil {
			t.Fatalf("unexpected init error: %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				u := fmt.Sprintf("https://example.com/job/%d", id%10)
				_ = s.Has(u)
				s.Mark(u)
				_ = s.Has(u)
			}(i)
		}
		wg.Wait()

		if err := s.Flush(); err != nil {
			t.Fatalf("concurrent flush failed: %v", err)
		}
	})
}
