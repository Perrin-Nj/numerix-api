package adminapi

// POST /admin/v1/parents/bulk-subscription: extend, free or end free access for many parents in one call.
// Each parent runs in its own transaction, so one failure never rolls back the others. Rules are the single parent
// ones: extend follows PATCH subscription.extend_days (from the later of now and the current end, status active),
// free and end_free follow PUT and DELETE /parents/{id}/free-access (open ended grant, audit action parent.free_access).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Perrin-Nj/numerix-api/internal/httpapi"
	"github.com/google/uuid"
)

const maxBulkParents = 200

type bulkBody struct {
	ParentIDs []string `json:"parent_ids"`
	Action    string   `json:"action"`
	Days      *int     `json:"days"`
	Note      string   `json:"note"`
	DryRun    bool     `json:"dry_run"` // run every step, then roll back: a preview with the real outcomes
	BulkID    string   `json:"bulk_id"` // reverse_grandfather: the run to undo
	// KeepReasons (end_free): free access grants whose reason is listed are kept.
	KeepReasons []string `json:"keep_reasons"`
	// ForceBlock (end_free): end the grant even when the parent then has no access at all.
	ForceBlock bool `json:"force_block"`
}

type bulkResult struct {
	ParentID    string  `json:"parent_id"`
	Status      string  `json:"status"` // ok, skipped, failed
	Reason      string  `json:"reason,omitempty"`
	AccessUntil *string `json:"access_until"`
	// grandfather preview and result (ids and emails masked)
	Email       string `json:"email,omitempty"`
	OldStatus   string `json:"old_status,omitempty"`
	OldTrialEnd string `json:"old_trial_end,omitempty"`
	NewTrialEnd string `json:"new_trial_end,omitempty"`
}

// errSkip marks a parent that is left as it is, with the reason shown to the admin.
type errSkip string

func (e errSkip) Error() string { return string(e) }

func (b *bulkBody) validate() error {
	gf := b.Action == "grandfather_trial" || b.Action == "reverse_grandfather"
	if gf && len(b.ParentIDs) == 0 { // whole scope; the server lists the parents
		if b.Action == "reverse_grandfather" {
			if _, err := uuid.Parse(b.BulkID); err != nil {
				return bad("bulk_id must be the UUID of the run to reverse")
			}
		}
		return nil
	}
	if len(b.ParentIDs) < 1 || len(b.ParentIDs) > maxBulkParents {
		return bad("parent_ids must hold 1 to 200 ids")
	}
	for i, id := range b.ParentIDs {
		if _, err := uuid.Parse(id); err != nil {
			return bad("parent_ids must be UUIDs")
		}
		b.ParentIDs[i] = strings.ToLower(id)
	}
	if len([]rune(b.Note)) > 200 {
		return bad("note must be at most 200 characters")
	}
	switch b.Action {
	case "extend":
		if b.Days == nil || *b.Days < 1 || *b.Days > 3650 {
			return bad("days must be 1 to 3650")
		}
	case "grandfather_trial", "reverse_grandfather":
		if b.Action == "reverse_grandfather" {
			if _, err := uuid.Parse(b.BulkID); err != nil {
				return bad("bulk_id must be the UUID of the run to reverse")
			}
		}
		fallthrough
	case "free", "end_free":
		if b.Days != nil {
			return bad("days is only for extend")
		}
	default:
		return bad("action must be extend, free, end_free, grandfather_trial or reverse_grandfather")
	}
	return nil
}

func (a *API) bulkSubscription(w http.ResponseWriter, r *http.Request) {
	var in bulkBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		a.fail(w, r, bad("body must be {parent_ids, action, days, note}"))
		return
	}
	if err := in.validate(); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Action == "grandfather_trial" || in.Action == "reverse_grandfather" {
		a.grandfather(w, r, in)
		return
	}
	bulkID, who := uuid.NewString(), actor(r)
	seen := map[string]bool{}
	results := []bulkResult{}
	counts := map[string]int{"ok": 0, "skipped": 0, "failed": 0}
	for _, id := range in.ParentIDs {
		if seen[id] { // duplicates run once
			continue
		}
		seen[id] = true
		res := bulkResult{ParentID: id, Status: "ok"}
		err := a.db.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
			var blocked bool
			if e := tx.QueryRow(`SELECT blocked_at IS NOT NULL FROM parents WHERE id = ? AND deleted_at IS NULL`, id).Scan(&blocked); errors.Is(e, sql.ErrNoRows) {
				return httpapi.ErrNotFound
			} else if e != nil {
				return e
			}
			if blocked {
				return errSkip("blocked")
			}
			if e := a.bulkOne(r.Context(), tx, in, who, bulkID, &res); e != nil {
				return e
			}
			if in.DryRun {
				return errDryRun
			}
			return nil
		})
		var skip errSkip
		switch {
		case err == nil || errors.Is(err, errDryRun):
		case errors.As(err, &skip):
			res.Status, res.Reason = "skipped", string(skip)
		case errors.Is(err, httpapi.ErrNotFound):
			res.Status, res.Reason = "failed", "not_found"
		default:
			a.log.Error("bulk subscription", "bulk", bulkID, "parent", id, "err", err)
			res.Status, res.Reason = "failed", "error"
		}
		counts[res.Status]++
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulk_id": bulkID, "action": in.Action, "dry_run": in.DryRun, "counts": counts, "results": results})
}

// bulkOne applies the action to one parent inside tx and fills res.AccessUntil.
func (a *API) bulkOne(ctx context.Context, tx *sql.Tx, in bulkBody, who, bulkID string, res *bulkResult) error {
	subs, err := loadSubs(ctx, tx, res.ParentID)
	if err != nil {
		return err
	}
	s, exists := subs[res.ParentID]
	switch in.Action {
	case "extend":
		return a.bulkExtend(tx, s, exists, *in.Days, who, bulkID, res)
	case "free":
		if fa, ok := s.Extra["free_access"].(map[string]any); ok && fa["until"] == nil {
			return errSkip("already_free")
		}
		reason := strings.TrimSpace(in.Note)
		if reason == "" {
			reason = "Bulk free access"
		}
		return a.applyFreeAccess(tx, who, bulkID, res.ParentID, func(old *freeAccess) (*freeAccess, string) {
			fa := &freeAccess{GrantedBy: who, GrantedAt: a.stamp(), Reason: reason}
			return fa, describe(old) + " -> " + describe(fa)
		})
	default: // end_free
		fa, ok := s.Extra["free_access"].(map[string]any)
		if !ok {
			return errSkip("not_free")
		}
		if reason, _ := fa["reason"].(string); slices.Contains(in.KeepReasons, reason) {
			return errSkip("kept_by_reason")
		}
		if !in.ForceBlock { // never leave a parent instantly blocked: without the grant, is there any access?
			bare := s
			bare.Extra = nil
			if !effective(bare, a.now()).CanPlay {
				return errSkip("would_block")
			}
		}
		if err := a.applyFreeAccess(tx, who, bulkID, res.ParentID, func(old *freeAccess) (*freeAccess, string) {
			return nil, describe(old) + " -> none"
		}); err != nil {
			return err
		}
		s.Extra = nil
		if e := effective(s, a.now()); e.RenewsAt != "" || e.TrialEndsAt != "" {
			end := e.RenewsAt + e.TrialEndsAt
			res.AccessUntil = &end
		}
		return nil
	}
}

func (a *API) bulkExtend(tx *sql.Tx, s subRow, exists bool, days int, who, bulkID string, res *bulkResult) error {
	if !exists {
		s = subRow{ID: uuid.NewString(), Plan: "free", Status: "expired", Extra: map[string]any{}}
	}
	if s.Extra == nil {
		s.Extra = map[string]any{}
	}
	now := a.now().UTC()
	base := now
	for _, end := range []string{s.PeriodEnd, s.TrialEnds} { // the current end is the later of the two
		if t, err := time.Parse(time.RFC3339, end); err == nil && t.After(base) {
			base = t
		}
	}
	old := s.PeriodEnd
	s.PeriodEnd = base.Add(time.Duration(days) * day).Format(tsLayout)
	if s.Plan == "free" {
		s.Plan = "family_monthly"
	}
	s.Status, s.Extra["marked_by_admin"] = "active", true
	extra, _ := json.Marshal(s.Extra)
	var err error
	if !exists {
		_, err = tx.Exec(`INSERT INTO subscriptions (id, parent_id, plan_id, status, trial_ends_at, current_period_end, json) VALUES (?,?,?,?,NULLIF(?,''),NULLIF(?,''),?)`,
			s.ID, res.ParentID, s.Plan, s.Status, s.TrialEnds, s.PeriodEnd, string(extra))
	} else {
		_, err = tx.Exec(`UPDATE subscriptions SET plan_id = ?, status = ?, trial_ends_at = NULLIF(?,''), current_period_end = NULLIF(?,''), json = ?, updated_at = ? WHERE id = ?`,
			s.Plan, s.Status, s.TrialEnds, s.PeriodEnd, string(extra), a.stamp(), s.ID)
	}
	if err != nil {
		return err
	}
	res.AccessUntil = &s.PeriodEnd
	return a.writeAudit(tx, who, "parent.bulk_extend", "parent", res.ParentID, "bulk "+bulkID+": extend "+strconv.Itoa(days)+"d, "+old+" -> "+s.PeriodEnd)
}
