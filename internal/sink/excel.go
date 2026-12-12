package sink

import (
	"os"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/xuri/excelize/v2"
)

const sheetName = "Sheet1"

func AppendJobs(path string, jobs []domain.ScoredJob) error {
	if len(jobs) == 0 {
		return nil
	}

	f, err := excelize.OpenFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		f = excelize.NewFile()
		if err := initSheet(f); err != nil {
			return err
		}
	}
	defer f.Close()

	rows, err := f.GetRows(sheetName)
	if err != nil {
		return err
	}
	nextRow := len(rows) + 1

	for _, job := range jobs {
		vals := []any{
			time.Now().Format("2006-01-02 15:04"),
			job.Company,
			job.Title,
			job.Eval.Score,
			job.Eval.Location,
			job.Eval.WorkMode,
			strings.Join(job.Eval.KeyStack, ", "),
			job.Eval.WhyFit,
			job.URL,
			"New",
		}
		for colIdx, val := range vals {
			cell, err := excelize.CoordinatesToCellName(colIdx+1, nextRow)
			if err != nil {
				return err
			}
			if err := f.SetCellValue(sheetName, cell, val); err != nil {
				return err
			}
			if colIdx == 8 { // Apply URL column
				_ = f.SetCellHyperLink(sheetName, cell, job.URL, "External")
			}
		}
		nextRow++
	}

	return f.SaveAs(path)
}

func initSheet(f *excelize.File) error {
	headers := []string{
		"Date Found", "Company", "Role", "Score", "Location",
		"Work Mode", "Key Stack", "Why Fit", "Apply URL", "Status",
	}
	widths := map[string]float64{
		"A": 18, "B": 16, "C": 32, "D": 8, "E": 20,
		"F": 12, "G": 28, "H": 45, "I": 40, "J": 12,
	}

	boldStyle, err := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"#E8EEF5"}, Pattern: 1},
	})
	if err != nil {
		return err
	}

	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheetName, cell, h)
	}
	_ = f.SetCellStyle(sheetName, "A1", "J1", boldStyle)

	for col, w := range widths {
		_ = f.SetColWidth(sheetName, col, col, w)
	}

	return f.SetPanes(sheetName, &excelize.Panes{
		Freeze:      true,
		XSplit:      0,
		YSplit:      1,
		TopLeftCell: "A2",
		ActivePane:  "bottomLeft",
	})
}
