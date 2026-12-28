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

func TestNormalizeProgressInput(t *testing.T) {
	page12 := int32(12)
	pageZero := int32(0)

	t.Run("explicit unread allows empty location/page and resets fields", func(t *testing.T) {
		loc, page, prog, status, err := normalizeProgressInput(UpsertProgressInput{
			Status:   StatusUnread,
			Progress: 0.4,
			Location: "page:12",
			Page:     &page12,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if loc != "" || page != nil || prog != 0 || status != StatusUnread {
			t.Errorf("got (%q, %v, %v, %q), want (\"\", nil, 0, unread)", loc, page, prog, status)
		}
	})

	t.Run("explicit finished allows empty location and page", func(t *testing.T) {
		loc, page, prog, status, err := normalizeProgressInput(UpsertProgressInput{
			Status:   StatusFinished,
			Progress: 1,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if loc != "" || page != nil || prog != 1 || status != StatusFinished {
			t.Errorf("got (%q, %v, %v, %q), want (\"\", nil, 1, finished)", loc, page, prog, status)
		}
	})

	t.Run("explicit finished normalizes optional page when provided", func(t *testing.T) {
		loc, page, _, status, err := normalizeProgressInput(UpsertProgressInput{
			Status:   StatusFinished,
			Progress: 1,
			Page:     &page12,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if loc != "page:12" || page == nil || *page != 12 || status != StatusFinished {
			t.Errorf("got (%q, %v, %q), want (\"page:12\", 12, finished)", loc, page, status)
		}
	})

	t.Run("explicit finished rejects invalid page < 1", func(t *testing.T) {
		if _, _, _, _, err := normalizeProgressInput(UpsertProgressInput{
			Status:   StatusFinished,
			Progress: 1,
			Page:     &pageZero,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("reading requires location or page", func(t *testing.T) {
		if _, _, _, _, err := normalizeProgressInput(UpsertProgressInput{
			Status:   StatusReading,
			Progress: 0.5,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("omitted status still requires location or page", func(t *testing.T) {
		if _, _, _, _, err := normalizeProgressInput(UpsertProgressInput{
			Progress: 0.5,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("omitted status (0.5) error = %v, want ErrInvalidInput", err)
		}
		if _, _, _, _, err := normalizeProgressInput(UpsertProgressInput{
			Progress: 0,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("omitted status (0) error = %v, want ErrInvalidInput", err)
		}
	})
}
