package runnerapi

import "testing"

func TestCompareVersion(t *testing.T) {
	for _, c := range []struct {
		runner, expected string
		want             VersionStatus
	}{
		{"1.11.0", "1.11.0", VersionCurrent},
		{"v1.11.0", "1.11.0", VersionCurrent},
		{" 1.11.0 ", "v1.11.0", VersionCurrent},
		{"1.10.0", "1.11.0", VersionOutdated},
		{"1.12.0", "1.11.0", VersionNewer},
		{"1.11.0-rc.1", "1.11.0", VersionOutdated},
		{"1.11.0-rc.2", "1.11.0-rc.10", VersionOutdated},
		{"1.11.0-alpha", "1.11.0-beta", VersionOutdated},
		{"1.11.0+abc", "1.11.0", VersionCurrent},
		{"", "1.11.0", VersionUnknown},
		{"dev", "1.11.0", VersionUnknown},
		{"1.x", "1.11.0", VersionUnknown},
		{"1.11.0", "", VersionUnknown},
		{"1.11.0", "dev", VersionUnknown},
		{"1.11.0", "1.x", VersionUnknown},
	} {
		if got := CompareVersion(c.runner, c.expected); got != c.want {
			t.Errorf("CompareVersion(%q, %q) = %s, want %s", c.runner, c.expected, got, c.want)
		}
	}
}
