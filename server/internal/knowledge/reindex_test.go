package knowledge_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/testkit"
)

func TestInterruptedReindex_IsFailedBySweepOnlyOnceItsJobIsGoneAndItsRowIsOld(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	p := testkit.Decode[httpapi.Provider](t, a.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "Fake", "base_url": a.app.OpenAI.URL}))
	models := "/api/providers/" + p.Id.String() + "/models"
	old := testkit.Decode[httpapi.Model](t, a.must(http.StatusCreated, "POST", models, map[string]any{"name": "fake-embedding", "type": "embedding"})).Id
	next := testkit.Decode[httpapi.Model](t, a.must(http.StatusCreated, "POST", models, map[string]any{"name": "fake-embedding-2", "type": "embedding"})).Id
	kb := a.createKB(kbBody("Signs", old))
	a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")

	release := a.app.OpenAI.HoldEmbeddingsOf("Знак") // the copy waits
	defer release()
	a.must(http.StatusAccepted, "PUT", "/api/knowledge-bases/"+kb.Id.String()+"/embedding-model", map[string]any{"embedding_model_id": next})

	// The process died with the job: River gave it up.
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE kind = $1`, knowledge.ReindexArgs{}.Kind()); err != nil {
		t.Fatal(err)
	}
	get := func() httpapi.KnowledgeBase {
		return testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String(), nil))
	}

	enqueueJob(t, a.app, jobs.FailInterruptedWorkArgs{}, "completed")
	if r := get().Reindex; r == nil || r.Status != httpapi.ReindexStatusRunning {
		t.Errorf("a re-index whose row changed lately is left running (it may be starting), got %+v", r)
	}

	if _, err := conn.Exec(ctx, `UPDATE knowledge_bases SET updated_at = now() - interval '1 hour' WHERE id = $1`, kb.Id); err != nil {
		t.Fatal(err)
	}
	enqueueJob(t, a.app, jobs.FailInterruptedWorkArgs{}, "completed")
	got := get()
	if r := got.Reindex; r == nil || r.Status != httpapi.ReindexStatusFailed || r.Error == nil || *r.Error != knowledge.InterruptedReindexReason || got.EmbeddingModelId != old {
		t.Errorf("an interrupted re-index is failed and the old Model kept, got %+v %+v", got, r)
	}
	if target := a.aliasTarget(kb.Id); target != "kb_"+kb.Id.String()+"_v1" {
		t.Errorf("the alias stays on the old collection, got %q", target)
	}
}
