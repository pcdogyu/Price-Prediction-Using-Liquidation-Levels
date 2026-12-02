package domain

import "testing"

func TestAlertWatchScopeLabel(t *testing.T) {
	checks := []struct {
		scope    string
		fallback int
		want     string
	}{
		{scope: "top10", fallback: 50, want: "前 10"},
		{scope: "all", fallback: 50, want: "不限排名"},
		{fallback: 0, want: "前 50"},
	}
	for _, check := range checks {
		if got := AlertWatchScopeLabel(check.scope, check.fallback); got != check.want {
			t.Errorf("scope %q label=%q, want %q", check.scope, got, check.want)
		}
	}
}
