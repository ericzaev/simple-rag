// Package vector is the Qdrant access over its REST API. Each Knowledge Base has its own
// collection, kb_<id>_v<n>, and everything but creating and dropping it goes through the
// alias kb_<id> (ADR 0004), so a re-index can build v<n+1> and switch the alias.
package vector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Point is one Chunk's vector. Its id is the Chunk id.
type Point struct {
	ChunkID    uuid.UUID
	DocumentID uuid.UUID
	Vector     []float32
	Metadata   map[string]any // the Document's, by field key; nil is none
}

type Client struct {
	base string
	http *http.Client
}

func New(baseURL string) *Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	// Qdrant (actix-web) drops keep-alive connections idle for 5s; letting ours go first keeps
	// the pool from handing out one it is closing.
	t.IdleConnTimeout = 3 * time.Second
	return &Client{base: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: time.Minute, Transport: t}}
}

func alias(kbID uuid.UUID) string { return "kb_" + kbID.String() }

// CreateCollection creates a new Knowledge Base's first collection and its alias. Both may
// run twice (see do): a 409 for the collection means a replay created it already, and
// creating an existing alias for the same collection is a 200 in Qdrant.
func (c *Client) CreateCollection(ctx context.Context, kbID uuid.UUID, size int) error {
	name := alias(kbID) + "_v1"
	err := c.do(ctx, http.MethodPut, "/collections/"+name, map[string]any{
		"vectors": map[string]any{"size": size, "distance": "Cosine"},
	}, nil)
	if err != nil && !isStatus(err, http.StatusConflict) { // the name is this new Knowledge Base's own
		return fmt.Errorf("creating collection %s: %w", name, err)
	}
	err = c.do(ctx, http.MethodPost, "/collections/aliases", map[string]any{
		"actions": []any{map[string]any{"create_alias": map[string]string{"collection_name": name, "alias_name": alias(kbID)}}},
	}, nil)
	if err != nil {
		return fmt.Errorf("creating alias %s: %w", alias(kbID), err)
	}
	return nil
}

// Upsert writes the points, overwriting any with the same Chunk id.
func (c *Client) Upsert(ctx context.Context, kbID uuid.UUID, points []Point) error {
	type point struct {
		ID      uuid.UUID      `json:"id"`
		Vector  []float32      `json:"vector"`
		Payload map[string]any `json:"payload"`
	}
	ps := make([]point, len(points))
	for i, p := range points {
		ps[i] = point{p.ChunkID, p.Vector, map[string]any{
			"kb_id": kbID, "document_id": p.DocumentID, "chunk_id": p.ChunkID, "metadata": orEmpty(p.Metadata), "held": false,
			"enabled": true, // ponytail: Chunks and Documents can't be disabled yet (ticket 16)
		}}
	}
	for batch := range slices.Chunk(ps, 256) { // keeps each request a few MB even for large vectors
		if err := c.do(ctx, http.MethodPut, "/collections/"+alias(kbID)+"/points?wait=true", map[string]any{"points": batch}, nil); err != nil {
			return fmt.Errorf("upserting %d points: %w", len(batch), err)
		}
	}
	return nil
}

// SetPayload replaces the metadata payload of every point of the Document, keeping the vectors,
// and sets held: a held Document (waiting for required Metadata) is left out of Search. held is
// apart from enabled, which is the Admin's switch (ticket 16).
func (c *Client) SetPayload(ctx context.Context, kbID, documentID uuid.UUID, metadata map[string]any, held bool) error {
	err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/payload?wait=true", map[string]any{
		"payload": map[string]any{"metadata": orEmpty(metadata), "held": held},
		"filter":  map[string]any{"must": []any{map[string]any{"key": "document_id", "match": map[string]any{"value": documentID}}}},
	}, nil)
	if err != nil {
		return fmt.Errorf("setting metadata payload: %w", err)
	}
	return nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// Hit is a point a search found.
type Hit struct {
	ChunkID uuid.UUID
	Score   float32
}

// Search returns up to limit enabled points, not held, scoring at least threshold, best first.
func (c *Client) Search(ctx context.Context, kbID uuid.UUID, vec []float32, limit int, threshold float32) ([]Hit, error) {
	var out struct {
		Result []struct {
			ID    uuid.UUID `json:"id"`
			Score float32   `json:"score"`
		} `json:"result"`
	}
	err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/search", map[string]any{
		"vector": vec, "limit": limit, "score_threshold": threshold,
		"filter": map[string]any{
			"must":     []any{map[string]any{"key": "enabled", "match": map[string]any{"value": true}}},
			"must_not": []any{map[string]any{"key": "held", "match": map[string]any{"value": true}}},
		},
	}, &out)
	if err != nil {
		return nil, fmt.Errorf("searching: %w", err)
	}
	hits := make([]Hit, len(out.Result))
	for i, r := range out.Result {
		hits[i] = Hit{r.ID, r.Score}
	}
	return hits, nil
}

// DeleteDocumentExcept deletes the Document's points other than keep: the Chunks a
// re-index no longer produces. An empty keep deletes all of them.
func (c *Client) DeleteDocumentExcept(ctx context.Context, kbID, documentID uuid.UUID, keep []uuid.UUID) error {
	filter := map[string]any{"must": []any{map[string]any{"key": "document_id", "match": map[string]any{"value": documentID}}}}
	if len(keep) > 0 {
		filter["must_not"] = []any{map[string]any{"has_id": keep}}
	}
	if err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/delete?wait=true", map[string]any{"filter": filter}, nil); err != nil {
		return fmt.Errorf("deleting stale points: %w", err)
	}
	return nil
}

// DropKnowledgeBase deletes every collection of the Knowledge Base, which takes its alias
// with it. Dropping one that is already gone succeeds.
func (c *Client) DropKnowledgeBase(ctx context.Context, kbID uuid.UUID) error {
	var out struct {
		Result struct {
			Collections []struct{ Name string } `json:"collections"`
		} `json:"result"`
	}
	if err := c.do(ctx, http.MethodGet, "/collections", nil, &out); err != nil {
		return fmt.Errorf("listing collections: %w", err)
	}
	for _, col := range out.Result.Collections {
		if !strings.HasPrefix(col.Name, alias(kbID)+"_v") {
			continue
		}
		if err := c.do(ctx, http.MethodDelete, "/collections/"+col.Name, nil, nil); err != nil && !isStatus(err, http.StatusNotFound) {
			return fmt.Errorf("dropping collection %s: %w", col.Name, err)
		}
	}
	return nil
}

type statusError struct {
	status int
	msg    string
}

func (e *statusError) Error() string { return fmt.Sprintf("qdrant answered %d: %s", e.status, e.msg) }

// IsRejected reports whether Qdrant refused the request itself (a 4xx, such as a missing
// collection or a wrong vector size), which retrying won't fix.
func IsRejected(err error) bool {
	var se *statusError
	return errors.As(err, &se) && se.status/100 == 4
}

func isStatus(err error, status int) bool {
	var se *statusError
	return errors.As(err, &se) && se.status == status
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// Every call here can run twice: upserts and deletes by id and reads repeat harmlessly, and
	// CreateCollection takes a replayed create's "already exists" as done. So let net/http
	// replay a request when a reused connection turns out closed by Qdrant, which may be after
	// Qdrant ran it; by default it replays only GETs, and a POST fails with EOF. An empty key
	// is not sent.
	req.Header["Idempotency-Key"] = nil
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		var e struct {
			Status struct{ Error string } `json:"status"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Status.Error != "" {
			msg = e.Status.Error
		}
		return &statusError{res.StatusCode, msg}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}
