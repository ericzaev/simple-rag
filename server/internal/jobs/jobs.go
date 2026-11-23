// Package jobs runs River workers in the same process as the API (ADR 0002).
// Callers enqueue with the returned client's InsertTx inside the transaction that made the change.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"rag-assistant/server/internal/auth"
)

// New builds the River client with every worker registered. Call Start to work jobs.
// On Stop, running jobs get SoftStopTimeout to finish before their contexts are cancelled.
func New(pool *pgxpool.Pool, logger *slog.Logger, authSvc *auth.Service) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &purgeSessionsWorker{auth: authSvc})
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:          logger,
		SoftStopTimeout: SoftStopTimeout,
		Queues:          map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}},
		Workers:         workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
				return PurgeSessionsArgs{}, nil
			}, &river.PeriodicJobOpts{RunOnStart: true}),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating river client: %w", err)
	}
	return c, nil
}

// SoftStopTimeout is how long Stop lets running jobs finish before cancelling them.
const SoftStopTimeout = 8 * time.Second

// PurgeSessionsArgs deletes expired sessions.
type PurgeSessionsArgs struct{}

func (PurgeSessionsArgs) Kind() string { return "purge_expired_sessions" }

type purgeSessionsWorker struct {
	river.WorkerDefaults[PurgeSessionsArgs]
	auth *auth.Service
}

func (w *purgeSessionsWorker) Timeout(*river.Job[PurgeSessionsArgs]) time.Duration {
	return time.Minute
}

func (w *purgeSessionsWorker) Work(ctx context.Context, _ *river.Job[PurgeSessionsArgs]) error {
	_, err := w.auth.PurgeExpiredSessions(ctx)
	return err
}
