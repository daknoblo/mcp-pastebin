package version

import "testing"

func TestDisplay(t *testing.T) {
	for _, tc := range []struct{ version, commit, vcs, want string }{
		{"1.2.3", "0123456789abcdef", "", "v1.2.3"},
		{"v1.2.3", "unknown", "", "v1.2.3"},
		{"latest", "0123456789abcdef", "", "latest · 0123456"},
		{"dev", "unknown", "fedcba9876543210", "dev · fedcba9"},
		{"dev", "unknown", "", "dev"},
	} {
		if got := display(tc.version, tc.commit, tc.vcs); got != tc.want {
			t.Errorf("display(%q,%q,%q) = %q, want %q", tc.version, tc.commit, tc.vcs, got, tc.want)
		}
	}
}
