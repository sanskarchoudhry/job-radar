package sink_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/sink"
	"google.golang.org/api/option"
)

func TestGoogleSheetsSink_AppendJobs_InitializesHeadersAndAppendsRows(t *testing.T) {
	var (
		gotHeaderUpdate bool
		appendedRows    [][]any
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/values/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"range":          "Sheet1!A1:J1",
				"majorDimension": "ROWS",
			})

		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/values/"):
			gotHeaderUpdate = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spreadsheetId": "test-sheet-id",
				"updatedRows":   1,
			})

		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, ":append"):
			var payload struct {
				Values [][]any `json:"values"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode append body: %v", err)
			}
			appendedRows = append(appendedRows, payload.Values...)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spreadsheetId": "test-sheet-id",
				"updates": map[string]any{
					"updatedRows": len(payload.Values),
				},
			})

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	gs, err := sink.NewGoogleSheetsSink(
		context.Background(),
		"test-sheet-id",
		"Sheet1",
		option.WithEndpoint(srv.URL+"/"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("NewGoogleSheetsSink: %v", err)
	}

	batch := []domain.ScoredJob{
		{
			RawJob: domain.RawJob{
				Company:   "PAR Technology",
				Title:     "Software Engineer II-Golang",
				URL:       "https://jobs.ashbyhq.com/par/123",
				FetchedAt: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
			},
			Eval: domain.Evaluation{
				Score:    9,
				Location: "Gurugram",
				WorkMode: "Hybrid",
				KeyStack: []string{"Go", "PostgreSQL", "Redis"},
				WhyFit:   "Direct SDE-2 Golang match.",
			},
		},
	}

	if err := gs.AppendJobs(context.Background(), batch); err != nil {
		t.Fatalf("AppendJobs: %v", err)
	}

	if !gotHeaderUpdate {
		t.Fatal("expected header row to be initialized on empty sheet")
	}
	if len(appendedRows) != 1 {
		t.Fatalf("expected 1 appended row, got %d", len(appendedRows))
	}
	row := appendedRows[0]
	if len(row) != 10 {
		t.Fatalf("expected 10 columns, got %d", len(row))
	}
	if row[1] != "PAR Technology" || row[2] != "Software Engineer II-Golang" || row[8] != "https://jobs.ashbyhq.com/par/123" || row[9] != "New" {
		t.Fatalf("unexpected row contents: %+v", row)
	}
}
