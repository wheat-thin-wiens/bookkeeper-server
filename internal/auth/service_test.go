package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	valid := []string{"ethan", "reader_1", "jane.doe", "user-42"}
	for _, u := range valid {
		if _, err := validateUsername(u); err != nil {
			t.Errorf("validateUsername(%q) unexpected error: %v", u, err)
		}
	}

	invalid := []string{"", "a", "bad user", "user@example.com", strings.Repeat("a", 65)}
	for _, u := range invalid {
		if _, err := validateUsername(u); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("validateUsername(%q) error = %v, want ErrInvalidInput", u, err)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if err := validatePassword("correct-horse"); err != nil {
		t.Errorf("validatePassword(valid) unexpected error: %v", err)
	}
	if err := validatePassword("short"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("validatePassword(short) error = %v, want ErrInvalidInput", err)
	}
	if err := validatePassword(strings.Repeat("x", 73)); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("validatePassword(too long) error = %v, want ErrInvalidInput", err)
	}
}

func TestGenerateAndHashToken(t *testing.T) {
	tok, err := generateToken(apiTokenPrefix)
	if err != nil {
		t.Fatalf("generateToken() error = %v", err)
	}
	if !strings.HasPrefix(tok, apiTokenPrefix) {
		t.Errorf("token %q missing prefix %q", tok, apiTokenPrefix)
	}
	h := hashToken(tok)
	if len(h) != 64 {
		t.Errorf("hashToken length = %d, want 64", len(h))
	}
	if h != hashToken(tok) {
		t.Errorf("hashToken is not deterministic")
	}
}
