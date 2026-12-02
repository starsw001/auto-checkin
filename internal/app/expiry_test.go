package app

import (
	"testing"
	"time"
)

func TestExpiryForGrant(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	grant := time.Date(2026, 11, 25, 9, 30, 0, 0, loc)

	cases := []struct {
		name string
		rule ExpiryRule
		want string
	}{
		{"days30", ExpiryRule{Mode: "days", Days: 30}, "2026-12-25 09:30"},
		{"hours24", ExpiryRule{Mode: "hours", Hours: 24}, "2026-11-26 09:30"},
		{"end_of_day", ExpiryRule{Mode: "end_of_day"}, "2026-11-25 23:59"},
		{"calendar_month", ExpiryRule{Mode: "calendar_month"}, "2026-11-30 23:59"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := expiryForGrant(tc.rule, grant).Format("2006-01-02 15:04")
			if got != tc.want {
				t.Fatalf("expiryForGrant = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCountdownText(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{50 * time.Hour, "剩 2 天 2 小时"},
		{24 * time.Hour, "剩 1 天"},
		{5*time.Hour + 30*time.Minute, "剩 5 小时 30 分"},
		{10 * time.Minute, "剩 10 分钟"},
	}
	for _, tc := range cases {
		if got := countdownText(tc.d); got != tc.want {
			t.Errorf("countdownText(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestExpiryPhasesByGrantDate(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	rule := ExpiryRule{Mode: "days", Days: 30, Phases: []ExpiryPhase{
		{Days: 30},
		{EffectiveFrom: "2026-12-01", Days: 7},
	}}
	before := time.Date(2026, 11, 25, 9, 0, 0, 0, loc)
	after := time.Date(2026, 12, 5, 9, 0, 0, 0, loc)
	if got := expiryForGrant(rule, before).Format("2006-01-02"); got != "2026-12-25" {
		t.Fatalf("before phase = %s", got)
	}
	if got := expiryForGrant(rule, after).Format("2006-01-02"); got != "2026-12-12" {
		t.Fatalf("after phase = %s", got)
	}
}

func TestDefaultRulesCoverEveryAdapter(t *testing.T) {
	for name := range defaultExpiryRules {
		rule := defaultExpiryRules[name]
		switch rule.Mode {
		case "days", "hours", "end_of_day", "calendar_month", "permanent", "unknown":
		default:
			t.Errorf("%s: unsupported mode %q", name, rule.Mode)
		}
		if rule.Mode == "days" && rule.Days <= 0 {
			t.Errorf("%s: days must be positive", name)
		}
		if rule.Mode == "hours" && rule.Hours <= 0 {
			t.Errorf("%s: hours must be positive", name)
		}
	}
}
