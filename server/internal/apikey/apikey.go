// Package apikey owns API Keys: secrets that let an outside system use the public API within one
// scope. Only a hash of the secret is stored; the secret is shown once, when the key is created.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/db"
)

// Kind is what a key's scope is: a Knowledge Base (to manage its Documents) or an App (to chat).
type Kind string

const (
	KnowledgeBase Kind = "knowledge_base"
	App           Kind = "app"
)

// prefixes start each Kind's secrets, so a leaked one says what it opens.
var prefixes = map[Kind]string{KnowledgeBase: "kb_live_", App: "app_live_"}

// Scope is the one thing a key may use.
type Scope struct {
	Kind Kind
	ID   uuid.UUID
}

type Key struct {
	ID        uuid.UUID
	Name      string
	Scope     Scope
	Mask      string // the secret's prefix and last 4 characters
	CreatedAt time.Time
	RevokedAt *time.Time // nil while the key works
}

var (
	ErrNotFound = errors.New("not found")
	// ErrInvalid means the secret names no key: unknown, or revoked.
	ErrInvalid = errors.New("the API Key is missing, unknown or revoked")
	// ErrWrongScope means the key works, but not for what was asked: its scope is another one.
	ErrWrongScope = errors.New("this API Key is scoped to another Knowledge Base or App")
)

type Service struct{ q *db.Queries }

func New(pool *pgxpool.Pool) *Service { return &Service{db.New(pool)} }

// Create makes a key for scope and returns it with its secret, which is never available again.
// ErrNotFound when the scope does not exist.
func (s *Service) Create(ctx context.Context, scope Scope, name string) (Key, string, error) {
	secret := prefixes[scope.Kind] + rand.Text()
	kbID, appID := scope.columns()
	r, err := s.q.CreateAPIKey(ctx, db.CreateAPIKeyParams{
		Name: strings.TrimSpace(name), KbID: kbID, AppID: appID, SecretHash: hash(secret),
		Mask: prefixes[scope.Kind] + "…" + secret[len(secret)-4:],
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return Key{}, "", ErrNotFound
	}
	if err != nil {
		return Key{}, "", fmt.Errorf("creating api key: %w", err)
	}
	return toKey(db.ListAPIKeysRow(r)), secret, nil
}

// List returns the keys of scope, revoked ones included, oldest first; ErrNotFound when the scope
// does not exist.
func (s *Service) List(ctx context.Context, scope Scope) ([]Key, error) {
	kbID, appID := scope.columns()
	ok, err := s.q.ScopeExists(ctx, db.ScopeExistsParams{KbID: kbID, AppID: appID})
	if err != nil {
		return nil, fmt.Errorf("checking the scope: %w", err)
	}
	if !ok {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListAPIKeys(ctx, db.ListAPIKeysParams{KbID: kbID, AppID: appID})
	if err != nil {
		return nil, fmt.Errorf("listing api keys: %w", err)
	}
	out := make([]Key, len(rows))
	for i, r := range rows {
		out[i] = toKey(r)
	}
	return out, nil
}

// Revoke stops the key working at once; it stays listed. Revoking it again changes nothing.
func (s *Service) Revoke(ctx context.Context, id uuid.UUID) error {
	n, err := s.q.RevokeAPIKey(ctx, id)
	if err != nil {
		return fmt.Errorf("revoking api key: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Authenticate returns the scope of the key whose secret this is, or ErrInvalid.
func (s *Service) Authenticate(ctx context.Context, secret string) (Scope, error) {
	if secret == "" {
		return Scope{}, ErrInvalid
	}
	r, err := s.q.GetAPIKeyScope(ctx, hash(secret))
	if errors.Is(err, pgx.ErrNoRows) {
		return Scope{}, ErrInvalid
	}
	if err != nil {
		return Scope{}, fmt.Errorf("authenticating api key: %w", err)
	}
	return scopeOf(r.KbID, r.AppID), nil
}

// columns are the scope as api_keys stores it: the id in its Kind's column, the other NULL.
func (s Scope) columns() (kbID, appID *uuid.UUID) {
	if s.Kind == App {
		return nil, &s.ID
	}
	return &s.ID, nil
}

// scopeOf reverses columns; the table's CHECK sets exactly one.
func scopeOf(kbID, appID *uuid.UUID) Scope {
	if appID != nil {
		return Scope{App, *appID}
	}
	return Scope{KnowledgeBase, *kbID}
}

// hash is the stored form of a secret. A plain sha256 suffices: the secret is 130 random bits,
// and looking it up by hash compares nothing secret in Go.
func hash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func toKey(r db.ListAPIKeysRow) Key {
	return Key{ID: r.ID, Name: r.Name, Scope: scopeOf(r.KbID, r.AppID), Mask: r.Mask, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt}
}
