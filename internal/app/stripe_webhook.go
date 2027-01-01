package app

// POST /webhooks/stripe (not part of the public OpenAPI contract: it is mounted in cmd/api, only when Stripe is configured).
// Order of work: verify the signature on the raw body, then one write transaction that inserts the event id first
// (a replay hits the primary key and does nothing), applies the change, and marks the event processed. A failure
// rolls the whole transaction back, answers 5xx, and Stripe retries.

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// stripeHandled lists the event types this server acts on (or logs). payment_events keeps one row per such event;
// purge old rows by received_at when the table is large (they are only needed for replay protection, Stripe retries for 3 days).
var stripeHandled = map[string]bool{"checkout.session.completed": true, "invoice.paid": true, "invoice.payment_failed": true,
	"customer.subscription.updated": true, "customer.subscription.deleted": true, "charge.refunded": true,
	"charge.dispute.created": true, "charge.dispute.closed": true}

const stripeTolerance = 5 * time.Minute

// stripeVerify checks a Stripe-Signature header ("t=...,v1=...") against the raw body.
func stripeVerify(secret, header string, body []byte, now time.Time) bool {
	var ts int64
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		switch {
		case ok && k == "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case ok && k == "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return false
	}
	if d := now.Sub(time.Unix(ts, 0)); d > stripeTolerance || d < -stripeTolerance {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10) + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, s := range sigs {
		if got, err := hex.DecodeString(s); err == nil && hmac.Equal(got, want) {
			return true
		}
	}
	return false
}

// StripeWebhook returns the handler. The caller mounts it only when config.Stripe.Enabled.
func (s *Server) StripeWebhook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !stripeVerify(s.Config.Stripe.WebhookSecret, r.Header.Get("Stripe-Signature"), body, s.plNow()) {
			http.Error(w, "bad signature", http.StatusBadRequest)
			return
		}
		var ev struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Created int64  `json:"created"`
			Data    struct {
				Object map[string]any `json:"object"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &ev) != nil || ev.ID == "" || ev.Type == "" {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
		if !stripeHandled[ev.Type] { // other types are acknowledged but not stored, so the table only grows with billing events
			w.WriteHeader(http.StatusOK)
			return
		}
		err = s.Store.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
			res, e := tx.Exec(`INSERT OR IGNORE INTO payment_events (event_id, type, received_at) VALUES (?,?,?)`, ev.ID, ev.Type, plTS(s.plNow()))
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil // replay: already processed, no work
			}
			if e := s.stripeApply(tx, ev.Type, ev.Created, ev.Data.Object); e != nil {
				return e
			}
			_, e = tx.Exec(`UPDATE payment_events SET processed_at = ? WHERE event_id = ?`, plTS(s.plNow()), ev.ID)
			return e
		})
		if err != nil {
			s.Log.Error("stripe webhook failed", "event", ev.ID, "type", ev.Type, "err", err)
			http.Error(w, "processing failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

// jget walks nested maps and slices of a decoded JSON document (nil when a step is missing).
func jget(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

func jstr(v any, path ...any) string { s, _ := jget(v, path...).(string); return s }
func jnum(v any, path ...any) int64  { f, _ := jget(v, path...).(float64); return int64(f) }

// stripeParent finds our parent for an event object: our metadata first, then the subscription, then the customer.
func stripeParent(tx *sql.Tx, obj map[string]any) (string, error) {
	sub := jstr(obj, "subscription")
	if sub == "" {
		sub = jstr(obj, "parent", "subscription_details", "subscription")
	}
	if sub == "" && jstr(obj, "object") == "subscription" {
		sub = jstr(obj, "id")
	}
	for _, id := range []string{jstr(obj, "metadata", "parent_id"), jstr(obj, "parent", "subscription_details", "metadata", "parent_id"),
		jstr(obj, "subscription_details", "metadata", "parent_id"), jstr(obj, "lines", "data", 0, "metadata", "parent_id"), jstr(obj, "client_reference_id")} {
		if id == "" {
			continue
		}
		var n int
		if tx.QueryRow(`SELECT COUNT(*) FROM parents WHERE id = ? AND deleted_at IS NULL`, id).Scan(&n) == nil && n == 1 {
			return id, nil
		}
	}
	var pid string
	for _, q := range [][2]string{{`SELECT parent_id FROM subscriptions WHERE provider_ref = ?`, sub}, {`SELECT parent_id FROM subscriptions WHERE stripe_customer_id = ?`, jstr(obj, "customer")}} {
		if q[1] == "" {
			continue
		}
		if err := tx.QueryRow(q[0], q[1]).Scan(&pid); err == nil {
			return pid, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	return "", sql.ErrNoRows
}

// stripePeriodEnd reads the paid period end the provider states (invoice line, or subscription, old or new API shape).
func stripePeriodEnd(obj map[string]any) int64 {
	var best int64
	for i := 0; ; i++ {
		l := jget(obj, "lines", "data", i)
		if l == nil {
			break
		}
		best = max(best, jnum(l, "period", "end"))
	}
	for i := 0; ; i++ {
		it := jget(obj, "items", "data", i)
		if it == nil {
			break
		}
		best = max(best, jnum(it, "current_period_end"))
	}
	return max(best, jnum(obj, "current_period_end"))
}

func (s *Server) stripeApply(tx *sql.Tx, typ string, created int64, obj map[string]any) error {
	switch typ {
	case "charge.refunded", "charge.dispute.created", "charge.dispute.closed":
		s.Log.Warn("stripe money event needs owner review", "type", typ, "charge", jstr(obj, "id")) // policy is an owner decision; access is not changed
		return nil
	case "checkout.session.completed", "invoice.paid", "invoice.payment_failed", "customer.subscription.updated", "customer.subscription.deleted":
	default:
		return nil // not ours
	}
	pid, err := stripeParent(tx, obj)
	if errors.Is(err, sql.ErrNoRows) { // the checkout event may come after an invoice: answer 5xx so Stripe retries (it does for days), but drop events older than 15 minutes as noise of other products
		if s.plNow().Sub(time.Unix(created, 0)) < 15*time.Minute {
			return errors.New("parent not known yet")
		}
		s.Log.Warn("stripe event for unknown parent dropped", "type", typ)
		return nil
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO subscriptions (id, parent_id, plan_id, status) VALUES (?, ?, 'free', 'expired')`, uuid.NewString(), pid); err != nil {
		return err
	}
	var id, status, plan, raw string
	var end, canceled, ref, cust, trialEnd sql.NullString
	if err := tx.QueryRow(`SELECT id, status, COALESCE(plan_id,'free'), current_period_end, canceled_at, provider_ref, stripe_customer_id, json, trial_ends_at FROM subscriptions WHERE parent_id = ?`, pid).
		Scan(&id, &status, &plan, &end, &canceled, &ref, &cust, &raw, &trialEnd); err != nil {
		return err
	}
	extra := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &extra)
	last, _ := extra["stripe_last_event_at"].(float64)
	// A late event never downgrades. invoice.paid is different: money received is never stale, it only raises the end date.
	if int64(last) > created && typ != "invoice.paid" {
		return nil
	}
	extra["stripe_last_event_at"] = max(int64(last), created)
	now := plTS(s.plNow())
	if c := jstr(obj, "customer"); c != "" {
		cust = sql.NullString{String: c, Valid: true}
	}
	sub := jstr(obj, "subscription")
	if sub == "" {
		sub = jstr(obj, "parent", "subscription_details", "subscription")
	}
	if sub == "" && jstr(obj, "object") == "subscription" {
		sub = jstr(obj, "id")
	}
	if sub != "" {
		ref = sql.NullString{String: sub, Valid: true}
	}
	setEnd := func() {
		if e := stripePeriodEnd(obj); e > 0 {
			end = sql.NullString{String: plTS(time.Unix(e, 0)), Valid: true}
		}
	}
	switch typ {
	case "invoice.paid":
		old := end
		setEnd()
		if !end.Valid {
			return errors.New("invoice.paid without a period end")
		}
		if old.Valid && old.String > end.String { // only ever raise the paid end (stored strings sort as times)
			end = old
		}
		for i := 0; jget(obj, "lines", "data", i) != nil; i++ {
			if p := stripePlanFor(s.Config.Stripe, jstr(obj, "lines", "data", i, "price", "id")); p != "" {
				plan = p
			} else if p := stripePlanFor(s.Config.Stripe, jstr(obj, "lines", "data", i, "pricing", "price_details", "price")); p != "" {
				plan = p
			}
		}
		if plan == "free" {
			plan = "family_monthly" // paid invoice with an unmapped price: still a paid family plan
		}
		status, canceled = "active", sql.NullString{}
		delete(extra, "payment_failed_at")
	case "invoice.payment_failed":
		extra["payment_failed_at"] = now // access continues to the period end while Stripe retries
	case "customer.subscription.updated":
		setEnd()
		switch {
		case jstr(obj, "status") == "canceled":
			status = "canceled"
		case jstr(obj, "status") == "unpaid":
			status = "unpaid"
		case obj["cancel_at_period_end"] == true:
			status, canceled = "canceled", sql.NullString{String: now, Valid: true}
		case status == "canceled" || status == "unpaid" || status == "expired":
			if st := jstr(obj, "status"); st == "active" || st == "trialing" {
				status, canceled = "active", sql.NullString{}
			}
		}
	case "customer.subscription.deleted":
		status, canceled = "canceled", sql.NullString{String: now, Valid: true} // access runs to the period end already stored
	}
	if !end.Valid && status == "canceled" && trialEnd.Valid { // a trial with no paid period keeps the access it has left
		end = trialEnd
	}
	ex, _ := json.Marshal(extra)
	_, err = tx.Exec(`UPDATE subscriptions SET status = ?, plan_id = ?, current_period_end = ?, canceled_at = ?, provider_ref = ?,
		stripe_customer_id = ?, json = ?, updated_at = ? WHERE id = ?`, status, plan, end, canceled, ref, cust, string(ex), now, id)
	return err
}
