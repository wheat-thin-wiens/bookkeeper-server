package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/auth"
)

type stubAuth struct {
	user         auth.User
	sessionToken string
	bearerToken  string
	basicPass    string
}

func (s *stubAuth) NeedsSetup(context.Context) (bool, error) { return false, nil }
func (s *stubAuth) SetupAdmin(context.Context, string, string) (auth.Session, error) {
	return auth.Session{}, auth.ErrSetupComplete
}
func (s *stubAuth) CreateUser(_ context.Context, username, _, role string) (auth.User, error) {
	if role == "" {
		role = auth.RoleUser
	}
	return auth.User{ID: uuid.New(), Username: username, Role: role}, nil
}
func (s *stubAuth) Login(_ context.Context, username, password string) (auth.Session, error) {
	if username == s.user.Username && password == s.basicPass {
		return auth.Session{Token: s.sessionToken, ExpiresAt: time.Now().Add(time.Hour), User: s.user}, nil
	}
	return auth.Session{}, auth.ErrInvalidCredentials
}
func (s *stubAuth) Logout(context.Context, string) error { return nil }
func (s *stubAuth) AuthenticateSession(_ context.Context, rawToken string) (auth.User, error) {
	if rawToken == s.sessionToken {
		return s.user, nil
	}
	return auth.User{}, auth.ErrUnauthorized
}
func (s *stubAuth) AuthenticateBearer(_ context.Context, rawToken string) (auth.User, error) {
	if rawToken == s.bearerToken {
		return s.user, nil
	}
	return auth.User{}, auth.ErrUnauthorized
}
func (s *stubAuth) AuthenticateBasic(_ context.Context, username, secret string) (auth.User, error) {
	if username == s.user.Username && secret == s.basicPass {
		return s.user, nil
	}
	return auth.User{}, auth.ErrUnauthorized
}
func (s *stubAuth) CreateAPIToken(_ context.Context, _ uuid.UUID, name string) (auth.CreatedAPIToken, error) {
	return auth.CreatedAPIToken{APIToken: auth.APIToken{ID: uuid.New(), Name: name}, Token: s.bearerToken}, nil
}
func (s *stubAuth) ListAPITokens(context.Context, uuid.UUID) ([]auth.APIToken, error) {
	return []auth.APIToken{}, nil
}
func (s *stubAuth) DeleteAPIToken(context.Context, uuid.UUID, uuid.UUID) error { return nil }

func TestAuthMiddlewareAndRoles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	stub := &stubAuth{
		user:         auth.User{ID: uuid.New(), Username: "reader", Role: auth.RoleUser},
		sessionToken: "sess-123",
		bearerToken:  "bk_token-456",
		basicPass:    "secretpass",
	}

	r := NewRouter(Dependencies{
		Logger: discardLogger(),
		Auth:   stub,
	})

	t.Run("unauthenticated /auth/me returns 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("session cookie authenticates /auth/me", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "sess-123"})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("bearer token authenticates /auth/me", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer bk_token-456")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("basic auth authenticates /auth/me", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.SetBasicAuth("reader", "secretpass")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("non-admin cannot create users", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users", bytes.NewBufferString(`{"username":"new","password":"password123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "sess-123"})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("login sets HttpOnly session cookie", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"reader","password":"secretpass"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login status = %d, want 200", rec.Code)
		}
		cookies := rec.Result().Cookies()
		if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly {
			t.Fatalf("expected HttpOnly %s cookie, got %+v", sessionCookieName, cookies)
		}
	})
}
