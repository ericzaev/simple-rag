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

// InviteTTL is how long an invite link stays usable.
const InviteTTL = 7 * 24 * time.Hour

type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

type Status string

const (
	StatusActive      Status = "active"
	StatusInvited     Status = "invited" // has not set a password through the invite link yet
	StatusDeactivated Status = "deactivated"
)

type User struct {
	ID          uuid.UUID
	Email       string
	Role        Role
	Status      Status
	CreatedAt   time.Time
	LastLoginAt *time.Time
}

// Invite is the secret half of an invite link, returned once when the User is created.
type Invite struct {
	Token     string
	ExpiresAt time.Time
}

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrUnauthenticated    = errors.New("no valid session")
	ErrAlreadySetUp       = errors.New("the instance already has an Admin")
	ErrNotFound           = errors.New("user not found")
	ErrLastAdmin          = errors.New("the last active Admin cannot be demoted or deactivated")
	ErrNotInvited         = errors.New("only an invited User can get a new invite link")
	ErrInviteInvalid      = errors.New("this invite link is not valid")
	ErrInviteUsed         = errors.New("this invite link has already been used")
	ErrInviteExpired      = errors.New("this invite link has expired; ask an Admin for a new one")
)

// ErrEmailTaken means another User already has the email.
type ErrEmailTaken struct{ ExistingID uuid.UUID }

func (e ErrEmailTaken) Error() string { return "a User with this email already exists" }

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
		u, err = q.CreateUser(ctx, db.CreateUserParams{Email: normalizeEmail(email), PasswordHash: &hash, Role: string(RoleAdmin), Status: string(StatusActive)})
		if err != nil {
			return fmt.Errorf("creating admin: %w", err)
		}
		// In the same transaction: an Admin nobody is logged in as would lock the instance.
		u, token, err = newSession(ctx, q, u.ID)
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
	if u.PasswordHash == nil || u.Status != string(StatusActive) {
		// Same answer and timing as a wrong password, so a User's status doesn't leak.
		_ = bcrypt.CompareHashAndPassword(dummyHash, prehash(password))
		return User{}, "", ErrInvalidCredentials
	}
	if bcrypt.CompareHashAndPassword([]byte(*u.PasswordHash), prehash(password)) != nil {
		return User{}, "", ErrInvalidCredentials
	}
	u, token, err := newSession(ctx, s.q, u.ID)
	if err != nil {
		return User{}, "", err
	}
	return toUser(u), token, nil
}

// CreateUser creates a User. With a password they are active at once; without
// one they are invited, and the returned Invite is the only copy of its token.
func (s *Service) CreateUser(ctx context.Context, email string, role Role, password *string) (User, *Invite, error) {
	p := db.CreateUserParams{Email: normalizeEmail(email), Role: string(role), Status: string(StatusActive)}
	var inv *Invite
	if password != nil {
		hash, err := hashPassword(*password)
		if err != nil {
			return User{}, nil, err
		}
		p.PasswordHash = &hash
	} else {
		inv = &Invite{Token: rand.Text(), ExpiresAt: time.Now().Add(InviteTTL)}
		p.Status, p.InviteTokenHash, p.InviteExpiresAt = string(StatusInvited), tokenHash(inv.Token), &inv.ExpiresAt
	}
	u, err := s.q.CreateUser(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		existing, err := s.q.GetUserByEmail(ctx, p.Email)
		if err != nil {
			return User{}, nil, fmt.Errorf("looking up existing user: %w", err)
		}
		return User{}, nil, ErrEmailTaken{ExistingID: existing.ID}
	}
	if err != nil {
		return User{}, nil, fmt.Errorf("creating user: %w", err)
	}
	return toUser(u), inv, nil
}

// ListUsers returns up to limit Users (clamped to 1..200) after cursor, oldest
// first, and the cursor of the next page (nil on the last one).
func (s *Service) ListUsers(ctx context.Context, cursor *uuid.UUID, limit int) ([]User, *uuid.UUID, error) {
	limit = min(max(limit, 1), 200)
	rows, err := s.q.ListUsers(ctx, db.ListUsersParams{Cursor: cursor, Lim: int32(limit + 1)})
	if err != nil {
		return nil, nil, fmt.Errorf("listing users: %w", err)
	}
	var next *uuid.UUID
	if len(rows) > limit {
		rows = rows[:limit]
		next = &rows[limit-1].ID
	}
	out := make([]User, len(rows))
	for i, u := range rows {
		out[i] = toUser(u)
	}
	return out, next, nil
}

// UpdateUser changes a User's role and/or status (active or deactivated; nil
// leaves a field as it is). Deactivating ends all of the User's sessions.
// Reactivating a User who never set a password returns them to invited.
// It returns ErrLastAdmin rather than leave the instance without an active Admin.
func (s *Service) UpdateUser(ctx context.Context, id uuid.UUID, role *Role, status *Status) (User, error) {
	var u db.User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.LockAdmins(ctx); err != nil {
			return fmt.Errorf("locking admins: %w", err)
		}
		// Locked so a concurrent AcceptInvite or UpdateUser can't change it under us.
		cur, err := q.GetUserForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("loading user: %w", err)
		}
		newRole, newStatus := Role(cur.Role), Status(cur.Status)
		if role != nil {
			newRole = *role
		}
		if status != nil {
			newStatus = *status
		}
		if newStatus == StatusActive && cur.PasswordHash == nil {
			newStatus = StatusInvited
		}
		wasActiveAdmin := cur.Role == string(RoleAdmin) && cur.Status == string(StatusActive)
		if wasActiveAdmin && (newRole != RoleAdmin || newStatus != StatusActive) {
			n, err := q.CountActiveAdmins(ctx)
			if err != nil {
				return fmt.Errorf("counting admins: %w", err)
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		if u, err = q.UpdateUser(ctx, db.UpdateUserParams{ID: id, Role: string(newRole), Status: string(newStatus)}); err != nil {
			return fmt.Errorf("updating user: %w", err)
		}
		if newStatus == StatusDeactivated {
			if err := q.DeleteUserSessions(ctx, id); err != nil {
				return fmt.Errorf("ending sessions: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return User{}, err
	}
	return toUser(u), nil
}

// RegenerateInvite gives an invited User a new invite token with a fresh expiry,
// invalidating the old one. It returns ErrNotInvited for any other status.
func (s *Service) RegenerateInvite(ctx context.Context, id uuid.UUID) (Invite, error) {
	inv := Invite{Token: rand.Text(), ExpiresAt: time.Now().Add(InviteTTL)}
	_, err := s.q.ReplaceInvite(ctx, db.ReplaceInviteParams{ID: id, InviteTokenHash: tokenHash(inv.Token), InviteExpiresAt: &inv.ExpiresAt})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.q.GetUser(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return Invite{}, ErrNotFound
		} else if err != nil {
			return Invite{}, fmt.Errorf("loading user: %w", err)
		}
		return Invite{}, ErrNotInvited
	}
	if err != nil {
		return Invite{}, fmt.Errorf("replacing invite: %w", err)
	}
	return inv, nil
}

// AcceptInvite sets an invited User's password, activates them and opens a session.
func (s *Service) AcceptInvite(ctx context.Context, token, password string) (User, string, error) {
	h := tokenHash(token)
	// Check the token before paying for bcrypt, so a bad token costs the server nothing.
	if err := inviteProblem(s.q.GetUserByInvite(ctx, h)); err != nil {
		return User{}, "", err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return User{}, "", err
	}
	var (
		u       db.User
		session string
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		// The conditional update is the real guard: the invite may have changed since the check.
		accepted, err := q.AcceptInvite(ctx, db.AcceptInviteParams{InviteTokenHash: h, PasswordHash: &hash})
		if errors.Is(err, pgx.ErrNoRows) {
			if err := inviteProblem(q.GetUserByInvite(ctx, h)); err != nil {
				return err
			}
			return ErrInviteExpired // only the database clock is left to disagree
		}
		if err != nil {
			return fmt.Errorf("accepting invite: %w", err)
		}
		u, session, err = newSession(ctx, q, accepted.ID)
		return err
	})
	if err != nil {
		return User{}, "", err
	}
	return toUser(u), session, nil
}

// inviteProblem says why the User found by an invite token can't accept it, or nil if they can.
func inviteProblem(u db.User, err error) error {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrInviteInvalid
	case err != nil:
		return fmt.Errorf("looking up invite: %w", err)
	case u.PasswordHash != nil:
		return ErrInviteUsed
	case u.Status != string(StatusInvited):
		return ErrInviteInvalid
	case u.InviteExpiresAt == nil || !time.Now().Before(*u.InviteExpiresAt):
		return ErrInviteExpired
	}
	return nil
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

// newSession opens a session for the User and records the login, returning the
// User as it now stands and the session token.
func newSession(ctx context.Context, q *db.Queries, userID uuid.UUID) (db.User, string, error) {
	token := rand.Text()
	err := q.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: tokenHash(token),
		UserID:    userID,
		ExpiresAt: time.Now().Add(SessionTTL),
	})
	if err != nil {
		return db.User{}, "", fmt.Errorf("creating session: %w", err)
	}
	u, err := q.TouchLastLogin(ctx, userID)
	if err != nil {
		return db.User{}, "", fmt.Errorf("recording login: %w", err)
	}
	return u, token, nil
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
	return User{ID: u.ID, Email: u.Email, Role: Role(u.Role), Status: Status(u.Status), CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt}
}
