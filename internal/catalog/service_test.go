package catalog

import "testing"

func TestSortTitle(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"The Hobbit", "Hobbit"},
		{"A Wizard of Earthsea", "Wizard of Earthsea"},
		{"An Introduction to Go", "Introduction to Go"},
		{"Dune", "Dune"},
		{"the", "the"},
		{"  The Left Hand of Darkness  ", "Left Hand of Darkness"},
	}

	for _, tc := range tests {
		if got := SortTitle(tc.in); got != tc.want {
			t.Errorf("SortTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSortAuthorName(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"Ursula K. Le Guin", "Guin, Ursula K. Le"},
		{"Frank Herbert", "Herbert, Frank"},
		{"Herbert, Frank", "Herbert, Frank"},
		{"Plato", "Plato"},
	}

	for _, tc := range tests {
		if got := SortAuthorName(tc.in); got != tc.want {
			t.Errorf("SortAuthorName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
