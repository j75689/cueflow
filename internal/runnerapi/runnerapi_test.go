package runnerapi

import (
	"encoding/json"
	"strings"
	"testing"
)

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

// pending is the server's to set: a runner reporting it would ask itself to update again.
func TestReportableUpdateState(t *testing.T) {
	for _, s := range []string{UpdateDownloading, UpdateDraining, UpdateRestarting, UpdateUpdated, UpdateRolledBack,
		UpdateRefused, UpdateFailed, UpdateImageUpdateNeeded} {
		if !ReportableUpdateState(s) {
			t.Errorf("%q should be reportable", s)
		}
	}
	for _, s := range []string{UpdatePending, "", "done", "Updated"} {
		if ReportableUpdateState(s) {
			t.Errorf("%q must not be reportable", s)
		}
	}
}

// Permanent is left out unless set, so a completion looks as it did to a server from before the field,
// and a runner from before it reads as not permanent: retried.
func TestCompleteRequestPermanent(t *testing.T) {
	raw, _ := json.Marshal(CompleteRequest{Error: "agent process exited"})
	if strings.Contains(string(raw), "permanent") {
		t.Fatalf("a transient failure sends %s", raw)
	}
	raw, _ = json.Marshal(CompleteRequest{Error: "select effort: ...", Permanent: true})
	if !strings.Contains(string(raw), `"permanent":true`) {
		t.Fatalf("a permanent failure sends %s", raw)
	}
	var old CompleteRequest
	if err := json.Unmarshal([]byte(`{"stop_reason":"","error":"select effort: ..."}`), &old); err != nil || old.Permanent {
		t.Fatalf("an old runner's report: %+v, %v", old, err)
	}
}
