package adminapi

// grandfather_trial and reverse_grandfather (spec 005 section C). Everyone on the free plan without a provider
// subscription gets one more 14 day trial counted from T0, the day the action first ran for real. T0 is stored once
// (billing_state.grandfather_t0), so a re-run changes nothing, and the window closes 14 days after T0.
// The change of every parent is backed up in migration_backup under the bulk id, so it can be reversed.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
	"github.com/Perrin-Nj/numerix-api/internal/httpapi"
	"github.com/google/uuid"
)

const t0Key = "grandfather_t0"

// maskEmail keeps the first letter and the domain: a***@example.com.
func maskEmail(e string) string {
	at := strings.LastIndex(e, "@")
	if at < 1 {
		return "***"
	}
	return e[:1] + "***" + e[at:]
}

// grandfatherT0 returns the stored T0 (zero time when never set).
func (a *API) grandfatherT0(ctx context.Context) (time.Time, error) {
	var v string
	err := a.db.R.QueryRowContext(ctx, `SELECT value FROM billing_state WHERE key = ?`, t0Key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, v)
}

func (a *API) grandfather(w http.ResponseWriter, r *http.Request, in bulkBody) {
	ctx, who := r.Context(), actor(r)
	now := a.now().UTC()
	t0, err := a.grandfatherT0(ctx)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	reverse := in.Action == "reverse_grandfather"
	trialDays := appconfig.Get[appconfig.Platform](ctx, a.cfg, appconfig.NSPlatform).TrialDays
	if trialDays <= 0 {
		trialDays = 14
	}
	if !reverse {
		if t0.IsZero() {
			t0 = now
			if !in.DryRun { // stored once, before any parent changes
				if err := a.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
					_, e := tx.Exec(`INSERT OR IGNORE INTO billing_state (key, value) VALUES (?, ?)`, t0Key, t0.Format(time.RFC3339))
					return e
				}); err != nil {
					a.fail(w, r, err)
					return
				}
				if t0, err = a.grandfatherT0(ctx); err != nil {
					a.fail(w, r, err)
					return
				}
			}
		}
		if !now.Before(t0.Add(time.Duration(trialDays) * day)) {
			a.fail(w, r, httpapi.NewError(http.StatusConflict, "window_closed", "The grandfather window ended; it cannot run again."))
			return
		}
	}
	target := t0.Add(time.Duration(trialDays) * day).UTC()
	bulkID := in.BulkID // reverse reuses the bulk id of the run it undoes; a new run gets its own
	if !reverse {
		bulkID = uuid.NewString()
	}
	cands, err := a.grandfatherCandidates(ctx, in, reverse, bulkID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	results, counts := []bulkResult{}, map[string]int{"ok": 0, "skipped": 0, "failed": 0}
	for _, c := range cands {
		res := bulkResult{ParentID: c.ParentID, Email: maskEmail(c.Email), Status: "ok", OldStatus: c.Status, OldTrialEnd: c.TrialEnd}
		err := a.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			var e error
			if reverse {
				e = a.reverseOne(tx, c, who, bulkID, now, &res)
			} else {
				e = a.grandfatherOne(tx, c, who, bulkID, target, &res)
			}
			if e == nil && in.DryRun {
				return errDryRun
			}
			return e
		})
		var skip errSkip
		switch {
		case err == nil || errors.Is(err, errDryRun):
		case errors.As(err, &skip):
			res.Status, res.Reason = "skipped", string(skip)
		default:
			a.log.Error("grandfather", "bulk", bulkID, "parent", c.ParentID, "err", err)
			res.Status, res.Reason = "failed", "error"
		}
		counts[res.Status]++
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulk_id": bulkID, "action": in.Action, "dry_run": in.DryRun,
		"t0": t0.Format(time.RFC3339), "trial_ends_at": target.Format(tsLayout), "counts": counts, "results": results})
}

type gfCand struct{ ParentID, Email, SubID, Status, TrialEnd, JSON string }

// grandfatherCandidates lists the rows in scope: free plan, no provider subscription, status trial, expired or unpaid,
// parent neither deleted nor blocked. Reverse lists the backup rows of bulk_id that were not reversed yet.
func (a *API) grandfatherCandidates(ctx context.Context, in bulkBody, reverse bool, bulkID string) ([]gfCand, error) {
	q := `SELECT s.parent_id, p.email, s.id, s.status, COALESCE(s.trial_ends_at,''), s.json FROM subscriptions s
	      JOIN parents p ON p.id = s.parent_id WHERE p.deleted_at IS NULL AND p.blocked_at IS NULL
	      AND s.status IN ('trial','expired','unpaid') AND COALESCE(s.provider_ref,'') = '' AND COALESCE(s.plan_id,'free') = 'free'`
	args := []any{}
	if reverse {
		q = `SELECT s.parent_id, p.email, s.id, s.status, COALESCE(s.trial_ends_at,''), s.json FROM migration_backup b
		     JOIN subscriptions s ON s.parent_id = b.parent_id JOIN parents p ON p.id = b.parent_id
		     WHERE b.bulk_id = ? AND b.reversed_at IS NULL`
		args = append(args, bulkID)
	}
	if len(in.ParentIDs) > 0 {
		q += ` AND s.parent_id IN (?` + strings.Repeat(",?", len(in.ParentIDs)-1) + `)`
		for _, id := range in.ParentIDs {
			args = append(args, id)
		}
	}
	rows, err := a.db.R.QueryContext(ctx, q+` ORDER BY s.parent_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gfCand
	for rows.Next() {
		var c gfCand
		if err := rows.Scan(&c.ParentID, &c.Email, &c.SubID, &c.Status, &c.TrialEnd, &c.JSON); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (a *API) grandfatherOne(tx *sql.Tx, c gfCand, who, bulkID string, target time.Time, res *bulkResult) error {
	cur, _ := time.Parse(time.RFC3339, c.TrialEnd)
	if c.Status == "trial" && !cur.Before(target) {
		return errSkip("already_covered") // never shortens a trial, and a re-run finds nothing to do
	}
	next := target
	if cur.After(next) {
		next = cur
	}
	ns := next.Format(tsLayout)
	if _, err := tx.Exec(`INSERT INTO migration_backup (parent_id, old_status, old_trial_end, old_json, bulk_id, new_trial_end) VALUES (?,?,NULLIF(?,''),?,?,?)`,
		c.ParentID, c.Status, c.TrialEnd, c.JSON, bulkID, ns); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE subscriptions SET status = 'trial', trial_ends_at = ?, updated_at = ? WHERE id = ?`, ns, a.stamp(), c.SubID); err != nil {
		return err
	}
	res.NewTrialEnd = ns
	return a.writeAudit(tx, who, "parent.grandfather_trial", "parent", c.ParentID, "bulk "+bulkID+": "+c.Status+" "+c.TrialEnd+" -> trial "+ns)
}

func (a *API) reverseOne(tx *sql.Tx, c gfCand, who, bulkID string, now time.Time, res *bulkResult) error {
	var oldStatus, oldEnd, oldJSON, newEnd string
	if err := tx.QueryRow(`SELECT old_status, COALESCE(old_trial_end,''), old_json, COALESCE(new_trial_end,'') FROM migration_backup WHERE bulk_id = ? AND parent_id = ?`,
		bulkID, c.ParentID).Scan(&oldStatus, &oldEnd, &oldJSON, &newEnd); err != nil {
		return err
	}
	if c.Status != "trial" || c.TrialEnd != newEnd { // the parent paid or was changed since: leave it
		return errSkip("changed_since")
	}
	if _, err := tx.Exec(`UPDATE subscriptions SET status = ?, trial_ends_at = NULLIF(?,''), json = ?, updated_at = ? WHERE id = ?`,
		oldStatus, oldEnd, oldJSON, a.stamp(), c.SubID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE migration_backup SET reversed_at = ? WHERE bulk_id = ? AND parent_id = ?`, now.Format(tsLayout), bulkID, c.ParentID); err != nil {
		return err
	}
	res.NewTrialEnd = oldEnd
	return a.writeAudit(tx, who, "parent.grandfather_reverse", "parent", c.ParentID, "bulk "+bulkID+": trial "+newEnd+" -> "+oldStatus+" "+oldEnd)
}
