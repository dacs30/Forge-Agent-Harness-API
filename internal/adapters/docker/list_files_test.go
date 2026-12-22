package docker

import (
	"strings"
	"testing"
)

func TestListingFits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries int
		path    string
		want    bool
	}{
		{"empty", 0, "/", true},
		{"large directory", 100_000, "/workspace/node_modules", true},
		{"too many entries", 1_000_000, "/", false},
		{"long path repeated per entry", 100_000, "/" + strings.Repeat("a", 4000), false},
	} {
		if got := listingFits(strings.Repeat("\n", tc.entries), tc.path); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}
