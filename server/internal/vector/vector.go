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
	Enabled    bool           // the Chunk and its Document are both enabled
	Held       bool           // the Document waits for required Metadata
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
			"kb_id": kbID, "document_id": p.DocumentID, "chunk_id": p.ChunkID, "metadata": orEmpty(p.Metadata), "held": p.Held, "enabled": p.Enabled,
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
// and sets held and enabled: a held Document (waiting for required Metadata) is left out of
// Search, and so is a point not enabled, the Admin's switch. The points of disabledChunks are
// set not enabled whatever enabled is.
// Both go by filter, so a point that was never written, or was reconciled away, is no error.
func (c *Client) SetPayload(ctx context.Context, kbID, documentID uuid.UUID, metadata map[string]any, held, enabled bool, disabledChunks []uuid.UUID) error {
	set := func(enabled bool, filter map[string]any) error {
		return c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/payload?wait=true", map[string]any{
			"payload": map[string]any{"metadata": orEmpty(metadata), "held": held, "enabled": enabled}, "filter": filter,
		}, nil)
	}
	doc := map[string]any{"key": "document_id", "match": map[string]any{"value": documentID}}
	var err error
	if !enabled || len(disabledChunks) == 0 {
		err = set(enabled, map[string]any{"must": []any{doc}})
	} else {
		disabled := map[string]any{"has_id": disabledChunks}
		err = set(true, map[string]any{"must": []any{doc}, "must_not": []any{disabled}})
		if err == nil {
			err = set(false, map[string]any{"must": []any{doc, disabled}})
		}
	}
	if err != nil {
		return fmt.Errorf("setting payload: %w", err)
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

// Condition is one Metadata filter condition on the payload, already checked against the field.
type Condition struct {
	Key, Type, Op string // Op: contains (text), eq, gt, gte, lt, lte
	Value         any
}

// payloadCondition is c in Qdrant's filter language: text is a full-text match, number and date
// a range (eq is gte and lte), the rest an exact match (one element of a multi_select's array).
func payloadCondition(c Condition) map[string]any {
	key := "metadata." + c.Key
	switch c.Type {
	case "text":
		return map[string]any{"key": key, "match": map[string]any{"text": c.Value}}
	case "number", "date": // a date is a YYYY-MM-DD string, which Qdrant's datetime range takes
		r := map[string]any{c.Op: c.Value}
		if c.Op == "eq" {
			r = map[string]any{"gte": c.Value, "lte": c.Value}
		}
		return map[string]any{"key": key, "range": r}
	}
	return map[string]any{"key": key, "match": map[string]any{"value": c.Value}}
}

// CreatePayloadIndex indexes a Metadata Field of the Knowledge Base by its type. Text gets a
// full-text index: words, lower-cased, with Russian endings stemmed, so "Ромашкой" finds
// "ООО «Ромашка»". Creating an index that exists is a no-op in Qdrant.
// ponytail: the stemmer is Russian only; make it a Knowledge Base setting if other languages need it.
func (c *Client) CreatePayloadIndex(ctx context.Context, kbID uuid.UUID, key, typ string) error {
	var schema any = map[string]string{"number": "float", "date": "datetime", "select": "keyword", "multi_select": "keyword", "boolean": "bool"}[typ]
	if typ == "text" {
		schema = map[string]any{"type": "text", "tokenizer": "word", "lowercase": true, "stemmer": map[string]string{"type": "snowball", "language": "russian"}}
	}
	err := c.do(ctx, http.MethodPut, "/collections/"+alias(kbID)+"/index?wait=true", map[string]any{"field_name": "metadata." + key, "field_schema": schema}, nil)
	if err != nil {
		return fmt.Errorf("creating payload index for %s: %w", key, err)
	}
	return nil
}

// Search returns up to limit enabled points, not held, matching every condition and scoring at
// least threshold, best first.
func (c *Client) Search(ctx context.Context, kbID uuid.UUID, vec []float32, limit int, threshold float32, conds []Condition) ([]Hit, error) {
	var out struct {
		Result []struct {
			ID    uuid.UUID `json:"id"`
			Score float32   `json:"score"`
		} `json:"result"`
	}
	must := []any{map[string]any{"key": "enabled", "match": map[string]any{"value": true}}}
	for _, cd := range conds {
		must = append(must, payloadCondition(cd))
	}
	err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/search", map[string]any{
		"vector": vec, "limit": limit, "score_threshold": threshold,
		"filter": map[string]any{
			"must":     must,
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
// re-index no longer produces. An empty keep deletes all of them. With the Knowledge Base's
// collection gone there is nothing to delete, which succeeds.
func (c *Client) DeleteDocumentExcept(ctx context.Context, kbID, documentID uuid.UUID, keep []uuid.UUID) error {
	filter := map[string]any{"must": []any{map[string]any{"key": "document_id", "match": map[string]any{"value": documentID}}}}
	if len(keep) > 0 {
		filter["must_not"] = []any{map[string]any{"has_id": keep}}
	}
	return c.delete(ctx, kbID, map[string]any{"filter": filter})
}

// Delete deletes the points by Chunk id. With the Knowledge Base's collection gone there is
// nothing to delete, which succeeds.
func (c *Client) Delete(ctx context.Context, kbID uuid.UUID, chunkIDs []uuid.UUID) error {
	return c.delete(ctx, kbID, map[string]any{"points": chunkIDs})
}

// delete deletes the points that body selects; a missing collection has none.
func (c *Client) delete(ctx context.Context, kbID uuid.UUID, body map[string]any) error {
	err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/delete?wait=true", body, nil)
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("deleting points: %w", err)
	}
	return nil
}

// IDs returns up to limit point ids of the Knowledge Base after the offset page cursor (nil
// starts at the first), in id order, and the cursor of the next page (nil after the last).
// With the collection gone there are none.
func (c *Client) IDs(ctx context.Context, kbID uuid.UUID, offset *uuid.UUID, limit int) ([]uuid.UUID, *uuid.UUID, error) {
	var out struct {
		Result struct {
			Points []struct {
				ID uuid.UUID `json:"id"`
			} `json:"points"`
			NextPageOffset *uuid.UUID `json:"next_page_offset"`
		} `json:"result"`
	}
	body := map[string]any{"limit": limit, "with_payload": false, "with_vector": false}
	if offset != nil {
		body["offset"] = offset
	}
	err := c.do(ctx, http.MethodPost, "/collections/"+alias(kbID)+"/points/scroll", body, &out)
	if isStatus(err, http.StatusNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("listing points: %w", err)
	}
	ids := make([]uuid.UUID, len(out.Result.Points))
	for i, p := range out.Result.Points {
		ids[i] = p.ID
	}
	return ids, out.Result.NextPageOffset, nil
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
