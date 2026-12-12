package store

import (
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type FileDedupStore struct {
	mu    sync.RWMutex
	path  string
	dirty bool
	seen  map[string]time.Time
}

var _ domain.DedupRepository = (*FileDedupStore)(nil)

func NewFileDedupStore(path string) (*FileDedupStore, error) {
	s := &FileDedupStore{
		path: path,
		seen: make(map[string]time.Time),
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}

	if err := json.Unmarshal(data, &s.seen); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *FileDedupStore) Has(url string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.seen[url]
	return ok
}

func (s *FileDedupStore) Mark(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.seen[url]; !exists {
		s.seen[url] = time.Now().UTC()
		s.dirty = true
	}
}

func (s *FileDedupStore) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.dirty {
		return nil
	}

	data, err := json.MarshalIndent(s.seen, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := s.path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return err
	}

	s.dirty = false
	return nil
}
