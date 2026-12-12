package sink_test

import (
	"path/filepath"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/sink"
	"github.com/xuri/excelize/v2"
)

func TestExcelSink_AppendJobs(t *testing.T) {
	xlsxPath := filepath.Join(t.TempDir(), "jobs_tracker.xlsx")

	batch1 := []domain.ScoredJob{
		{
			RawJob: domain.RawJob{
				Company: "Razorpay",
				Title:   "SDE-2 Backend",
				URL:     "https://boards.greenhouse.io/razorpay/jobs/1",
			},
			Eval: domain.Evaluation{
				Score:    9,
				Location: "Bengaluru",
				WorkMode: "Hybrid",
				KeyStack: []string{"Go", "PostgreSQL"},
				WhyFit:   "Direct Go and SQL match",
			},
		},
	}

	batch2 := []domain.ScoredJob{
		{
			RawJob: domain.RawJob{
				Company: "CRED",
				Title:   "Backend Engineer",
				URL:     "https://jobs.lever.co/cred/2",
			},
			Eval: domain.Evaluation{
				Score:    8,
				Location: "Bengaluru",
				WorkMode: "Onsite",
				KeyStack: []string{"Go", "Redis"},
				WhyFit:   "High-throughput caching experience",
			},
		},
	}

	if err := sink.AppendJobs(xlsxPath, batch1); err != nil {
		t.Fatalf("first append failed: %v", err)
	}
	if err := sink.AppendJobs(xlsxPath, batch2); err != nil {
		t.Fatalf("second append failed: %v", err)
	}

	f, err := excelize.OpenFile(xlsxPath)
	if err != nil {
		t.Fatalf("open generated workbook: %v", err)
	}
	defer f.Close()

	rows, err := f.GetRows("Sheet1")
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 1 header row + 2 job rows, got %d rows", len(rows))
	}
	if rows[0][1] != "Company" || rows[1][1] != "Razorpay" || rows[2][1] != "CRED" {
		t.Fatalf("unexpected sheet contents: %+v", rows)
	}
}
