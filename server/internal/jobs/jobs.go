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
	"rag-assistant/server/internal/knowledge"
)

// New builds the River client with every worker registered. Call Start to work jobs.
// On Stop, running jobs get SoftStopTimeout to finish before their contexts are cancelled.
func New(pool *pgxpool.Pool, logger *slog.Logger, authSvc *auth.Service, kn *knowledge.Service) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &purgeSessionsWorker{auth: authSvc})
	river.AddWorker(workers, &indexDocumentWorker{kn: kn})
	river.AddWorker(workers, &dropVectorsWorker{kn: kn})
	river.AddWorker(workers, &failInterruptedWorker{kn: kn})
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:          logger,
		SoftStopTimeout: SoftStopTimeout,
		Queues:          map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}},
		Workers:         workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
				return PurgeSessionsArgs{}, nil
			}, &river.PeriodicJobOpts{RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(5*time.Minute), func() (river.JobArgs, *river.InsertOpts) {
				return FailInterruptedIndexingArgs{}, nil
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

type indexDocumentWorker struct {
	river.WorkerDefaults[knowledge.IndexDocumentArgs]
	kn *knowledge.Service
}

// IndexDocumentTimeout bounds one index_document attempt, leaving room for a large
// Document's extraction and embedding batches.
const IndexDocumentTimeout = 10 * time.Minute

func (w *indexDocumentWorker) Timeout(*river.Job[knowledge.IndexDocumentArgs]) time.Duration {
	return IndexDocumentTimeout
}

func (w *indexDocumentWorker) Work(ctx context.Context, job *river.Job[knowledge.IndexDocumentArgs]) error {
	return w.kn.IndexDocument(ctx, job.Args.DocumentID, job.Attempt >= job.MaxAttempts)
}

type dropVectorsWorker struct {
	river.WorkerDefaults[knowledge.DropVectorsArgs]
	kn *knowledge.Service
}

func (w *dropVectorsWorker) Timeout(*river.Job[knowledge.DropVectorsArgs]) time.Duration {
	return time.Minute
}

func (w *dropVectorsWorker) Work(ctx context.Context, job *river.Job[knowledge.DropVectorsArgs]) error {
	return w.kn.DropVectors(ctx, job.Args.KnowledgeBaseID)
}

// FailInterruptedIndexingArgs fails Documents left queued or indexing with no job to finish them.
type FailInterruptedIndexingArgs struct{}

func (FailInterruptedIndexingArgs) Kind() string { return "fail_interrupted_indexing" }

type failInterruptedWorker struct {
	river.WorkerDefaults[FailInterruptedIndexingArgs]
	kn *knowledge.Service
}

func (w *failInterruptedWorker) Timeout(*river.Job[FailInterruptedIndexingArgs]) time.Duration {
	return time.Minute
}

func (w *failInterruptedWorker) Work(ctx context.Context, _ *river.Job[FailInterruptedIndexingArgs]) error {
	_, err := w.kn.FailInterruptedIndexing(ctx)
	return err
}
