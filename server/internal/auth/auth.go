// Package auth owns Users, roles, password hashing and sessions.
// The first User created on a fresh instance becomes Admin.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"rag-assistant/server/internal/db"
)

// SessionTTL is how long a session stays valid after login.
// ponytail: fixed expiry, no sliding renewal; add a touch on Authenticate if Users complain.
const SessionTTL = 30 * 24 * time.Hour

type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

type User struct {
	ID        uuid.UUID
	Email     string
	Role      Role
	CreatedAt time.Time
}

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrUnauthenticated    = errors.New("no valid session")
	ErrAlreadySetUp       = errors.New("the instance already has an Admin")
)

type Service struct {
	pool *pgxpool.Pool
	q    *db.Queries
}

func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool, q: db.New(pool)}
}

// SetupRequired reports whether no User exists yet.
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	n, err := s.q.CountUsers(ctx)
	if err != nil {
		return false, fmt.Errorf("counting users: %w", err)
	}
	return n == 0, nil
}

// Setup creates the first User as Admin and opens a session for them.
// It returns ErrAlreadySetUp once any User exists.
func (s *Service) Setup(ctx context.Context, email, password string) (User, string, error) {
	hash, err := hashPassword(password)
	if err != nil {
		return User{}, "", err
	}
	var (
		u     db.User
		token string
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		// Serializes concurrent setups so only one of them can see zero Users.
		if err := q.LockBootstrap(ctx); err != nil {
			return fmt.Errorf("locking bootstrap: %w", err)
		}
		n, err := q.CountUsers(ctx)
		if err != nil {
			return fmt.Errorf("counting users: %w", err)
		}
		if n > 0 {
			return ErrAlreadySetUp
		}
		u, err = q.CreateUser(ctx, db.CreateUserParams{Email: normalizeEmail(email), PasswordHash: hash, Role: string(RoleAdmin)})
		if err != nil {
			return fmt.Errorf("creating admin: %w", err)
		}
		// In the same transaction: an Admin nobody is logged in as would lock the instance.
		token, err = newSession(ctx, q, u.ID)
		return err
	})
	if err != nil {
		return User{}, "", err
	}
	return toUser(u), token, nil
}

// Login checks the credentials and opens a session, returning its token.
func (s *Service) Login(ctx context.Context, email, password string) (User, string, error) {
	u, err := s.q.GetUserByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, pgx.ErrNoRows) {
		// Spend the same time as a real check so response timing doesn't reveal which emails exist.
		_ = bcrypt.CompareHashAndPassword(dummyHash, prehash(password))
		return User{}, "", ErrInvalidCredentials
	}
	if err != nil {
		return User{}, "", fmt.Errorf("looking up user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), prehash(password)) != nil {
		return User{}, "", ErrInvalidCredentials
	}
	token, err := newSession(ctx, s.q, u.ID)
	if err != nil {
		return User{}, "", err
	}
	return toUser(u), token, nil
}

// Logout ends the session behind token. An unknown token is not an error.
func (s *Service) Logout(ctx context.Context, token string) error {
	if err := s.q.DeleteSession(ctx, tokenHash(token)); err != nil {
		return fmt.Errorf("deleting session: %w", err)
	}
	return nil
}

// Authenticate returns the User behind a session token, or ErrUnauthenticated.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrUnauthenticated
	}
	u, err := s.q.GetSessionUser(ctx, tokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthenticated
	}
	if err != nil {
		return User{}, fmt.Errorf("looking up session: %w", err)
	}
	return toUser(u), nil
}

// PurgeExpiredSessions deletes sessions past their expiry and reports how many went.
func (s *Service) PurgeExpiredSessions(ctx context.Context) (int64, error) {
	n, err := s.q.DeleteExpiredSessions(ctx)
	if err != nil {
		return 0, fmt.Errorf("deleting expired sessions: %w", err)
	}
	return n, nil
}

func newSession(ctx context.Context, q *db.Queries, userID uuid.UUID) (string, error) {
	token := rand.Text()
	err := q.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: tokenHash(token),
		UserID:    userID,
		ExpiresAt: time.Now().Add(SessionTTL),
	})
	if err != nil {
		return "", fmt.Errorf("creating session: %w", err)
	}
	return token, nil
}

const bcryptCost = 12

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("timing-equalizer"), bcryptCost)

func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword(prehash(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("hashing password: %w", err)
	}
	return string(h), nil
}

// prehash lifts bcrypt's 72-byte input limit, which a long Cyrillic passphrase can exceed.
func prehash(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return []byte(base64.StdEncoding.EncodeToString(sum[:]))
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func toUser(u db.User) User {
	return User{ID: u.ID, Email: u.Email, Role: Role(u.Role), CreatedAt: u.CreatedAt}
}
