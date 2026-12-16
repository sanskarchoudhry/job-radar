package sink

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

var sheetHeaders = []any{
	"Found At",
	"Company",
	"Role",
	"Score",
	"Location",
	"Work Mode",
	"Key Stack",
	"Why Fit",
	"Apply Link",
	"Status",
}

type GoogleSheetsSink struct {
	svc           *sheets.Service
	spreadsheetID string
	sheetName     string
}

func NewGoogleSheetsSink(ctx context.Context, spreadsheetID, sheetName string, opts ...option.ClientOption) (*GoogleSheetsSink, error) {
	if strings.TrimSpace(spreadsheetID) == "" {
		return nil, fmt.Errorf("spreadsheetID is required")
	}
	if strings.TrimSpace(sheetName) == "" {
		sheetName = "Sheet1"
	}

	clientOpts := append([]option.ClientOption{option.WithScopes(sheets.SpreadsheetsScope)}, opts...)
	svc, err := sheets.NewService(ctx, clientOpts...)
	if err != nil {
		return nil, fmt.Errorf("init google sheets service: %w", err)
	}

	return &GoogleSheetsSink{
		svc:           svc,
		spreadsheetID: strings.TrimSpace(spreadsheetID),
		sheetName:     strings.TrimSpace(sheetName),
	}, nil
}

func (s *GoogleSheetsSink) AppendJobs(ctx context.Context, jobs []domain.ScoredJob) error {
	if len(jobs) == 0 {
		return nil
	}

	if err := s.EnsureHeaders(ctx); err != nil {
		return err
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	rows := make([][]any, 0, len(jobs))
	for _, j := range jobs {
		ts := j.FetchedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		rows = append(rows, []any{
			ts.In(ist).Format("2006-01-02 15:04"),
			j.Company,
			j.Title,
			j.Eval.Score,
			j.Eval.Location,
			j.Eval.WorkMode,
			strings.Join(j.Eval.KeyStack, ", "),
			j.Eval.WhyFit,
			j.URL,
			"New",
		})
	}

	appendRange := fmt.Sprintf("%s!A:J", s.sheetName)
	_, err := s.svc.Spreadsheets.Values.Append(s.spreadsheetID, appendRange, &sheets.ValueRange{
		Values: rows,
	}).ValueInputOption("USER_ENTERED").InsertDataOption("INSERT_ROWS").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("append rows to google sheets: %w", err)
	}
	return nil
}

func (s *GoogleSheetsSink) EnsureHeaders(ctx context.Context) error {
	headerRange := fmt.Sprintf("%s!A1:J1", s.sheetName)
	resp, err := s.svc.Spreadsheets.Values.Get(s.spreadsheetID, headerRange).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("check sheet headers: %w", err)
	}
	if len(resp.Values) > 0 && len(resp.Values[0]) > 0 {
		return nil
	}

	_, err = s.svc.Spreadsheets.Values.Update(s.spreadsheetID, headerRange, &sheets.ValueRange{
		Values: [][]any{sheetHeaders},
	}).ValueInputOption("USER_ENTERED").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("write sheet headers: %w", err)
	}
	return nil
}
