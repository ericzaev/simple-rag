package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/vector"
)

// Field is one Metadata Field of a Knowledge Base's schema.
type Field struct {
	KnowledgeBaseID  uuid.UUID
	Key, Label, Type string
	Required         bool
	Options          []Option // select and multi_select only
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Option is a select option: an immutable key and a label that can change.
type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// FieldInput is what an Admin sends to add or change a Metadata Field. Key is ignored on change.
type FieldInput struct {
	Key, Label, Type string
	Required         bool
	Options          []Option
}

// MetadataValue is one of a retrieved Chunk's Document's values, ready to show: select and
// multi_select values are their options' labels. The json names are how chat stores it.
type MetadataValue struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

const (
	maxKeyLength = 64
	maxTextValue = 1000
	optionsField = "options"
	// PayloadQueue runs payload syncs one at a time, so two syncs of a Document never interleave
	// and the last one to run, which read the latest Metadata, wins.
	PayloadQueue = "payload"
)

var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// systemFields are the read-only fields every Document has, by key, with the type a filter
// treats them as. No Metadata Field may take these keys.
var systemFields = map[string]string{"title": "text", "filename": "text", "external_id": "text", "created_at": "date", "updated_at": "date"}

var fieldTypes = []string{"text", "number", "date", "select", "multi_select", "boolean"}

func isSelect(typ string) bool { return typ == "select" || typ == "multi_select" }

// SyncPayloadArgs copies a Document's Metadata into its vectors' payload, without
// re-embedding. It reads the Metadata when it runs, so re-running it is safe.
type SyncPayloadArgs struct {
	DocumentID uuid.UUID `json:"document_id"`
}

func (SyncPayloadArgs) Kind() string { return "sync_document_payload" }

func (SyncPayloadArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: PayloadQueue} }

// Fields returns the Knowledge Base's Metadata Fields in the order they were added.
func (s *Service) Fields(ctx context.Context, kbID uuid.UUID) ([]Field, error) {
	if _, err := s.Get(ctx, kbID); err != nil {
		return nil, err
	}
	return fieldsOf(ctx, s.q, kbID)
}

func fieldsOf(ctx context.Context, q *db.Queries, kbIDs ...uuid.UUID) ([]Field, error) {
	rows, err := q.ListMetadataFields(ctx, kbIDs)
	if err != nil {
		return nil, fmt.Errorf("loading metadata fields: %w", err)
	}
	out := make([]Field, len(rows))
	for i, r := range rows {
		if out[i], err = toField(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CreateField adds a Metadata Field and, in a job, its payload index. A required one holds back
// every ready Document, since none has a value yet; Documents being indexed are held back when
// their indexing finishes.
func (s *Service) CreateField(ctx context.Context, kbID uuid.UUID, in FieldInput) (Field, error) {
	errs := checkField(&in, nil)
	if len(errs) > 0 {
		return Field{}, ValidationError{errs}
	}
	opts, err := json.Marshal(in.Options)
	if err != nil {
		return Field{}, err
	}
	var out Field
	err = s.changeSchema(ctx, kbID, func(tx pgx.Tx, _ []Field) error {
		q := s.q.WithTx(tx)
		r, err := q.CreateMetadataField(ctx, db.CreateMetadataFieldParams{KbID: kbID, Key: in.Key, Label: in.Label, Type: in.Type, Required: in.Required, Options: opts})
		if errors.Is(err, pgx.ErrNoRows) {
			return ValidationError{[]FieldError{{"key", "taken", "the Knowledge Base already has a field with this key"}}}
		}
		if err != nil {
			return fmt.Errorf("creating metadata field: %w", err)
		}
		if out, err = toField(r); err != nil {
			return err
		}
		if _, err := s.queue.InsertTx(ctx, tx, CreatePayloadIndexArgs{kbID, in.Key, in.Type}, nil); err != nil {
			return fmt.Errorf("enqueueing the payload index: %w", err)
		}
		if in.Required {
			return s.hold(ctx, tx, kbID, in.Key)
		}
		return nil
	})
	return out, err
}

// UpdateField replaces a field's label, required flag and options. The type cannot change,
// and an option that a Document uses cannot be removed.
func (s *Service) UpdateField(ctx context.Context, kbID uuid.UUID, key string, in FieldInput) (Field, error) {
	in.Key = key
	var out Field
	err := s.changeSchema(ctx, kbID, func(tx pgx.Tx, fields []Field) error {
		q := s.q.WithTx(tx)
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == key })
		if i < 0 {
			return ErrNotFound
		}
		old := fields[i]
		errs := checkField(&in, &old)
		if len(errs) == 0 {
			var err error
			if errs, err = optionsInUse(ctx, q, kbID, old, in.Options); err != nil {
				return err
			}
		}
		if len(errs) > 0 {
			return ValidationError{errs}
		}
		for _, o := range old.Options {
			if slices.ContainsFunc(in.Options, func(n Option) bool { return n.Key == o.Key }) {
				continue
			}
			msg := fmt.Sprintf("Category filters use the option %q; change them first", o.Label)
			if err := usedByCategories(ctx, q, kbID, map[string]any{"field": key, "value": o.Key}, msg); err != nil {
				return err
			}
		}
		opts, err := json.Marshal(in.Options)
		if err != nil {
			return err
		}
		r, err := q.UpdateMetadataField(ctx, db.UpdateMetadataFieldParams{KbID: kbID, Key: key, Label: in.Label, Required: in.Required, Options: opts})
		if err != nil {
			return fmt.Errorf("updating metadata field: %w", err)
		}
		if out, err = toField(r); err != nil {
			return err
		}
		switch {
		case in.Required && !old.Required:
			return s.hold(ctx, tx, kbID, key)
		case !in.Required && old.Required:
			return s.releaseKnowledgeBase(ctx, tx, kbID)
		}
		return nil
	})
	return out, err
}

// DeleteField deletes a field and every Document's value for it; their payloads follow in jobs.
func (s *Service) DeleteField(ctx context.Context, kbID uuid.UUID, key string) error {
	return s.changeSchema(ctx, kbID, func(tx pgx.Tx, fields []Field) error {
		q := s.q.WithTx(tx)
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == key })
		if i < 0 {
			return ErrNotFound
		}
		if err := usedByCategories(ctx, q, kbID, map[string]any{"field": key}, "Category filters use this field; remove it from them first"); err != nil {
			return err
		}
		if _, err := q.DeleteMetadataField(ctx, db.DeleteMetadataFieldParams{KbID: kbID, Key: key}); err != nil {
			return fmt.Errorf("deleting metadata field: %w", err)
		}
		ids, err := q.RemoveMetadataValue(ctx, db.RemoveMetadataValueParams{KbID: kbID, Key: key})
		if err != nil {
			return fmt.Errorf("removing the field's values: %w", err)
		}
		if err := s.enqueue(ctx, tx, ids, nil); err != nil {
			return err
		}
		if fields[i].Required {
			return s.releaseKnowledgeBase(ctx, tx, kbID)
		}
		return nil
	})
}

// changeSchema runs change in a transaction that holds the Knowledge Base against Metadata
// writes, with its current fields.
func (s *Service) changeSchema(ctx context.Context, kbID uuid.UUID, change func(pgx.Tx, []Field) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.LockKnowledgeBaseForSchemaChange(ctx, kbID); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return fmt.Errorf("locking knowledge base: %w", err)
		}
		fields, err := fieldsOf(ctx, q, kbID)
		if err != nil {
			return err
		}
		return change(tx, fields)
	})
}

// lockedFields returns the Knowledge Base's fields and keeps the schema from changing until
// the transaction of q ends.
func lockedFields(ctx context.Context, q *db.Queries, kbID uuid.UUID) ([]Field, error) {
	if _, err := q.LockKnowledgeBaseForMetadata(ctx, kbID); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("locking knowledge base: %w", err)
	}
	return fieldsOf(ctx, q, kbID)
}

// ErrNotInKnowledgeBase lists, by their index in the request, the Document ids that are not
// Documents of the Knowledge Base.
type ErrNotInKnowledgeBase struct{ Indexes []int }

func (e ErrNotInKnowledgeBase) Error() string {
	return fmt.Sprintf("%d of the ids are not Documents of this Knowledge Base", len(e.Indexes))
}

// UpdateMetadata merge-patches the Metadata of the Knowledge Base's Documents ids (null removes
// a value) and returns them in the order of ids. It is all or nothing: an invalid patch, or an id
// that is not one of the Knowledge Base's Documents (ErrNotInKnowledgeBase), changes nothing.
// A ready Document left without a required value is held back as needs_metadata; one that now
// has them all is released. Every one's payload is synced in a job.
func (s *Service) UpdateMetadata(ctx context.Context, kbID uuid.UUID, ids []uuid.UUID, patch map[string]any) ([]Document, error) {
	byID := map[uuid.UUID]Document{}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.patchMetadata(ctx, tx, kbID, ids, patch); err != nil {
			return err
		}
		rows, err := s.q.WithTx(tx).ListDocumentsByID(ctx, db.ListDocumentsByIDParams{KbID: kbID, Ids: ids})
		if err != nil {
			return fmt.Errorf("loading documents: %w", err)
		}
		for _, r := range rows {
			d, err := toDocument(db.GetDocumentRow(r))
			if err != nil {
				return err
			}
			byID[d.ID] = d
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Document, len(ids))
	for i, id := range ids {
		out[i] = byID[id]
	}
	return out, nil
}

// patchMetadata is the work of UpdateMetadata in tx.
func (s *Service) patchMetadata(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, ids []uuid.UUID, patch map[string]any) error {
	unique := slices.Compact(slices.SortedFunc(slices.Values(ids), func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) }))
	q := s.q.WithTx(tx)
	fields, err := lockedFields(ctx, q, kbID)
	if err != nil {
		return err
	}
	clean, errs := checkMetadata(fields, patch)
	if len(errs) > 0 {
		return ValidationError{errs}
	}
	b, err := json.Marshal(clean) // a removed value is null, which the query strips
	if err != nil {
		return err
	}
	got, err := q.PatchMetadata(ctx, db.PatchMetadataParams{KbID: kbID, Patch: b, Ids: unique})
	if err != nil {
		return fmt.Errorf("patching metadata: %w", err)
	}
	if len(got) < len(unique) {
		var missing ErrNotInKnowledgeBase
		for i, id := range ids {
			if !slices.Contains(got, id) {
				missing.Indexes = append(missing.Indexes, i)
			}
		}
		return missing
	}
	if err := q.HoldIncompleteDocuments(ctx, db.HoldIncompleteDocumentsParams{KbID: kbID, Ids: got}); err != nil {
		return fmt.Errorf("holding back documents: %w", err)
	}
	released, err := q.ReleaseCompleteDocuments(ctx, db.ReleaseCompleteDocumentsParams{KbID: kbID, Ids: got})
	if err != nil {
		return fmt.Errorf("releasing documents: %w", err)
	}
	return s.enqueue(ctx, tx, got, queuedOf(released))
}

// releaseKnowledgeBase makes every needs_metadata Document of the Knowledge Base that now has
// every required value searchable again, or queues its indexing.
// Those ready again get a payload sync, which marks their vectors searchable.
func (s *Service) releaseKnowledgeBase(ctx context.Context, tx pgx.Tx, kbID uuid.UUID) error {
	rows, err := s.q.WithTx(tx).ReleaseCompleteKnowledgeBase(ctx, kbID)
	if err != nil {
		return fmt.Errorf("releasing documents: %w", err)
	}
	var ready, queued []uuid.UUID
	for _, r := range rows {
		if r.Status == "queued" {
			queued = append(queued, r.ID)
		} else {
			ready = append(ready, r.ID)
		}
	}
	return s.enqueue(ctx, tx, ready, queued)
}

// hold moves the ready Documents of the Knowledge Base without a value for the now required key
// to needs_metadata, and syncs their payload, which takes their vectors out of search.
func (s *Service) hold(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, key string) error {
	ids, err := s.q.WithTx(tx).RequireMetadataValue(ctx, db.RequireMetadataValueParams{KbID: kbID, Key: key})
	if err != nil {
		return fmt.Errorf("holding back documents: %w", err)
	}
	return s.enqueue(ctx, tx, ids, nil)
}

// queuedOf are the released Documents that wait for indexing.
func queuedOf(rows []db.ReleaseCompleteDocumentsRow) []uuid.UUID {
	var out []uuid.UUID
	for _, r := range rows {
		if r.Status == "queued" {
			out = append(out, r.ID)
		}
	}
	return out
}

// enqueue inserts, in tx, a payload sync for each of sync and indexing for each of index.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, sync, index []uuid.UUID) error {
	var jobs []river.InsertManyParams
	for _, id := range sync {
		jobs = append(jobs, river.InsertManyParams{Args: SyncPayloadArgs{id}})
	}
	for _, id := range index {
		jobs = append(jobs, river.InsertManyParams{Args: IndexDocumentArgs{id}})
	}
	if len(jobs) == 0 {
		return nil
	}
	if _, err := s.queue.InsertManyTx(ctx, tx, jobs); err != nil {
		return fmt.Errorf("enqueueing jobs: %w", err)
	}
	return nil
}

// SyncPayload is the work of a SyncPayloadArgs job: it copies the Document's Metadata, whether
// it is held back for Metadata (needs_metadata), and whether it and each Chunk are enabled into
// its vectors' payload. One that runs while the Document is indexed may be overwritten by the
// index job's vectors, which then enqueues another.
func (s *Service) SyncPayload(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	d, err := s.q.GetDocumentPayload(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted
	}
	if err != nil {
		return fmt.Errorf("loading the document's metadata: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(d.Metadata, &m); err != nil {
		return fmt.Errorf("decoding metadata: %w", err)
	}
	disabled, err := s.q.ListDisabledChunkIDs(ctx, id)
	if err != nil {
		return fmt.Errorf("loading disabled chunks: %w", err)
	}
	return s.eachCollection(ctx, d.KbID, lastAttempt, func(col vector.Collection, _ uuid.UUID) error {
		return s.vectors.SetPayload(ctx, col, id, m, d.Status == "needs_metadata", d.Enabled, disabled)
	})
}

// checkMetadata checks the values in, a merge patch where nil removes a value, against fields.
// It returns them cleaned up (text trimmed, a blank text or empty multi_select as nil, repeated
// options once) and every error at once.
func checkMetadata(fields []Field, in map[string]any) (map[string]any, []FieldError) {
	byKey := map[string]Field{}
	for _, f := range fields {
		byKey[f.Key] = f
	}
	out := make(map[string]any, len(in))
	var errs []FieldError
	for _, k := range slices.Sorted(maps.Keys(in)) {
		path := "metadata." + k
		f, ok := byKey[k]
		if !ok {
			msg := "the Knowledge Base has no Metadata Field with this key"
			if _, sys := systemFields[k]; sys {
				msg = k + " is a System Field, which cannot be set"
			}
			errs = append(errs, FieldError{path, "unknown_field", msg})
			continue
		}
		v, code, msg := checkValue(f, in[k])
		if code != "" {
			errs = append(errs, FieldError{path, code, msg})
			continue
		}
		out[k] = v
	}
	return out, errs
}

// checkDocumentMetadata checks a Document's whole Metadata, as checkMetadata does, and returns
// it without the removed values; with complete, a required field without a value is an error too.
func checkDocumentMetadata(fields []Field, in map[string]any, complete bool) (map[string]any, []FieldError) {
	clean, errs := checkMetadata(fields, in)
	maps.DeleteFunc(clean, func(_ string, v any) bool { return v == nil })
	if complete {
		errs = append(errs, missingRequired(fields, clean, errs)...)
	}
	return clean, errs
}

// missingRequired lists the required fields without a value in metadata, skipping those errs
// already name.
func missingRequired(fields []Field, metadata map[string]any, errs []FieldError) []FieldError {
	var out []FieldError
	for _, f := range fields {
		path := "metadata." + f.Key
		if f.Required && metadata[f.Key] == nil && !slices.ContainsFunc(errs, func(e FieldError) bool { return e.Field == path }) {
			out = append(out, FieldError{path, "required", f.Label + " is required"})
		}
	}
	return out
}

// checkValue returns v as stored, or nil for no value; or an error code and message.
func checkValue(f Field, v any) (_ any, code, msg string) {
	if v == nil {
		return nil, "", ""
	}
	switch f.Type {
	case "text":
		s, ok := v.(string)
		if !ok {
			return nil, "invalid_type", "must be a string"
		}
		s = strings.TrimSpace(s)
		if utf8.RuneCountInString(s) > maxTextValue {
			return nil, "too_long", fmt.Sprintf("must be at most %d characters", maxTextValue)
		}
		if s == "" {
			return nil, "", ""
		}
		return s, "", ""
	case "number":
		n, ok := v.(float64)
		if !ok {
			return nil, "invalid_type", "must be a number"
		}
		return n, "", ""
	case "date":
		s, ok := v.(string)
		if !ok {
			return nil, "invalid_type", "must be a date as a YYYY-MM-DD string"
		}
		if !isDate(s) {
			return nil, "invalid_date", "must be a real date as YYYY-MM-DD"
		}
		return s, "", ""
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, "invalid_type", "must be true or false"
		}
		return b, "", ""
	case "select":
		s, ok := v.(string)
		if !ok {
			return nil, "invalid_type", "must be an option key"
		}
		if !f.hasOption(s) {
			return nil, "invalid_option", fmt.Sprintf("%q is not an option of %s", s, f.Label)
		}
		return s, "", ""
	case "multi_select":
		arr, ok := v.([]any)
		if !ok {
			return nil, "invalid_type", "must be an array of option keys"
		}
		out := []string{}
		for _, x := range arr {
			s, ok := x.(string)
			if !ok {
				return nil, "invalid_type", "must be an array of option keys"
			}
			if !f.hasOption(s) {
				return nil, "invalid_option", fmt.Sprintf("%q is not an option of %s", s, f.Label)
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil, "", ""
		}
		return out, "", ""
	}
	return nil, "invalid", "the field has an unknown type"
}

// isDate reports whether s is a YYYY-MM-DD date Postgres can store: it has no year 0.
func isDate(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() >= 1
}

// complete reports whether metadata has a value for every required field.
func complete(fields []Field, metadata map[string]any) bool {
	for _, f := range fields {
		if f.Required && metadata[f.Key] == nil {
			return false
		}
	}
	return true
}

func (f Field) hasOption(key string) bool {
	return slices.ContainsFunc(f.Options, func(o Option) bool { return o.Key == key })
}

func (f Field) optionLabel(key string) string {
	if i := slices.IndexFunc(f.Options, func(o Option) bool { return o.Key == key }); i >= 0 {
		return f.Options[i].Label
	}
	return key
}

// checkField trims in and checks it, as a new field when old is nil or as a change of old.
func checkField(in *FieldInput, old *Field) []FieldError {
	var errs []FieldError
	in.Label = strings.TrimSpace(in.Label)
	if old == nil {
		_, sys := systemFields[in.Key]
		switch {
		case !keyPattern.MatchString(in.Key) || len(in.Key) > maxKeyLength:
			errs = append(errs, FieldError{"key", "invalid_format", "must be lowercase latin letters, digits and _, starting with a letter"})
		case sys:
			errs = append(errs, FieldError{"key", "reserved", in.Key + " is a System Field key"})
		}
	}
	if in.Label == "" {
		errs = append(errs, FieldError{"label", "required", "label must not be blank"})
	}
	switch {
	case !slices.Contains(fieldTypes, in.Type):
		errs = append(errs, FieldError{"type", "invalid_option", "type must be one of " + strings.Join(fieldTypes, ", ")})
	case old != nil && in.Type != old.Type:
		errs = append(errs, FieldError{"type", "immutable", "the type of a field cannot change; delete it and add a new one"})
	case isSelect(in.Type) && len(in.Options) == 0:
		errs = append(errs, FieldError{optionsField, "required", "a select field needs at least one option"})
	case !isSelect(in.Type) && len(in.Options) > 0:
		errs = append(errs, FieldError{optionsField, "not_applicable", "only select and multi_select fields have options"})
	}
	seen := map[string]bool{}
	for i := range in.Options {
		o := &in.Options[i]
		o.Label = strings.TrimSpace(o.Label)
		path := fmt.Sprintf("%s.%d.", optionsField, i) // as the OpenAPI validator names them
		switch {
		case !keyPattern.MatchString(o.Key) || len(o.Key) > maxKeyLength:
			errs = append(errs, FieldError{path + "key", "invalid_format", "an option key must be lowercase latin letters, digits and _, starting with a letter"})
		case seen[o.Key]:
			errs = append(errs, FieldError{path + "key", "taken", "option keys must be unique"})
		}
		if o.Label == "" {
			errs = append(errs, FieldError{path + "label", "required", "an option's label must not be blank"})
		}
		seen[o.Key] = true
	}
	if in.Options == nil {
		in.Options = []Option{}
	}
	return errs
}

// optionsInUse lists the options of old missing from opts that a Document still uses.
func optionsInUse(ctx context.Context, q *db.Queries, kbID uuid.UUID, old Field, opts []Option) ([]FieldError, error) {
	var errs []FieldError
	for _, o := range old.Options {
		if slices.ContainsFunc(opts, func(n Option) bool { return n.Key == o.Key }) {
			continue
		}
		var value any = o.Key
		if old.Type == "multi_select" {
			value = []string{o.Key}
		}
		b, err := json.Marshal(map[string]any{old.Key: value})
		if err != nil {
			return nil, err
		}
		n, err := q.CountDocumentsWithMetadata(ctx, db.CountDocumentsWithMetadataParams{KbID: kbID, Value: b})
		if err != nil {
			return nil, fmt.Errorf("counting the option's uses: %w", err)
		}
		if n > 0 {
			errs = append(errs, FieldError{optionsField + "." + o.Key, "in_use", fmt.Sprintf("%d Documents use %q; move them to another option first, or relabel it", n, o.Label)})
		}
	}
	return errs, nil
}

func toField(r db.MetadataField) (Field, error) {
	f := Field{KnowledgeBaseID: r.KbID, Key: r.Key, Label: r.Label, Type: r.Type, Required: r.Required, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if err := json.Unmarshal(r.Options, &f.Options); err != nil {
		return Field{}, fmt.Errorf("decoding options of %s: %w", r.Key, err)
	}
	return f, nil
}

// display renders a Document's stored Metadata for people, in field order.
func display(fields []Field, raw []byte) ([]MetadataValue, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decoding metadata: %w", err)
	}
	var out []MetadataValue
	for _, f := range fields {
		v, ok := m[f.Key]
		if !ok {
			continue
		}
		switch f.Type {
		case "select":
			s, _ := v.(string)
			v = f.optionLabel(s)
		case "multi_select":
			arr, _ := v.([]any)
			labels := make([]string, len(arr))
			for i, x := range arr {
				s, _ := x.(string)
				labels[i] = f.optionLabel(s)
			}
			v = labels
		}
		out = append(out, MetadataValue{f.Key, f.Label, f.Type, v})
	}
	return out, nil
}

// FormatValue writes a displayed Metadata value as plain text, as the chat Model reads it.
func FormatValue(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "yes"
		}
		return "no"
	case string:
		return strings.Join(strings.Fields(x), " ") // one line: a value cannot fake a context entry
	case []string:
		parts := make([]string, len(x))
		for i, p := range x {
			parts[i] = FormatValue(p)
		}
		return strings.Join(parts, ", ")
	case []any:
		parts := make([]string, len(x))
		for i, p := range x {
			parts[i] = FormatValue(p)
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprint(v)
}

// documentFilter turns one list filter, `key:op:value`, into a condition on documents d with
// its arguments bound through arg. Keys are checked against the schema and bound as parameters
// (ADR 0005).
// System date fields compare by their day in the IANA time zone tz.
func documentFilter(fields []Field, filter, tz string, arg func(any) string) (string, *FieldError) {
	bad := func(code, msg string) (string, *FieldError) {
		return "", &FieldError{"filter", code, fmt.Sprintf("%s: %s", filter, msg)}
	}
	parts := strings.SplitN(filter, ":", 3)
	if len(parts) != 3 {
		return bad("invalid_format", "a filter is key:op:value")
	}
	key, op, value := parts[0], parts[1], strings.TrimSpace(parts[2]) // as stored values are
	cmp := map[string]string{"eq": "=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

	if typ, ok := systemFields[key]; ok {
		column := map[string]string{"title": "d.title", "filename": "d.file_name", "external_id": "d.external_id", "created_at": "d.created_at", "updated_at": "d.updated_at"}[key]
		if typ == "date" {
			column = "(" + column + " AT TIME ZONE " + arg(tz) + ")::date"
		}
		switch {
		case typ == "text" && op == "eq":
			return column + " = " + arg(value), nil
		case typ == "text" && op == "contains":
			return column + " ILIKE " + arg("%"+escapeLike(value)+"%"), nil
		case typ == "date" && cmp[op] != "":
			if !isDate(value) {
				return bad("invalid_date", "the value must be a date as YYYY-MM-DD")
			}
			return column + " " + cmp[op] + " " + arg(value) + "::date", nil
		}
		return bad("invalid_option", "this operator does not apply to "+key)
	}

	i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == key })
	if i < 0 {
		return bad("unknown_field", "no Metadata Field or System Field has this key")
	}
	f := fields[i]
	has := func(v any) (string, *FieldError) { // jsonb containment, which the GIN index serves
		b, _ := json.Marshal(map[string]any{key: v})
		return "d.metadata @> " + arg(string(b)) + "::jsonb", nil
	}
	switch {
	case f.Type == "text" && op == "eq":
		return has(value)
	case f.Type == "text" && op == "contains":
		return "d.metadata->>" + arg(key) + " ILIKE " + arg("%"+escapeLike(value)+"%"), nil
	case f.Type == "number" && cmp[op] != "":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return bad("invalid_type", "the value must be a number")
		}
		if op == "eq" {
			return has(n)
		}
		return "(d.metadata->>" + arg(key) + ")::numeric " + cmp[op] + " " + arg(strconv.FormatFloat(n, 'f', -1, 64)) + "::numeric", nil
	case f.Type == "date" && cmp[op] != "":
		if !isDate(value) {
			return bad("invalid_date", "the value must be a date as YYYY-MM-DD")
		}
		if op == "eq" {
			return has(value)
		}
		return "(d.metadata->>" + arg(key) + ")::date " + cmp[op] + " " + arg(value) + "::date", nil
	case isSelect(f.Type) && op == "eq":
		if !f.hasOption(value) {
			return bad("invalid_option", "not an option of "+f.Label)
		}
		if f.Type == "multi_select" {
			return has([]string{value})
		}
		return has(value)
	case f.Type == "boolean" && op == "eq":
		b, err := strconv.ParseBool(value)
		if err != nil || value != "true" && value != "false" {
			return bad("invalid_type", "the value must be true or false")
		}
		return has(b)
	}
	return bad("invalid_option", fmt.Sprintf("the operator %q does not apply to a %s field", op, f.Type))
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
