package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/project"
)

// Amounts are in use together. Every instance of a database counts, and a stopped one with its
// storage only.
type Amounts struct {
	Databases    int64 `json:"databases"`
	CPUMillis    int64 `json:"cpuMillis" doc:"Thousandths of a processor."`
	MemoryBytes  int64 `json:"memoryBytes"`
	StorageBytes int64 `json:"storageBytes"`
}

// MonthPeak is the most of each amount in a month.
type MonthPeak struct {
	Month string `json:"month" example:"2027-01" doc:"Calendar month in UTC."`
	Amounts
}

// ProjectBackups is what the backups of a project take.
type ProjectBackups struct {
	Project    string    `json:"project"`
	Bytes      int64     `json:"bytes" doc:"Those of deleted databases count too."`
	MeasuredAt time.Time `json:"measuredAt"`
}

// Usage is what the installation has under management.
type Usage struct {
	Current Amounts          `json:"current"`
	Peaks   []MonthPeak      `json:"peaks" nullable:"false" doc:"The most of each amount in each month, the latest month first. They need not have been at the same time. It is looked at once a minute."`
	Backups []ProjectBackups `json:"backups" nullable:"false" doc:"Added up once an hour."`
}

func (s *server) usage(api huma.API) {
	add(api, s, "platform", "get-usage", http.MethodGet, "/usage", "What is under management now and in each month, as a platform administrator", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[Usage], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			now, err := project.UsedByAll(ctx, s.Client)
			if err != nil {
				return nil, err
			}
			peaks, err := s.History.Peaks(ctx)
			if err != nil {
				return nil, err
			}
			backups, err := s.History.BackupStorage(ctx)
			if err != nil {
				return nil, err
			}
			out := Usage{Current: Amounts(now.Usage()), Peaks: []MonthPeak{}, Backups: []ProjectBackups{}}
			for _, p := range history.WithNow(peaks, time.Now(), now.Usage()) {
				out.Peaks = append(out.Peaks, MonthPeak{p.Month.Format("2006-01"), Amounts(p.Usage)})
			}
			for _, b := range backups {
				out.Backups = append(out.Backups, ProjectBackups(b))
			}
			return &body[Usage]{out}, nil
		})
}
