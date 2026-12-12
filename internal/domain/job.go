package domain

import (
	"context"
	"time"
)

type RawJob struct {
	ID          string
	Source      string
	Company     string
	Title       string
	Location    string
	URL         string
	Description string
	PostedAt    time.Time
	FetchedAt   time.Time
}

type Evaluation struct {
	Score      int      `json:"score"`
	IsFullTime bool     `json:"is_full_time"`
	Location   string   `json:"location"`
	WorkMode   string   `json:"work_mode"`
	KeyStack   []string `json:"key_stack"`
	WhyFit     string   `json:"why_fit"`
}

type ScoredJob struct {
	RawJob
	Eval Evaluation
}

type EventType string

const (
	EventJobScored    EventType = "job.scored"
	EventHighFitFound EventType = "job.high_fit"
)

type Event struct {
	Type      EventType
	Timestamp time.Time
	Job       ScoredJob
}

type JobFetcher interface {
	Name() string
	Fetch(ctx context.Context) ([]RawJob, error)
}

type DedupRepository interface {
	Has(url string) bool
	Mark(url string)
	Flush() error
}

type RateLimiter interface {
	Wait(ctx context.Context) error
}

type JobScorer interface {
	Evaluate(ctx context.Context, job RawJob) (Evaluation, error)
}

type Publisher interface {
	Publish(ctx context.Context, event Event) error
}

type Subscriber interface {
	Subscribe(topic EventType, buffer int) (<-chan Event, func())
}

type EventBus interface {
	Publisher
	Subscriber
	Close()
}
