package app

// Stripe behind PaymentProvider: hosted Checkout only (no card data ever touches this server).
// It is built only when every STRIPE_* variable is set (config.Stripe.Enabled); otherwise billing keeps the dev path.
// No SDK: two form-encoded calls to the REST API with the standard library.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Perrin-Nj/numerix-api/internal/config"
)

// stripeProvider implements PaymentProvider. baseURL is overridable so tests can point it at a local server.
type stripeProvider struct {
	cfg     config.Stripe
	baseURL string
	hc      *http.Client
	clock   func() time.Time // tests replace it
}

func (p *stripeProvider) now() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

// checkoutIdemKey is the same for the same parent, plan and customer inside one 10 minute window: a double click or a
// network retry gets the same Checkout session from Stripe instead of a second one.
func checkoutIdemKey(r CheckoutRequest, now time.Time) string {
	h := sha256.Sum256([]byte(r.ParentID + "|" + r.Plan + "|" + r.CustomerID + "|" + strconv.FormatInt(now.Unix()/600, 10)))
	return "co_" + hex.EncodeToString(h[:16])
}

// NewStripeProvider returns the provider, or nil when Stripe is not fully configured.
func NewStripeProvider(c config.Stripe) PaymentProvider {
	if !c.Enabled() {
		return nil
	}
	return &stripeProvider{cfg: c, baseURL: "https://api.stripe.com", hc: &http.Client{Timeout: 15 * time.Second}}
}

// stripePriceFor maps a catalog plan id to its Stripe price id ("" = unknown plan).
func stripePriceFor(c config.Stripe, plan string) string {
	switch plan {
	case "family_monthly":
		return c.PriceMonthly
	case "family_yearly":
		return c.PriceYearly
	}
	return ""
}

// stripePlanFor is the reverse: a price id from an invoice back to our plan id.
func stripePlanFor(c config.Stripe, price string) string {
	switch price {
	case c.PriceMonthly:
		return "family_monthly"
	case c.PriceYearly:
		return "family_yearly"
	}
	return ""
}

func (p *stripeProvider) call(ctx context.Context, path, idem string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(p.cfg.SecretKey, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", idem) // a retry of the same request never creates a second object
	resp, err := p.hc.Do(req)
	if err != nil {
		return errors.New("stripe request failed") // never wrap err: it can carry the URL, not secrets, but keep logs minimal
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("stripe answered %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

// Checkout creates a hosted subscription Checkout session. metadata holds the parent id only (no child data).
func (p *stripeProvider) Checkout(ctx context.Context, r CheckoutRequest) (CheckoutSession, error) {
	price := stripePriceFor(p.cfg, r.Plan)
	if price == "" {
		return CheckoutSession{}, errors.New("no stripe price for plan")
	}
	f := url.Values{}
	f.Set("mode", "subscription")
	f.Set("line_items[0][price]", price)
	f.Set("line_items[0][quantity]", "1")
	f.Set("success_url", p.cfg.SuccessURL)
	f.Set("cancel_url", p.cfg.CancelURL)
	if r.CustomerID != "" {
		f.Set("customer", r.CustomerID)
	}
	f.Set("client_reference_id", r.ParentID)
	f.Set("metadata[parent_id]", r.ParentID)
	f.Set("subscription_data[metadata][parent_id]", r.ParentID)
	var out struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := p.call(ctx, "/v1/checkout/sessions", checkoutIdemKey(r, p.now()), f, &out); err != nil {
		return CheckoutSession{}, err
	}
	if !strings.HasPrefix(out.URL, "https://") {
		return CheckoutSession{}, errors.New("stripe returned no https checkout url")
	}
	return CheckoutSession{Ref: out.ID, URL: out.URL}, nil
}

// Cancel stops renewal at the end of the paid period. A checkout session id (not yet a subscription) has nothing to cancel.
func (p *stripeProvider) Cancel(ctx context.Context, ref string) error {
	if !strings.HasPrefix(ref, "sub_") {
		return nil
	}
	var out map[string]any
	return p.call(ctx, "/v1/subscriptions/"+url.PathEscape(ref), "cancel_"+ref, url.Values{"cancel_at_period_end": {"true"}}, &out)
}
