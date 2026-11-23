package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/vector"
)

// Condition is one condition of a Metadata filter: the Documents whose value of Field compares to
// Value by Op. A filter is a list of them, all of which must hold. The json names are how a
// Category's static filter and a Classification's extracted one are stored.
type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

// filterOps are the operators each field type takes. A text value is a full-text match.
var filterOps = func() map[string][]string {
	cmp := []string{"eq", "gt", "gte", "lt", "lte"}
	return map[string][]string{"text": {"contains"}, "number": cmp, "date": cmp, "select": {"eq"}, "multi_select": {"eq"}, "boolean": {"eq"}}
}()

// AllFilterOps are every field type's operators, each once.
var AllFilterOps = []string{"eq", "gt", "gte", "lt", "lte", "contains"}

// FilterOps describes the operators by field type, for the Classification prompt.
func FilterOps(typ string) []string { return filterOps[typ] }

// FieldsOf returns the Metadata Fields of the Knowledge Bases, each one's in the order added.
func (s *Service) FieldsOf(ctx context.Context, kbIDs []uuid.UUID) ([]Field, error) {
	return fieldsOf(ctx, s.q, kbIDs...)
}

// LockedFields returns the Metadata Fields of the Knowledge Bases and keeps their schemas from
// changing until tx ends, so what is checked against them stays valid when tx commits.
func (s *Service) LockedFields(ctx context.Context, tx pgx.Tx, kbIDs []uuid.UUID) ([]Field, error) {
	q := s.q.WithTx(tx)
	if _, err := q.LockKnowledgeBasesForMetadata(ctx, kbIDs); err != nil {
		return nil, fmt.Errorf("locking knowledge bases: %w", err)
	}
	return fieldsOf(ctx, q, kbIDs...)
}

// FieldsIn are the fields of the Knowledge Bases kbIDs among fields.
func FieldsIn(fields []Field, kbIDs []uuid.UUID) []Field {
	return slices.DeleteFunc(slices.Clone(fields), func(f Field) bool { return !slices.Contains(kbIDs, f.KnowledgeBaseID) })
}

// ErrUsedByCategories refuses a schema change that would break the static filters of the
// Categories listed in UsedBy.
type ErrUsedByCategories struct {
	UsedBy  []CategoryUsage
	Message string
}

// CategoryUsage is a Category, of the App AppID, whose static filter uses a Metadata Field.
type CategoryUsage struct {
	AppID             uuid.UUID
	AppName, Category string
}

func (e ErrUsedByCategories) Error() string { return e.Message }

// usedByCategories refuses, with ErrUsedByCategories, when a static filter of a Category searching
// the Knowledge Base holds a condition containing cond (such as {"field": key}).
func usedByCategories(ctx context.Context, q *db.Queries, kbID uuid.UUID, cond map[string]any, msg string) error {
	b, err := json.Marshal([]any{cond})
	if err != nil {
		return fmt.Errorf("encoding the condition: %w", err)
	}
	rows, err := q.ListCategoryFilterUsages(ctx, db.ListCategoryFilterUsagesParams{Condition: b, KbID: kbID})
	if err != nil {
		return fmt.Errorf("listing category filters: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	e := ErrUsedByCategories{Message: msg}
	for _, r := range rows {
		e.UsedBy = append(e.UsedBy, CategoryUsage{r.AppID, r.AppName, r.CategoryName})
	}
	return e
}

// CheckFilter checks each condition against fields, the Metadata Fields of the Knowledge Bases it
// will filter: its field must be one of theirs, and it must be valid for each of them that has it.
// It returns the valid conditions cleaned up (text trimmed) and an error for each invalid one, with
// paths relative to the filter ("<i>.field", "<i>.op", "<i>.value").
func CheckFilter(fields []Field, filter []Condition) (valid []Condition, errs []FieldError) {
	valid = []Condition{}
	for i, c := range filter {
		path := strconv.Itoa(i) + "."
		var found bool
		var bad *FieldError
		for _, f := range fields {
			if f.Key != c.Field {
				continue
			}
			found = true
			if c, bad = checkCondition(f, c); bad != nil {
				break
			}
		}
		switch {
		case !found:
			msg := "no Metadata Field of these Knowledge Bases has this key"
			if _, sys := systemFields[c.Field]; sys {
				msg = c.Field + " is a System Field, which cannot filter answers"
			}
			errs = append(errs, FieldError{path + "field", "unknown_field", msg})
		case bad != nil:
			errs = append(errs, FieldError{path + bad.Field, bad.Code, bad.Message})
		default:
			valid = append(valid, c)
		}
	}
	return valid, errs
}

// checkCondition returns c with its value as stored, or an error on "op" or "value".
func checkCondition(f Field, c Condition) (Condition, *FieldError) {
	if ops := filterOps[f.Type]; !slices.Contains(ops, c.Op) {
		return c, &FieldError{"op", "invalid_option", fmt.Sprintf("a %s field takes %s", f.Type, strings.Join(ops, ", "))}
	}
	if f.Type == "multi_select" {
		f.Type = "select" // one option key, which the Document's options must include
	}
	v, code, msg := checkValue(f, c.Value)
	switch {
	case code != "":
		return c, &FieldError{"value", code, msg}
	case v == nil:
		return c, &FieldError{"value", "required", "a condition needs a value"}
	}
	c.Value = v
	return c, nil
}

// searchConditions are the static and extracted filters as one Knowledge Base's payload
// conditions. A static condition on a field the Knowledge Base does not have, or no longer valid
// for its field, is skipped (a Category's filter is about its Knowledge Bases that have the field;
// chat logs the invalid ones). An extracted one leaves the Knowledge Base out (ok false): the
// question asks about what it does not record, or about a value it cannot hold.
func searchConditions(fields []Field, static, extracted []Condition) (_ []vector.Condition, ok bool) {
	var out []vector.Condition
	for n, c := range slices.Concat(static, extracted) {
		isStatic := n < len(static)
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == c.Field })
		if i < 0 && isStatic {
			continue
		}
		if i < 0 {
			return nil, false
		}
		c, bad := checkCondition(fields[i], c)
		if bad != nil && isStatic {
			continue
		}
		if bad != nil {
			return nil, false
		}
		out = append(out, vector.Condition{Key: c.Field, Type: fields[i].Type, Op: c.Op, Value: c.Value})
	}
	return out, true
}

// CreatePayloadIndexArgs indexes a Metadata Field in its Knowledge Base's vector payload, so
// filters on it are fast and text matches are full-text. Re-running it is safe.
type CreatePayloadIndexArgs struct {
	KnowledgeBaseID uuid.UUID `json:"kb_id"`
	Key             string    `json:"key"`
	Type            string    `json:"type"`
}

func (CreatePayloadIndexArgs) Kind() string { return "create_payload_index" }

// EnqueuePayloadIndexes enqueues a payload index job for every Metadata Field, so fields made
// before indexes existed, or whose index job failed, get one. The jobs are idempotent.
// ponytail: one job per field per run; track indexed fields if that ever counts.
func (s *Service) EnqueuePayloadIndexes(ctx context.Context) error {
	rows, err := s.q.ListAllMetadataFields(ctx)
	if err != nil {
		return fmt.Errorf("listing metadata fields: %w", err)
	}
	var jobs []river.InsertManyParams
	for _, r := range rows {
		jobs = append(jobs, river.InsertManyParams{Args: CreatePayloadIndexArgs{r.KbID, r.Key, r.Type}})
	}
	if len(jobs) == 0 {
		return nil
	}
	if _, err := s.queue.InsertMany(ctx, jobs); err != nil {
		return fmt.Errorf("enqueueing payload indexes: %w", err)
	}
	return nil
}

// CreatePayloadIndex is the work of a CreatePayloadIndexArgs job. A Knowledge Base deleted
// meanwhile has nothing to index.
func (s *Service) CreatePayloadIndex(ctx context.Context, a CreatePayloadIndexArgs) error {
	err := s.vectors.CreatePayloadIndex(ctx, a.KnowledgeBaseID, a.Key, a.Type)
	if vector.IsRejected(err) {
		if _, gerr := s.Get(ctx, a.KnowledgeBaseID); errors.Is(gerr, ErrNotFound) {
			return nil
		}
	}
	return err
}
