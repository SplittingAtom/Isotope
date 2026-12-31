package history

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Usage is what is under management: every instance of every database, a stopped one with its
// storage only.
type Usage struct {
	Databases, CPUMillis, MemoryBytes, StorageBytes int64
}

// Peak is the most of each amount in one calendar month, in UTC. They need not have been at the
// same time.
type Peak struct {
	Month time.Time
	Usage
}

// BackupStorage is what the backups of a project take.
type BackupStorage struct {
	Project    string
	Bytes      int64
	MeasuredAt time.Time
}

// Most returns the larger of each amount.
func (u Usage) Most(v Usage) Usage {
	return Usage{max(u.Databases, v.Databases), max(u.CPUMillis, v.CPUMillis), max(u.MemoryBytes, v.MemoryBytes), max(u.StorageBytes, v.StorageBytes)}
}

// WithNow counts what is in use now in the peaks, which are the latest month first. The next look
// at it records it.
func WithNow(peaks []Peak, now time.Time, u Usage) []Peak {
	month := monthOf(now)
	if len(peaks) > 0 && peaks[0].Month.Equal(month) {
		return append([]Peak{{month, peaks[0].Most(u)}}, peaks[1:]...)
	}
	return append([]Peak{{month, u}}, peaks...)
}

func monthOf(now time.Time) time.Time {
	return time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
}

// SaveUsage raises the peaks of the month that now is in.
func (s *Store) SaveUsage(ctx context.Context, now time.Time, u Usage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO usage_peaks AS p (month, databases, cpu_millis, memory_bytes, storage_bytes) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (month) DO UPDATE SET databases = greatest(p.databases, excluded.databases), cpu_millis = greatest(p.cpu_millis, excluded.cpu_millis),
			memory_bytes = greatest(p.memory_bytes, excluded.memory_bytes), storage_bytes = greatest(p.storage_bytes, excluded.storage_bytes)`,
		monthOf(now), u.Databases, u.CPUMillis, u.MemoryBytes, u.StorageBytes)
	return err
}

// Peaks returns every month there is, the latest first.
func (s *Store) Peaks(ctx context.Context) ([]Peak, error) {
	rows, err := s.pool.Query(ctx, "SELECT month, databases, cpu_millis, memory_bytes, storage_bytes FROM usage_peaks ORDER BY month DESC")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Peak, err error) {
		err = row.Scan(&p.Month, &p.Databases, &p.CPUMillis, &p.MemoryBytes, &p.StorageBytes)
		return p, err
	})
}

// SaveBackupStorage keeps the latest measurement of a project.
func (s *Store) SaveBackupStorage(ctx context.Context, b BackupStorage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO backup_storage (project, bytes, measured_at) VALUES ($1, $2, $3)
		ON CONFLICT (project) DO UPDATE SET bytes = excluded.bytes, measured_at = excluded.measured_at`, b.Project, b.Bytes, b.MeasuredAt)
	return err
}

// KeepBackupStorage forgets projects other than those named.
func (s *Store) KeepBackupStorage(ctx context.Context, projects []string) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM backup_storage WHERE NOT project = ANY($1)", projects)
	return err
}

// BackupStorage returns the latest measurement of each project.
func (s *Store) BackupStorage(ctx context.Context) ([]BackupStorage, error) {
	rows, err := s.pool.Query(ctx, "SELECT project, bytes, measured_at FROM backup_storage ORDER BY project")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[BackupStorage])
}
