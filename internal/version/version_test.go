package version

import (
	"regexp"
	"testing"
)

func TestDisplay(t *testing.T) {
	for _, tc := range []struct{ channel, commit, vcs, want string }{
		{"", "0123456789abcdef", "", "v1.2.3"},
		{"dev", "0123456789abcdef", "", "v1.2.3 · dev 0123456"},
		{"dev", "unknown", "fedcba9876543210", "v1.2.3 · dev fedcba9"},
		{"dev", "unknown", "", "v1.2.3 · dev"},
	} {
		if got := display("v1.2.3", tc.channel, tc.commit, tc.vcs); got != tc.want {
			t.Errorf("display(%q,%q,%q) = %q, want %q", tc.channel, tc.commit, tc.vcs, got, tc.want)
		}
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(Number()) {
		t.Errorf("VERSION must hold X.Y.Z, got %q", Number())
	}
}
