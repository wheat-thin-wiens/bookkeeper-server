package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"bookkeeper-server/internal/db"
)

const (
	defaultSessionTTL      = 30 * 24 * time.Hour
	minPasswordLen         = 8
	maxPasswordBytes       = 72
	setupAdvisoryLockKey   = 748291043
	apiTokenPrefix         = "bk_"
	pgUniqueViolationCode  = "23505"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,64}$`)

// Service manages users, browser sessions, and OPDS/API tokens.
type Service struct {
	pool       *pgxpool.Pool
	queries    *db.Queries
	sessionTTL time.Duration
	bcryptCost int
}

// NewService constructs an auth Service backed by PostgreSQL.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{
		pool:       pool,
		queries:    db.New(pool),
		sessionTTL: defaultSessionTTL,
		bcryptCost: bcrypt.DefaultCost,
	}
}

// NeedsSetup returns true when no user accounts exist yet.
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	count, err := s.queries.CountUsers(ctx)
	if err != nil {
		return false, fmt.Errorf("auth: count users: %w", err)
	}
	return count == 0, nil
}

// SetupAdmin creates the initial administrator account and starts a login session.
// Returns ErrSetupComplete if any user already exists.
func (s *Service) SetupAdmin(ctx context.Context, username, password string) (Session, error) {
	username, err := validateUsername(username)
	if err != nil {
		return Session{}, err
	}
	if err := validatePassword(password); err != nil {
		return Session{}, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return Session{}, fmt.Errorf("auth: hash password: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("auth: begin setup tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent first-run setup calls.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", setupAdvisoryLockKey); err != nil {
		return Session{}, fmt.Errorf("auth: lock setup: %w", err)
	}

	q := db.New(tx)
	count, err := q.CountUsers(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("auth: count users: %w", err)
	}
	if count > 0 {
		return Session{}, ErrSetupComplete
	}

	userRow, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     username,
		PasswordHash: string(hash),
		Role:         RoleAdmin,
	})
	if err != nil {
		return Session{}, mapUserCreateError(err)
	}

	session, err := s.createSession(ctx, q, mapUser(userRow))
	if err != nil {
		return Session{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("auth: commit setup tx: %w", err)
	}

	return session, nil
}

// CreateUser creates a new user account (intended for admin use).
func (s *Service) CreateUser(ctx context.Context, username, password, role string) (User, error) {
	username, err := validateUsername(username)
	if err != nil {
		return User{}, err
	}
	if err := validatePassword(password); err != nil {
		return User{}, err
	}
	if role == "" {
		role = RoleUser
	}
	if role != RoleAdmin && role != RoleUser {
		return User{}, fmt.Errorf("%w: role must be %q or %q", ErrInvalidInput, RoleAdmin, RoleUser)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return User{}, fmt.Errorf("auth: hash password: %w", err)
	}

	row, err := s.queries.CreateUser(ctx, db.CreateUserParams{
		Username:     username,
		PasswordHash: string(hash),
		Role:         role,
	})
	if err != nil {
		return User{}, mapUserCreateError(err)
	}

	return mapUser(row), nil
}

// ListUsers returns all registered user accounts (intended for admin use).
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.queries.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth: list users: %w", err)
	}
	users := make([]User, 0, len(rows))
	for _, r := range rows {
		users = append(users, mapUser(r))
	}
	return users, nil
}

// UpdateUser updates an existing user's role and/or resets their password (intended for admin use).
// Prevents demoting the last remaining admin and revokes existing sessions when password is reset.
func (s *Service) UpdateUser(ctx context.Context, targetID uuid.UUID, in UpdateUserInput) (User, error) {
	if in.Role == nil && in.Password == nil {
		return User{}, fmt.Errorf("%w: at least one of role or password is required", ErrInvalidInput)
	}

	var newRole string
	if in.Role != nil {
		newRole = strings.ToLower(strings.TrimSpace(*in.Role))
		if newRole != RoleAdmin && newRole != RoleUser {
			return User{}, fmt.Errorf("%w: role must be %q or %q", ErrInvalidInput, RoleAdmin, RoleUser)
		}
	}

	var newPasswordHash string
	if in.Password != nil {
		if err := validatePassword(*in.Password); err != nil {
			return User{}, err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*in.Password), s.bcryptCost)
		if err != nil {
			return User{}, fmt.Errorf("auth: hash password: %w", err)
		}
		newPasswordHash = string(hash)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("auth: begin update user tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)
	existing, err := q.GetUserByID(ctx, targetID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, fmt.Errorf("auth: get user: %w", err)
	}

	updated := existing
	if in.Role != nil && newRole != existing.Role {
		if existing.Role == RoleAdmin && newRole != RoleAdmin {
			adminCount, err := q.CountAdmins(ctx)
			if err != nil {
				return User{}, fmt.Errorf("auth: count admins: %w", err)
			}
			if adminCount <= 1 {
				return User{}, ErrLastAdmin
			}
		}
		updated, err = q.UpdateUserRole(ctx, db.UpdateUserRoleParams{
			ID:   targetID,
			Role: newRole,
		})
		if err != nil {
			return User{}, fmt.Errorf("auth: update user role: %w", err)
		}
	}

	if in.Password != nil {
		updated, err = q.UpdateUserPassword(ctx, db.UpdateUserPasswordParams{
			ID:           targetID,
			PasswordHash: newPasswordHash,
		})
		if err != nil {
			return User{}, fmt.Errorf("auth: update user password: %w", err)
		}
		if err := q.DeleteUserSessions(ctx, targetID); err != nil {
			return User{}, fmt.Errorf("auth: revoke user sessions: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("auth: commit update user tx: %w", err)
	}

	return mapUser(updated), nil
}

// DeleteUser removes a user account (intended for admin use).
// Prevents deleting oneself or the last remaining admin.
func (s *Service) DeleteUser(ctx context.Context, actingUserID, targetID uuid.UUID) error {
	if actingUserID == targetID {
		return ErrSelfDelete
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("auth: begin delete user tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)
	existing, err := q.GetUserByID(ctx, targetID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("auth: get user for delete: %w", err)
	}

	if existing.Role == RoleAdmin {
		adminCount, err := q.CountAdmins(ctx)
		if err != nil {
			return fmt.Errorf("auth: count admins: %w", err)
		}
		if adminCount <= 1 {
			return ErrLastAdmin
		}
	}

	if _, err := q.DeleteUser(ctx, targetID); err != nil {
		return fmt.Errorf("auth: delete user: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("auth: commit delete user tx: %w", err)
	}
	return nil
}

// Login verifies username/password and creates a new session.
func (s *Service) Login(ctx context.Context, username, password string) (Session, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return Session{}, ErrInvalidCredentials
	}

	userRow, err := s.queries.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Session{}, ErrInvalidCredentials
		}
		return Session{}, fmt.Errorf("auth: lookup user: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(userRow.PasswordHash), []byte(password)); err != nil {
		return Session{}, ErrInvalidCredentials
	}

	return s.createSession(ctx, s.queries, mapUser(userRow))
}

// Logout revokes a browser session token if present.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	if err := s.queries.DeleteSessionByTokenHash(ctx, hashToken(rawToken)); err != nil {
		return fmt.Errorf("auth: delete session: %w", err)
	}
	return nil
}

// AuthenticateSession validates a raw session cookie token and returns the associated user.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return User{}, ErrUnauthorized
	}

	tokenHash := hashToken(rawToken)
	row, err := s.queries.GetSessionWithUserByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUnauthorized
		}
		return User{}, fmt.Errorf("auth: lookup session: %w", err)
	}

	if time.Now().After(row.ExpiresAt) {
		_ = s.queries.DeleteSessionByTokenHash(ctx, tokenHash)
		return User{}, ErrUnauthorized
	}

	return User{
		ID:        row.UserID,
		Username:  row.Username,
		Role:      row.Role,
		CreatedAt: row.UserCreatedAt,
	}, nil
}

// AuthenticateBearer validates an API/OPDS bearer token and returns the owning user.
func (s *Service) AuthenticateBearer(ctx context.Context, rawToken string) (User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return User{}, ErrUnauthorized
	}

	row, err := s.queries.GetAPITokenWithUserByHash(ctx, hashToken(rawToken))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUnauthorized
		}
		return User{}, fmt.Errorf("auth: lookup api token: %w", err)
	}

	_ = s.queries.TouchAPIToken(ctx, row.TokenID)

	return User{
		ID:        row.UserID,
		Username:  row.Username,
		Role:      row.Role,
		CreatedAt: row.UserCreatedAt,
	}, nil
}

// AuthenticateBasic validates HTTP Basic credentials (used by OPDS clients and e-readers).
// The secret may be either the user's password or one of the user's personal API tokens.
func (s *Service) AuthenticateBasic(ctx context.Context, username, secret string) (User, error) {
	username = strings.TrimSpace(username)
	if username == "" || secret == "" {
		return User{}, ErrUnauthorized
	}

	// First check if the secret is a personal API token belonging to this user.
	if strings.HasPrefix(secret, apiTokenPrefix) {
		user, err := s.AuthenticateBearer(ctx, secret)
		if err == nil && strings.EqualFold(user.Username, username) {
			return user, nil
		}
		return User{}, ErrUnauthorized
	}

	userRow, err := s.queries.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUnauthorized
		}
		return User{}, fmt.Errorf("auth: basic lookup user: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(userRow.PasswordHash), []byte(secret)); err != nil {
		return User{}, ErrUnauthorized
	}

	return mapUser(userRow), nil
}

// CreateAPIToken generates a new personal API/OPDS token for a user.
func (s *Service) CreateAPIToken(ctx context.Context, userID uuid.UUID, name string) (CreatedAPIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return CreatedAPIToken{}, fmt.Errorf("%w: token name must be 1-100 characters", ErrInvalidInput)
	}

	rawToken, err := generateToken(apiTokenPrefix)
	if err != nil {
		return CreatedAPIToken{}, err
	}

	row, err := s.queries.CreateAPIToken(ctx, db.CreateAPITokenParams{
		UserID:    userID,
		Name:      name,
		TokenHash: hashToken(rawToken),
	})
	if err != nil {
		return CreatedAPIToken{}, fmt.Errorf("auth: create api token: %w", err)
	}

	return CreatedAPIToken{
		APIToken: APIToken{
			ID:         row.ID,
			Name:       row.Name,
			LastUsedAt: row.LastUsedAt,
			CreatedAt:  row.CreatedAt,
		},
		Token: rawToken,
	}, nil
}

// ListAPITokens returns all personal API/OPDS tokens for a user (without raw secrets).
func (s *Service) ListAPITokens(ctx context.Context, userID uuid.UUID) ([]APIToken, error) {
	rows, err := s.queries.ListUserAPITokens(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list api tokens: %w", err)
	}

	tokens := make([]APIToken, 0, len(rows))
	for _, r := range rows {
		tokens = append(tokens, APIToken{
			ID:         r.ID,
			Name:       r.Name,
			LastUsedAt: r.LastUsedAt,
			CreatedAt:  r.CreatedAt,
		})
	}
	return tokens, nil
}

// DeleteAPIToken revokes a personal API/OPDS token owned by userID.
func (s *Service) DeleteAPIToken(ctx context.Context, userID, tokenID uuid.UUID) error {
	rows, err := s.queries.DeleteAPIToken(ctx, db.DeleteAPITokenParams{
		ID:     tokenID,
		UserID: userID,
	})
	if err != nil {
		return fmt.Errorf("auth: delete api token: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) createSession(ctx context.Context, q *db.Queries, user User) (Session, error) {
	rawToken, err := generateToken("")
	if err != nil {
		return Session{}, err
	}
	expiresAt := time.Now().UTC().Add(s.sessionTTL)

	if _, err := q.CreateSession(ctx, db.CreateSessionParams{
		UserID:    user.ID,
		TokenHash: hashToken(rawToken),
		ExpiresAt: expiresAt,
	}); err != nil {
		return Session{}, fmt.Errorf("auth: create session: %w", err)
	}

	return Session{
		Token:     rawToken,
		ExpiresAt: expiresAt,
		User:      user,
	}, nil
}

func validateUsername(raw string) (string, error) {
	username := strings.TrimSpace(raw)
	if !usernamePattern.MatchString(username) {
		return "", fmt.Errorf("%w: username must be 2-64 characters (letters, numbers, ., _, -)", ErrInvalidInput)
	}
	return username, nil
}

func validatePassword(password string) error {
	if len(password) < minPasswordLen {
		return fmt.Errorf("%w: password must be at least %d characters", ErrInvalidInput, minPasswordLen)
	}
	if len([]byte(password)) > maxPasswordBytes {
		return fmt.Errorf("%w: password must be at most %d bytes", ErrInvalidInput, maxPasswordBytes)
	}
	return nil
}

func generateToken(prefix string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: generate random token: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func mapUser(row db.User) User {
	return User{
		ID:        row.ID,
		Username:  row.Username,
		Role:      row.Role,
		CreatedAt: row.CreatedAt,
	}
}

func mapUserCreateError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolationCode {
		return ErrUsernameTaken
	}
	return fmt.Errorf("auth: create user: %w", err)
}
