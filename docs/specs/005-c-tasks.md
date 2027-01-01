# 005 section C: billing dark foundation (tasks)

Source: web repo specs/005-home-years-trial/plan.md section C (v2). Enforcement behaviour for production is unchanged:
nothing here switches the paywall on. All of it is inert until the owner sets STRIPE_* and runs the admin actions.

- [x] T1 `internal/access.Effective(sub, now)`: one rule, used by the game gate, the public/parent view, notifications and the admin view. One injected clock (`Server.plNow`, `API.now`).
- [x] T2 Gate: `NextBeat` is gated only when the chapter has no beat yet; answers and finish never; `StartSession` still 402. Tests: expire mid-session.
- [x] T3 Admin `grandfather_trial` / `reverse_grandfather` (dry run, masked preview, T0 stored once, backup table, audit per parent). `end_free` never leaves a parent blocked (`would_block`, `force_block`), whitelist by reason (`keep_reasons`).
- [x] T4 Migration 0017: dedupe + UNIQUE(parent_id), `payment_events`, `stripe_customer_id`, `migration_backup`, `billing_state`. Race test on `plLoadSub`.
- [x] T5 Stripe provider (hosted Checkout, REST, stdlib) and webhook `/webhooks/stripe` (not in openapi), raw-body signature with 5 min tolerance, event id inserted first, out-of-order ignored, 5xx on failure.
- [x] T6 Production guard: no dev provider in production, instant activation refused in production.
- [x] T7 Public contract unchanged: parent view keeps `access_until` (client derives days left). No new field.

## Decisions kept on paper only (no behaviour change yet)
- Once the paywall is live, `platform.unpaid_policy = allow` must be rejected by the admin config validation. Today it is still accepted; add that check in the same change that turns enforcement on.
- Refund and dispute events are logged only; the access policy is an owner decision.

## Enable order (owner)
announce banner and email, then `grandfather_trial` (dry run, then real), then `end_free` with `keep_reasons`, then set `unpaid_policy=block`, after a Stripe test cycle (purchase, webhook, renewal, cancel) and one real payment.

## Review fixes (decisions)
- An active row with no readable period end fails closed (reads `expired`), unless an admin marked it (`marked_by_admin`, no provider): then no end date means open ended until the admin ends it. An unreadable stored date always fails closed. A free_access grant whose document cannot be read is never open ended.
- `invoice.paid` is never stale: it always activates and only raises the period end. Late older events never downgrade.
- Webhook for an unknown parent answers 5xx for 15 minutes after the event (Stripe retries, the checkout event may come later), then drops it with 200.
- Grandfather trial length is stored beside T0 (`billing_state.grandfather_days`); later `trial_days` edits do not shift a re-run. Not done: the optional 24h mid-chapter grace.
- `payment_events` stores handled types only; purge rows older than a few weeks by `received_at` when it grows.
