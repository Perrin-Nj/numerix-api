// Package access holds the one rule that says whether a parent's subscription opens play right now.
// The game gate, the parent/child view and the admin view all call Effective with the same injected clock,
// so the three can never disagree.
package access

import "time"

// Sub is the part of a stored subscription the rule needs. Nil times mean "not set".
type Sub struct {
	Status               string // trial, active, canceled, unpaid, expired
	TrialEnds, PeriodEnd *time.Time
	FreeAccess           bool       // an admin grant exists
	FreeUntil            *time.Time // nil with FreeAccess = no end date
	// OpenEnded: an admin marked this active row (no provider), so an unset period end means "until the admin ends it".
	// PeriodBad: the stored end date exists but cannot be read. An active row with no readable end plays only when
	// OpenEnded and not PeriodBad; everything else fails closed.
	OpenEnded, PeriodBad bool
}

// Result is the answer. Status is the real status (a trial or period that ended reads "expired"),
// End the real end date before any grant, FreeOn tells a grant is opening play now.
type Result struct {
	Status  string
	CanPlay bool
	End     *time.Time
	FreeOn  bool
}

// Effective applies the rule at now. It never reads the clock itself.
func Effective(s Sub, now time.Time) Result {
	r := Result{Status: s.Status}
	switch s.Status {
	case "trial":
		r.End = s.TrialEnds
		r.CanPlay = r.End != nil && r.End.After(now)
		if !r.CanPlay {
			r.Status = "expired"
		}
	case "active":
		r.End = s.PeriodEnd
		r.CanPlay = r.End != nil && r.End.After(now) || r.End == nil && s.OpenEnded && !s.PeriodBad
		if !r.CanPlay {
			r.Status = "expired"
		}
	case "canceled":
		r.End = s.PeriodEnd
		r.CanPlay = r.End != nil && r.End.After(now)
	}
	if s.FreeAccess && (s.FreeUntil == nil || s.FreeUntil.After(now)) {
		r.CanPlay, r.FreeOn = true, true
	}
	return r
}
