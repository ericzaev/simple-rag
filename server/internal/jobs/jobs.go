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
// transcribeTimeout bounds one transcription; at most MaxTranscribeTimeout.
func New(pool *pgxpool.Pool, logger *slog.Logger, authSvc *auth.Service, kn *knowledge.Service, transcribeTimeout time.Duration) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &purgeSessionsWorker{auth: authSvc})
	river.AddWorker(workers, &indexDocumentWorker{kn: kn})
	river.AddWorker(workers, &transcribeDocumentWorker{kn: kn, timeout: transcribeTimeout})
	river.AddWorker(workers, &dropVectorsWorker{kn: kn})
	river.AddWorker(workers, &syncPayloadWorker{kn: kn})
	river.AddWorker(workers, &payloadIndexWorker{kn: kn})
	river.AddWorker(workers, &payloadIndexesWorker{kn: kn})
	river.AddWorker(workers, &failInterruptedWorker{kn: kn})
	river.AddWorker(workers, &deleteDocumentWorker{kn: kn})
	river.AddWorker(workers, &embedChunkWorker{kn: kn})
	river.AddWorker(workers, &reconcileWorker{kn: kn})
	river.AddWorker(workers, &reindexWorker{kn: kn})
	river.AddWorker(workers, &switchCollectionWorker{kn: kn})
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:               logger,
		SoftStopTimeout:      SoftStopTimeout,
		RescueStuckJobsAfter: RescueStuckJobsAfter,
		Queues:               map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}, knowledge.PayloadQueue: {MaxWorkers: 1}},
		Workers:              workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
				return PurgeSessionsArgs{}, nil
			}, &river.PeriodicJobOpts{RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(5*time.Minute), func() (river.JobArgs, *river.InsertOpts) {
				return FailInterruptedWorkArgs{}, nil
			}, &river.PeriodicJobOpts{RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
				return EnsurePayloadIndexesArgs{}, nil
			}, &river.PeriodicJobOpts{RunOnStart: true}),
			river.NewPeriodicJob(nightly{}, func() (river.JobArgs, *river.InsertOpts) {
				return ReconcileVectorsArgs{}, nil
			}, nil),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating river client: %w", err)
	}
	return c, nil
}

// RescueStuckJobsAfter is when River takes a running job for dead and runs it again.
const RescueStuckJobsAfter = time.Hour

// MaxTranscribeTimeout leaves a transcription, and the settling of its failure, a wide margin
// before River would rescue it and start a second run.
const MaxTranscribeTimeout = RescueStuckJobsAfter - 10*time.Minute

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

type transcribeDocumentWorker struct {
	river.WorkerDefaults[knowledge.TranscribeDocumentArgs]
	kn      *knowledge.Service
	timeout time.Duration
}

// Timeout: a long recording takes minutes to transcribe, far past River's default of one.
func (w *transcribeDocumentWorker) Timeout(*river.Job[knowledge.TranscribeDocumentArgs]) time.Duration {
	return w.timeout
}

func (w *transcribeDocumentWorker) Work(ctx context.Context, job *river.Job[knowledge.TranscribeDocumentArgs]) error {
	return w.kn.TranscribeDocument(ctx, job.Args.DocumentID, job.Attempt >= job.MaxAttempts)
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

type syncPayloadWorker struct {
	river.WorkerDefaults[knowledge.SyncPayloadArgs]
	kn *knowledge.Service
}

func (w *syncPayloadWorker) Timeout(*river.Job[knowledge.SyncPayloadArgs]) time.Duration {
	return time.Minute
}

func (w *syncPayloadWorker) Work(ctx context.Context, job *river.Job[knowledge.SyncPayloadArgs]) error {
	return w.kn.SyncPayload(ctx, job.Args.DocumentID, job.Attempt >= job.MaxAttempts)
}

type payloadIndexWorker struct {
	river.WorkerDefaults[knowledge.CreatePayloadIndexArgs]
	kn *knowledge.Service
}

func (w *payloadIndexWorker) Timeout(*river.Job[knowledge.CreatePayloadIndexArgs]) time.Duration {
	return time.Minute
}

func (w *payloadIndexWorker) Work(ctx context.Context, job *river.Job[knowledge.CreatePayloadIndexArgs]) error {
	return w.kn.CreatePayloadIndex(ctx, job.Args, job.Attempt >= job.MaxAttempts)
}

// EnsurePayloadIndexesArgs enqueues a payload index job for every Metadata Field: fields made
// before indexes existed, or whose index job failed, get one.
type EnsurePayloadIndexesArgs struct{}

func (EnsurePayloadIndexesArgs) Kind() string { return "ensure_payload_indexes" }

type payloadIndexesWorker struct {
	river.WorkerDefaults[EnsurePayloadIndexesArgs]
	kn *knowledge.Service
}

func (w *payloadIndexesWorker) Timeout(*river.Job[EnsurePayloadIndexesArgs]) time.Duration {
	return time.Minute
}

func (w *payloadIndexesWorker) Work(ctx context.Context, _ *river.Job[EnsurePayloadIndexesArgs]) error {
	return w.kn.EnqueuePayloadIndexes(ctx)
}

// FailInterruptedWorkArgs fails Documents left queued, transcribing or indexing, and re-indexes left
// running, with no job to finish them.
type FailInterruptedWorkArgs struct{}

// Kind keeps its first name, so jobs already queued under it still run.
func (FailInterruptedWorkArgs) Kind() string { return "fail_interrupted_indexing" }

type failInterruptedWorker struct {
	river.WorkerDefaults[FailInterruptedWorkArgs]
	kn *knowledge.Service
}

func (w *failInterruptedWorker) Timeout(*river.Job[FailInterruptedWorkArgs]) time.Duration {
	return time.Minute
}

func (w *failInterruptedWorker) Work(ctx context.Context, _ *river.Job[FailInterruptedWorkArgs]) error {
	_, err := w.kn.FailInterruptedWork(ctx)
	return err
}

type deleteDocumentWorker struct {
	river.WorkerDefaults[knowledge.DeleteDocumentArgs]
	kn *knowledge.Service
}

func (w *deleteDocumentWorker) Timeout(*river.Job[knowledge.DeleteDocumentArgs]) time.Duration {
	return time.Minute
}

func (w *deleteDocumentWorker) Work(ctx context.Context, job *river.Job[knowledge.DeleteDocumentArgs]) error {
	return w.kn.RemoveDocument(ctx, job.Args.KnowledgeBaseID, job.Args.DocumentID, job.Attempt >= job.MaxAttempts)
}

type embedChunkWorker struct {
	river.WorkerDefaults[knowledge.EmbedChunkArgs]
	kn *knowledge.Service
}

func (w *embedChunkWorker) Timeout(*river.Job[knowledge.EmbedChunkArgs]) time.Duration {
	return 2 * time.Minute
}

func (w *embedChunkWorker) Work(ctx context.Context, job *river.Job[knowledge.EmbedChunkArgs]) error {
	return w.kn.EmbedChunk(ctx, job.Args.ChunkID, job.Attempt >= job.MaxAttempts)
}

type reindexWorker struct {
	river.WorkerDefaults[knowledge.ReindexArgs]
	kn *knowledge.Service
}

// Timeout: about 50k Chunks take minutes to embed again; this stays clear of River's rescue.
func (w *reindexWorker) Timeout(*river.Job[knowledge.ReindexArgs]) time.Duration {
	return RescueStuckJobsAfter - 15*time.Minute
}

func (w *reindexWorker) Work(ctx context.Context, job *river.Job[knowledge.ReindexArgs]) error {
	return w.kn.Reindex(ctx, job.Args, job.Attempt >= job.MaxAttempts)
}

type switchCollectionWorker struct {
	river.WorkerDefaults[knowledge.SwitchCollectionArgs]
	kn *knowledge.Service
}

func (w *switchCollectionWorker) Timeout(*river.Job[knowledge.SwitchCollectionArgs]) time.Duration {
	return time.Minute
}

func (w *switchCollectionWorker) Work(ctx context.Context, job *river.Job[knowledge.SwitchCollectionArgs]) error {
	return w.kn.SwitchCollection(ctx, job.Args, job.Attempt >= job.MaxAttempts)
}

// ReconcileVectorsArgs deletes vectors whose Chunk is gone from Postgres. It runs nightly.
type ReconcileVectorsArgs struct{}

func (ReconcileVectorsArgs) Kind() string { return "reconcile_vectors" }

type reconcileWorker struct {
	river.WorkerDefaults[ReconcileVectorsArgs]
	kn *knowledge.Service
}

// Timeout: about 50k vectors take seconds; this leaves room for far more.
func (w *reconcileWorker) Timeout(*river.Job[ReconcileVectorsArgs]) time.Duration {
	return 30 * time.Minute
}

func (w *reconcileWorker) Work(ctx context.Context, _ *river.Job[ReconcileVectorsArgs]) error {
	_, err := w.kn.ReconcileVectors(ctx)
	return err
}

// nightly is a River schedule for 03:00 every day, in the server's time zone.
type nightly struct{}

func (nightly) Next(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
