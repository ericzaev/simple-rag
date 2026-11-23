package vector

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

// Qdrant may close a keep-alive connection just as the client reuses it. A POST sent on it
// must be replayed on a new connection, not fail with EOF.
func TestDo_AConnectionTheServerClosedIsRetriedForAPost(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if n.Add(1) == 2 { // the second request arrives on the reused connection: drop it unanswered
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_, _ = io.WriteString(w, `{"result":[]}`)
	}))
	defer srv.Close()

	c := New(srv.URL)
	for i := range 2 {
		if _, err := c.Search(t.Context(), uuid.New(), []float32{1}, 1, 0, nil); err != nil {
			t.Fatalf("search %d: %v", i+1, err)
		}
	}
	if got := n.Load(); got != 3 {
		t.Errorf("want the dropped request sent again, got %d requests", got)
	}
}

// A replayed create finds the collection made by the first try: that is success, not a failure.
func TestCreateCollection_AlreadyExistingFromAReplayIsSuccess(t *testing.T) {
	var aliased atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"status":{"error":"Wrong input: Collection already exists!"}}`)
			return
		}
		aliased.Store(r.URL.Path == "/collections/aliases")
		_, _ = io.WriteString(w, `{"result":true}`)
	}))
	defer srv.Close()

	if err := New(srv.URL).CreateCollection(t.Context(), uuid.New(), 4); err != nil || !aliased.Load() {
		t.Errorf("want the alias created and no error, got %v (alias %v)", err, aliased.Load())
	}
}
