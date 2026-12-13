package notifier

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type NtfyNotifier struct {
	baseURL string
	topic   string
	client  *http.Client
}

func NewNtfyNotifier(baseURL, topic string, client *http.Client) *NtfyNotifier {
	if baseURL == "" {
		baseURL = "https://ntfy.sh"
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &NtfyNotifier{
		baseURL: strings.TrimRight(baseURL, "/"),
		topic:   strings.TrimSpace(topic),
		client:  client,
	}
}

func (n *NtfyNotifier) Enabled() bool {
	return n.topic != ""
}

func (n *NtfyNotifier) Notify(ctx context.Context, job domain.ScoredJob) error {
	if !n.Enabled() {
		return nil
	}

	endpoint := fmt.Sprintf("%s/%s", n.baseURL, n.topic)
	title := fmt.Sprintf("[%d/10] %s - %s", job.Eval.Score, job.Company, job.Title)

	var body strings.Builder
	fmt.Fprintf(&body, "Location: %s (%s)\n", job.Eval.Location, job.Eval.WorkMode)
	if len(job.Eval.KeyStack) > 0 {
		fmt.Fprintf(&body, "Stack: %s\n", strings.Join(job.Eval.KeyStack, ", "))
	}
	if job.Eval.WhyFit != "" {
		fmt.Fprintf(&body, "Why: %s\n", job.Eval.WhyFit)
	}
	fmt.Fprintf(&body, "\nApply: %s", job.URL)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body.String()))
	if err != nil {
		return err
	}
	req.Header.Set("Title", title)
	req.Header.Set("Priority", "high")
	req.Header.Set("Tags", "briefcase")
	if job.URL != "" {
		req.Header.Set("Click", job.URL)
		req.Header.Set("Actions", fmt.Sprintf("view, Apply Now, %s", job.URL))
	}

	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy HTTP %d", resp.StatusCode)
	}
	return nil
}
