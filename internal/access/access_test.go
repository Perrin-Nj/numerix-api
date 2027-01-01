package access

import (
	"testing"
	"time"
)

func TestEffective(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, c := range []struct {
		name   string
		s      Sub
		status string
		can    bool
	}{
		{"trial running", Sub{Status: "trial", TrialEnds: &future}, "trial", true},
		{"trial over", Sub{Status: "trial", TrialEnds: &past}, "expired", false},
		{"trial no end", Sub{Status: "trial"}, "expired", false},
		{"active no end", Sub{Status: "active"}, "active", true},
		{"active over", Sub{Status: "active", PeriodEnd: &past}, "expired", false},
		{"canceled future", Sub{Status: "canceled", PeriodEnd: &future}, "canceled", true},
		{"canceled over", Sub{Status: "canceled", PeriodEnd: &past}, "canceled", false},
		{"unpaid", Sub{Status: "unpaid"}, "unpaid", false},
		{"free open ended", Sub{Status: "expired", FreeAccess: true}, "expired", true},
		{"free ended", Sub{Status: "expired", FreeAccess: true, FreeUntil: &past}, "expired", false},
	} {
		if r := Effective(c.s, now); r.Status != c.status || r.CanPlay != c.can {
			t.Errorf("%s: got %+v", c.name, r)
		}
	}
}
