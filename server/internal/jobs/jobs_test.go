package jobs_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

func TestJobEnqueuedInTransactionIsWorkedInProcess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testkit.NewPool(t)

	var expired, live int
	mustExec := func(sql string) {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO users (email, password_hash, role) VALUES ('a@example.com', 'x', 'admin')`)
	mustExec(`INSERT INTO sessions (token_hash, user_id, expires_at)
		SELECT 'old'::bytea, id, now() - interval '1 hour' FROM users UNION ALL
		SELECT 'new'::bytea, id, now() + interval '1 hour' FROM users`)

	kn, err := knowledge.New(pool, nil, nil, t.TempDir(), extract.Limits{}, slog.Default()) // the interrupted-indexing sweep runs on start
	if err != nil {
		t.Fatal(err)
	}
	client, err := jobs.New(pool, slog.New(slog.DiscardHandler), auth.New(pool), kn, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	events, cancel := client.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer cancel()

	var jobID int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		res, err := client.InsertTx(ctx, tx, jobs.PurgeSessionsArgs{}, nil)
		if err == nil {
			jobID = res.Job.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Stop(context.Background()) })

	timeout := time.After(15 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-events:
			if ev.Job.ID != jobID {
				continue // the periodic run-on-start copy
			}
			if ev.Kind != river.EventKindJobCompleted {
				t.Fatalf("job failed: %+v", ev.Job.Errors)
			}
			done = true
		case <-timeout:
			t.Fatal("job not worked within 15s")
		}
	}

	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE expires_at <= now()), count(*) FILTER (WHERE expires_at > now()) FROM sessions`).Scan(&expired, &live); err != nil {
		t.Fatal(err)
	}
	if expired != 0 || live != 1 {
		t.Errorf("want only the live session left, got expired=%d live=%d", expired, live)
	}
}
