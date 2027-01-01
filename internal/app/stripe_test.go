package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Perrin-Nj/numerix-api/internal/config"
)

const whSecret = "whsec_local_fake_for_tests"

var stTest = config.Stripe{SecretKey: "sk_test_local_fake", WebhookSecret: whSecret, PriceMonthly: "price_m", PriceYearly: "price_y",
	SuccessURL: "https://web.test/ok", CancelURL: "https://web.test/no"}

func sign(secret string, ts int64, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(ts, 10) + "." + body))
	return "t=" + strconv.FormatInt(ts, 10) + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

type whEnv struct {
	f feedFixture
	h http.Handler
}

func newWH(t *testing.T) whEnv {
	f := newFeedFixture(t, true)
	f.s.Config.Stripe = stTest
	f.sql(t, `INSERT INTO subscriptions (id, parent_id, plan_id, status, trial_ends_at) VALUES ('s1','p-1','free','trial',?)`,
		time.Now().Add(24*time.Hour).UTC().Format(plTSLayout))
	return whEnv{f, f.s.StripeWebhook()}
}

func (e whEnv) send(t *testing.T, id, typ string, created int64, obj string) int {
	t.Helper()
	body := `{"id":"` + id + `","type":"` + typ + `","created":` + strconv.FormatInt(created, 10) + `,"data":{"object":` + obj + `}}`
	return e.raw(body, sign(whSecret, time.Now().Unix(), body))
}

func (e whEnv) raw(body, sig string) int {
	req := httptest.NewRequest("POST", "/webhooks/stripe", strings.NewReader(body))
	req.Header.Set("Stripe-Signature", sig)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code
}

func (e whEnv) row(t *testing.T) (status, plan, end, ref, cust string) {
	t.Helper()
	if err := e.f.s.Store.R.QueryRow(`SELECT status, plan_id, COALESCE(current_period_end,''), COALESCE(provider_ref,''), COALESCE(stripe_customer_id,'') FROM subscriptions WHERE parent_id='p-1'`).
		Scan(&status, &plan, &end, &ref, &cust); err != nil {
		t.Fatal(err)
	}
	return
}

func TestStripeSignature(t *testing.T) {
	now := time.Now()
	body := `{"a":1}`
	if !stripeVerify(whSecret, sign(whSecret, now.Unix(), body), []byte(body), now) {
		t.Fatal("good signature refused")
	}
	for name, h := range map[string]string{
		"wrong secret": sign("other", now.Unix(), body),
		"stale":        sign(whSecret, now.Add(-6*time.Minute).Unix(), body),
		"future":       sign(whSecret, now.Add(6*time.Minute).Unix(), body),
		"empty":        "",
		"no v1":        "t=" + strconv.FormatInt(now.Unix(), 10),
	} {
		if stripeVerify(whSecret, h, []byte(body), now) {
			t.Errorf("%s accepted", name)
		}
	}
	if stripeVerify(whSecret, sign(whSecret, now.Unix(), body), []byte(`{"a":2}`), now) {
		t.Error("tampered body accepted")
	}
}

func TestStripeWebhookLifecycle(t *testing.T) {
	e := newWH(t)
	t0 := time.Now().Unix()
	if c := e.raw(`{"id":"evt_x","type":"invoice.paid","created":1,"data":{"object":{}}}`, "t=1,v1=00"); c != 400 {
		t.Fatalf("bad signature = %d", c)
	}
	// 1 checkout completed: customer and subscription recorded, no access change
	if c := e.send(t, "evt_1", "checkout.session.completed", t0, `{"customer":"cus_1","subscription":"sub_1","metadata":{"parent_id":"p-1"},"client_reference_id":"p-1"}`); c != 200 {
		t.Fatalf("checkout = %d", c)
	}
	if st, _, _, ref, cust := e.row(t); st != "trial" || ref != "sub_1" || cust != "cus_1" {
		t.Fatalf("after checkout: %s %s %s", st, ref, cust)
	}
	// 2 invoice paid: period end comes from the provider, found by customer id
	pe := time.Now().Add(30 * 24 * time.Hour).Unix()
	inv := `{"customer":"cus_1","subscription":"sub_1","lines":{"data":[{"period":{"end":` + strconv.FormatInt(pe, 10) + `},"price":{"id":"price_y"}}]}}`
	if c := e.send(t, "evt_2", "invoice.paid", t0+1, inv); c != 200 {
		t.Fatalf("invoice.paid = %d", c)
	}
	st, plan, end, _, _ := e.row(t)
	if st != "active" || plan != "family_yearly" || end != plTS(time.Unix(pe, 0)) {
		t.Fatalf("after paid: %s %s %s", st, plan, end)
	}
	// 3 replay: 200, no work (tamper the row to prove nothing re-ran)
	e.f.sql(t, `UPDATE subscriptions SET plan_id='family_monthly' WHERE parent_id='p-1'`)
	if c := e.send(t, "evt_2", "invoice.paid", t0+1, inv); c != 200 {
		t.Fatalf("replay = %d", c)
	}
	if _, plan, _, _, _ := e.row(t); plan != "family_monthly" {
		t.Fatal("replay re-ran the handler")
	}
	// 4 payment failed during retries: access kept
	if c := e.send(t, "evt_3", "invoice.payment_failed", t0+2, `{"customer":"cus_1","subscription":"sub_1"}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, end2, _, _ := e.row(t); st != "active" || end2 != end {
		t.Fatalf("failed payment must keep access: %s %s", st, end2)
	}
	// 5 out of order: an older event arriving late is ignored
	if c := e.send(t, "evt_4", "customer.subscription.deleted", t0-100, `{"object":"subscription","id":"sub_1","customer":"cus_1"}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, _, _, _ := e.row(t); st != "active" {
		t.Fatalf("late old event applied: %s", st)
	}
	// 6 cancel at period end, then deleted: canceled, access until the stored end
	if c := e.send(t, "evt_5", "customer.subscription.updated", t0+3, `{"object":"subscription","id":"sub_1","customer":"cus_1","status":"active","cancel_at_period_end":true,"current_period_end":`+strconv.FormatInt(pe, 10)+`}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, end3, _, _ := e.row(t); st != "canceled" || end3 != end {
		t.Fatalf("updated: %s %s", st, end3)
	}
	if c := e.send(t, "evt_6", "customer.subscription.updated", t0+4, `{"object":"subscription","id":"sub_1","customer":"cus_1","status":"active","cancel_at_period_end":false,"current_period_end":`+strconv.FormatInt(pe, 10)+`}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, _, _, _ := e.row(t); st != "active" {
		t.Fatalf("resumed: %s", st)
	}
	if c := e.send(t, "evt_7", "customer.subscription.deleted", t0+5, `{"object":"subscription","id":"sub_1","customer":"cus_1"}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, end4, _, _ := e.row(t); st != "canceled" || end4 != end {
		t.Fatalf("deleted: %s %s", st, end4)
	}
	// 7 refund and dispute: logged, access unchanged
	if c := e.send(t, "evt_8", "charge.refunded", t0+6, `{"id":"ch_1"}`); c != 200 {
		t.Fatal(c)
	}
	if st, _, _, _, _ := e.row(t); st != "canceled" {
		t.Fatal("refund changed access")
	}
	var n int
	if err := e.f.s.Store.R.QueryRow(`SELECT COUNT(*) FROM payment_events WHERE processed_at IS NOT NULL`).Scan(&n); err != nil || n != 8 {
		t.Fatalf("processed events = %d %v", n, err)
	}
}

func TestStripeWebhookFailureIs5xxAndRetryable(t *testing.T) {
	e := newWH(t)
	now := time.Now().Unix()
	bad := `{"customer":"cus_9","subscription":"sub_9","metadata":{"parent_id":"p-1"},"lines":{"data":[]}}` // no period end
	if c := e.send(t, "evt_f", "invoice.paid", now, bad); c != 500 {
		t.Fatalf("processing failure = %d", c)
	}
	var n int
	if err := e.f.s.Store.R.QueryRow(`SELECT COUNT(*) FROM payment_events`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a failed event must not stay recorded: %d", n)
	}
	good := `{"customer":"cus_9","subscription":"sub_9","metadata":{"parent_id":"p-1"},"lines":{"data":[{"period":{"end":` + strconv.FormatInt(now+86400*30, 10) + `},"price":{"id":"price_m"}}]}}`
	if c := e.send(t, "evt_f", "invoice.paid", now, good); c != 200 {
		t.Fatalf("retry = %d", c)
	}
	if st, plan, _, _, _ := e.row(t); st != "active" || plan != "family_monthly" {
		t.Fatalf("%s %s", st, plan)
	}
	// unknown parent: recent event is retried (5xx), an old one is dropped (200)
	unk := `{"customer":"cus_none","subscription":"sub_none"}`
	if c := e.send(t, "evt_u1", "invoice.paid", now, unk); c != 500 {
		t.Fatalf("recent unknown = %d", c)
	}
	if c := e.send(t, "evt_u2", "invoice.paid", now-3600, unk); c != 200 {
		t.Fatalf("old unknown = %d", c)
	}
}

func TestStripeProviderCheckoutAndCancel(t *testing.T) {
	var gotPath, gotAuth string
	var form url.Values
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(b))
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"id":"cs_test_1","url":"https://checkout.stripe.com/c/pay/cs_test_1"}`))
	}))
	defer api.Close()
	p := NewStripeProvider(stTest).(*stripeProvider)
	p.baseURL = api.URL
	sess, err := p.Checkout(context.Background(), CheckoutRequest{ParentID: "p-1", Plan: "family_yearly", Method: "card"})
	if err != nil || sess.Activated || sess.Ref != "cs_test_1" || !strings.HasPrefix(sess.URL, "https://") {
		t.Fatalf("%+v %v", sess, err)
	}
	if gotPath != "/v1/checkout/sessions" || gotAuth == "" || form.Get("line_items[0][price]") != "price_y" || form.Get("mode") != "subscription" ||
		form.Get("metadata[parent_id]") != "p-1" || form.Get("success_url") != stTest.SuccessURL || form.Get("subscription_data[metadata][parent_id]") != "p-1" {
		t.Fatalf("%s %v", gotPath, form)
	}
	for k := range form { // metadata is the parent id only
		if strings.HasPrefix(k, "metadata[") && k != "metadata[parent_id]" {
			t.Fatalf("extra metadata %s", k)
		}
	}
	if _, err := p.Checkout(context.Background(), CheckoutRequest{ParentID: "p-1", Plan: "free"}); err == nil {
		t.Fatal("free plan has no price")
	}
	if err := p.Cancel(context.Background(), "sub_1"); err != nil || gotPath != "/v1/subscriptions/sub_1" || form.Get("cancel_at_period_end") != "true" {
		t.Fatalf("cancel: %v %s %v", err, gotPath, form)
	}
	if NewStripeProvider(config.Stripe{SecretKey: "x"}) != nil {
		t.Fatal("half configured must be inactive")
	}
}

func TestProductionNeverUsesDevPayments(t *testing.T) {
	f := newFeedFixture(t, true)
	f.s.Config.Env = config.EnvProduction
	if f.s.plPayments() != nil {
		t.Fatal("production without a provider must have none, not the dev one")
	}
	f.s.Payments = devPayments{} // even a wired dev provider cannot activate in production
	code, _, _ := f.gcall(t, "POST", "/v1/subscription/checkout", f.parentTok, `{"plan":"family_monthly","method":"card"}`, nil)
	if code != 500 && code != 503 {
		t.Fatalf("instant activation in production = %d", code)
	}
	var st string
	_ = f.s.Store.R.QueryRow(`SELECT COALESCE((SELECT status FROM subscriptions WHERE parent_id='p-1'),'none')`).Scan(&st)
	if st == "active" {
		t.Fatal("production activated a subscription without payment")
	}
}

func TestStripeLateInvoicePaidStillActivatesAndOnlyRaises(t *testing.T) {
	e := newWH(t)
	t0 := time.Now().Unix()
	far := time.Now().Add(60 * 24 * time.Hour).Unix()
	inv := func(end int64) string {
		return `{"customer":"cus_1","subscription":"sub_1","metadata":{"parent_id":"p-1"},"lines":{"data":[{"period":{"end":` + strconv.FormatInt(end, 10) + `},"price":{"id":"price_m"}}]}}`
	}
	if c := e.send(t, "evt_a", "customer.subscription.updated", t0+10, `{"object":"subscription","id":"sub_1","customer":"cus_1","metadata":{"parent_id":"p-1"},"status":"active"}`); c != 200 {
		t.Fatal(c)
	}
	if c := e.send(t, "evt_b", "invoice.paid", t0, inv(far)); c != 200 { // older than the event above
		t.Fatal(c)
	}
	if st, _, end, _, _ := e.row(t); st != "active" || end != plTS(time.Unix(far, 0)) {
		t.Fatalf("late invoice.paid dropped: %s %s", st, end)
	}
	if c := e.send(t, "evt_c", "invoice.paid", t0-50, inv(far-86400*20)); c != 200 { // an older, shorter period never lowers the end
		t.Fatal(c)
	}
	if _, _, end, _, _ := e.row(t); end != plTS(time.Unix(far, 0)) {
		t.Fatalf("end lowered: %s", end)
	}
}

func TestStripeDeletedKeepsTrialAccessAndUnhandledNotStored(t *testing.T) {
	e := newWH(t)
	t0 := time.Now().Unix()
	if c := e.send(t, "evt_d", "customer.subscription.deleted", t0, `{"object":"subscription","id":"sub_1","customer":"cus_1","metadata":{"parent_id":"p-1"}}`); c != 200 {
		t.Fatal(c)
	}
	st, _, end, _, _ := e.row(t)
	if st != "canceled" || end == "" {
		t.Fatalf("a trial must keep its remaining access: %s %q", st, end)
	}
	if code, out, _ := e.f.subscription(t, e.f.parentTok); code != 200 || out["can_play"] != true {
		t.Fatalf("trial access lost: %v", out)
	}
	if c := e.send(t, "evt_e", "customer.created", t0, `{}`); c != 200 {
		t.Fatal(c)
	}
	var n int
	_ = e.f.s.Store.R.QueryRow(`SELECT COUNT(*) FROM payment_events WHERE event_id = 'evt_e'`).Scan(&n)
	if n != 0 {
		t.Fatal("unhandled type stored")
	}
}

func TestCheckoutRefusesSecondSubscriptionAndSendsIdempotencyAndCustomer(t *testing.T) {
	f := newFeedFixture(t, true)
	f.sql(t, `INSERT INTO subscriptions (id, parent_id, plan_id, status, current_period_end, provider_ref, stripe_customer_id) VALUES ('s1','p-1','family_monthly','active',?,'sub_1','cus_1')`,
		time.Now().Add(10*24*time.Hour).UTC().Format(plTSLayout))
	code, out, _ := f.gcall(t, "POST", "/v1/subscription/checkout", f.parentTok, `{"plan":"family_yearly","method":"card"}`, nil)
	if code != 409 {
		t.Fatalf("already subscribed = %d %v", code, out)
	}
	var idem string
	var form url.Values
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(b))
		idem = r.Header.Get("Idempotency-Key")
		_, _ = w.Write([]byte(`{"id":"cs_1","url":"https://checkout.stripe.com/x"}`))
	}))
	defer api.Close()
	p := NewStripeProvider(stTest).(*stripeProvider)
	p.baseURL = api.URL
	fixed := time.Unix(1_800_000_000, 0)
	p.clock = func() time.Time { return fixed }
	r := CheckoutRequest{ParentID: "p-1", Plan: "family_monthly", CustomerID: "cus_1"}
	if _, err := p.Checkout(context.Background(), r); err != nil || idem == "" || form.Get("customer") != "cus_1" {
		t.Fatalf("%v %q %v", err, idem, form)
	}
	first := idem
	_, _ = p.Checkout(context.Background(), r)
	if idem != first {
		t.Fatal("same request in the same window must reuse the idempotency key")
	}
}

func TestActiveWithoutPeriodEndFailsClosedAndBadGrantDateIsNotOpenEnded(t *testing.T) {
	f := newFeedFixture(t, true)
	f.sql(t, `INSERT INTO subscriptions (id, parent_id, plan_id, status) VALUES ('s1','p-1','family_monthly','active')`)
	if err := f.s.gamePlayAllowed(t.Context(), "p-1"); err == nil {
		t.Fatal("active with no end date must not play unlimited")
	}
	f.sql(t, `UPDATE subscriptions SET json = '{"marked_by_admin":true}' WHERE id='s1'`)
	if err := f.s.gamePlayAllowed(t.Context(), "p-1"); err != nil {
		t.Fatalf("admin marked open ended row: %v", err)
	}
	f.sql(t, `UPDATE subscriptions SET current_period_end = 'garbage' WHERE id='s1'`)
	if err := f.s.gamePlayAllowed(t.Context(), "p-1"); err == nil {
		t.Fatal("unreadable end date must fail closed")
	}
	f.sql(t, `UPDATE subscriptions SET status='expired', current_period_end=NULL, json = '{"free_access":{"until":"not a date","reason":"x"}}' WHERE id='s1'`)
	if err := f.s.gamePlayAllowed(t.Context(), "p-1"); err == nil {
		t.Fatal("a grant with a bad date must not be open ended")
	}
}
