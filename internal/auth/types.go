package auth

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

var (
	// ErrInvalidCredentials is returned when username/password or token verification fails.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	// ErrUnauthorized is returned when a session or token is missing, invalid, or expired.
	ErrUnauthorized = errors.New("auth: unauthorized")
	// ErrForbidden is returned when an authenticated user lacks required permissions.
	ErrForbidden = errors.New("auth: forbidden")
	// ErrUsernameTaken is returned when creating a user with an already-registered username.
	ErrUsernameTaken = errors.New("auth: username already exists")
	// ErrSetupComplete is returned when initial admin setup is attempted after users already exist.
	ErrSetupComplete = errors.New("auth: initial setup already completed")
	// ErrInvalidInput is returned when username, password, role, or token name fails validation.
	ErrInvalidInput = errors.New("auth: invalid input")
	// ErrNotFound is returned when a requested auth resource (e.g. token) does not exist.
	ErrNotFound = errors.New("auth: not found")
	// ErrLastAdmin is returned when attempting to demote or delete the last remaining admin.
	ErrLastAdmin = errors.New("auth: cannot demote or delete the last remaining admin")
	// ErrSelfDelete is returned when an admin attempts to delete their own account.
	ErrSelfDelete = errors.New("auth: cannot delete your own account")
)

// UpdateUserInput holds admin-driven changes to an existing user account.
type UpdateUserInput struct {
	Role     *string `json:"role,omitempty"`
	Password *string `json:"password,omitempty"`
}

// User represents an authenticated Bookkeeper account.
type User struct {
	ID        uuid.UUID `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// IsAdmin reports whether the user has administrator privileges.
func (u User) IsAdmin() bool {
	return u.Role == RoleAdmin
}

// Session represents an active browser login session.
type Session struct {
	Token     string    `json:"-"`
	ExpiresAt time.Time `json:"expires_at"`
	User      User      `json:"user"`
}

// APIToken represents metadata for a personal API / OPDS token.
type APIToken struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// CreatedAPIToken includes the raw secret token returned exactly once upon creation.
type CreatedAPIToken struct {
	APIToken
	Token string `json:"token"`
}
