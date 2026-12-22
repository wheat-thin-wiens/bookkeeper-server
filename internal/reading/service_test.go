package reading

import (
	"errors"
	"testing"
)

func TestNormalizeLocation(t *testing.T) {
	page42 := int32(42)
	pageZero := int32(0)

	loc, err := normalizeLocation("", &page42)
	if err != nil || loc != "page:42" {
		t.Errorf("normalizeLocation(\"\", 42) = (%q, %v), want (\"page:42\", nil)", loc, err)
	}

	loc, err = normalizeLocation("epubcfi(/6/4!/4/2)", nil)
	if err != nil || loc != "epubcfi(/6/4!/4/2)" {
		t.Errorf("normalizeLocation(cfi) = (%q, %v)", loc, err)
	}

	if _, err := normalizeLocation("", nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("normalizeLocation empty error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeLocation("", &pageZero); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("normalizeLocation page=0 error = %v, want ErrInvalidInput", err)
	}
}

func TestResolveStatus(t *testing.T) {
	tests := []struct {
		raw      string
		progress float32
		want     string
		wantErr  bool
	}{
		{"", 0, StatusUnread, false},
		{"", 0.5, StatusReading, false},
		{"", 1.0, StatusFinished, false},
		{"finished", 0.9, StatusFinished, false},
		{"invalid", 0.5, "", true},
	}

	for _, tc := range tests {
		got, err := resolveStatus(tc.raw, tc.progress)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidInput) {
				t.Errorf("resolveStatus(%q, %v) error = %v, want ErrInvalidInput", tc.raw, tc.progress, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("resolveStatus(%q, %v) = (%q, %v), want (%q, nil)", tc.raw, tc.progress, got, err, tc.want)
		}
	}
}
