//go:build integration

package auth_test

import (
	"context"
	"errors"
	"testing"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/testutil"
)

func TestAuthServiceFlow(t *testing.T) {
	pool := testutil.NewTestDB(t)
	svc := auth.NewService(pool)
	ctx := context.Background()

	// Fresh DB requires initial setup
	needsSetup, err := svc.NeedsSetup(ctx)
	if err != nil {
		t.Fatalf("NeedsSetup() error = %v", err)
	}
	if !needsSetup {
		t.Fatal("NeedsSetup() = false, want true")
	}

	// Setup initial admin
	sess, err := svc.SetupAdmin(ctx, "admin", "supersecret123")
	if err != nil {
		t.Fatalf("SetupAdmin() error = %v", err)
	}
	if !sess.User.IsAdmin() || sess.Token == "" {
		t.Fatalf("unexpected setup session: %+v", sess)
	}

	// Second setup attempt must fail
	if _, err := svc.SetupAdmin(ctx, "other", "supersecret123"); !errors.Is(err, auth.ErrSetupComplete) {
		t.Errorf("second SetupAdmin() error = %v, want ErrSetupComplete", err)
	}

	// Session authentication succeeds
	authed, err := svc.AuthenticateSession(ctx, sess.Token)
	if err != nil {
		t.Fatalf("AuthenticateSession() error = %v", err)
	}
	if authed.ID != sess.User.ID {
		t.Errorf("AuthenticateSession() user = %v, want %v", authed.ID, sess.User.ID)
	}

	// Logout revokes session
	if err := svc.Logout(ctx, sess.Token); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, sess.Token); !errors.Is(err, auth.ErrUnauthorized) {
		t.Errorf("AuthenticateSession after logout error = %v, want ErrUnauthorized", err)
	}

	// Login with valid & invalid credentials
	if _, err := svc.Login(ctx, "admin", "wrongpass"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("Login(wrongpass) error = %v, want ErrInvalidCredentials", err)
	}
	loginSess, err := svc.Login(ctx, "ADMIN", "supersecret123")
	if err != nil {
		t.Fatalf("Login(valid) error = %v", err)
	}
	if loginSess.User.Username != "admin" {
		t.Errorf("Login user = %q, want admin", loginSess.User.Username)
	}

	// Create additional user + case-insensitive uniqueness check
	reader, err := svc.CreateUser(ctx, "reader", "readerpass123", auth.RoleUser)
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if reader.IsAdmin() {
		t.Errorf("reader should not be admin")
	}
	if _, err := svc.CreateUser(ctx, "READER", "otherpass123", auth.RoleUser); !errors.Is(err, auth.ErrUsernameTaken) {
		t.Errorf("duplicate CreateUser() error = %v, want ErrUsernameTaken", err)
	}

	// Personal API / OPDS token lifecycle + Basic/Bearer auth
	createdTok, err := svc.CreateAPIToken(ctx, reader.ID, "KOReader")
	if err != nil {
		t.Fatalf("CreateAPIToken() error = %v", err)
	}

	bearerUser, err := svc.AuthenticateBearer(ctx, createdTok.Token)
	if err != nil || bearerUser.ID != reader.ID {
		t.Fatalf("AuthenticateBearer() = (%v, %v), want reader", bearerUser, err)
	}

	basicTokUser, err := svc.AuthenticateBasic(ctx, "reader", createdTok.Token)
	if err != nil || basicTokUser.ID != reader.ID {
		t.Fatalf("AuthenticateBasic(token) = (%v, %v), want reader", basicTokUser, err)
	}

	basicPassUser, err := svc.AuthenticateBasic(ctx, "reader", "readerpass123")
	if err != nil || basicPassUser.ID != reader.ID {
		t.Fatalf("AuthenticateBasic(password) = (%v, %v), want reader", basicPassUser, err)
	}

	tokens, err := svc.ListAPITokens(ctx, reader.ID)
	if err != nil || len(tokens) != 1 || tokens[0].LastUsedAt == nil {
		t.Fatalf("ListAPITokens() = (%+v, %v), want 1 token with LastUsedAt set", tokens, err)
	}

	if err := svc.DeleteAPIToken(ctx, reader.ID, createdTok.ID); err != nil {
		t.Fatalf("DeleteAPIToken() error = %v", err)
	}
	if _, err := svc.AuthenticateBearer(ctx, createdTok.Token); !errors.Is(err, auth.ErrUnauthorized) {
		t.Errorf("AuthenticateBearer after delete error = %v, want ErrUnauthorized", err)
	}
}
