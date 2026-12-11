# LLM Gateway operations notes

Behaviour of the running site that operators need and that does not belong in
the public README. Deployment is in [DEPLOY.md](DEPLOY.md).

## Credits and billing

- The UI shows the internal unit as **credit**. The site convention is
  **1 credit = 1,000 VND**. Model prices are credits per 1M tokens, or per the
  model's own unit when it is not billed by token.
- Some fields, APIs and billing expressions still say quota or USD for data and
  contract compatibility. Do not infer the currency of a payment from the
  wallet balance or the units used in those fields.
- Top-ups go through SePay (bank QR) and USDT on Binance. Orders, callbacks and
  reconciliation are stored in the top-up/payment models. Old Epay/Stripe
  records stay readable, but those gateways no longer create orders.

### iDataRiver (Alipay)

Disabled by default. Only Alipay is offered (WeChat Pay is not enabled on the
merchant account). Customers choose any whole-dollar amount between
`IDATARIVER_MIN_USD` and `IDATARIVER_MAX_USD`, capped by the SKU's live stock
and max quantity. The order is quantity N of one SKU in a **Manual Service**
(`MANUAL`) project, each unit worth 1 USD of credit. A MANUAL SKU has no data
items; its stock is a merchant-set number (999999 here, also returned when
hidden), so nothing is uploaded or restocked. DIGITAL projects are refused:
consumable stock must be uploaded and repeat-sale sells one item per order.

Pricing policy: a **4% service surcharge**, i.e. the SKU's fixed price is
**1.04 USD**. iDataRiver's 3% platform fee comes out of that on the merchant
side (net about 1.009 USD per unit). The 6% Alipay fee is added by iDataRiver
on top because the merchant setting makes the consumer pay the gateway fee;
the backend refuses checkout if iDataRiver reports `paymentFeeCovered: true`.
The customer sees: credits, top-up value, surcharge, Alipay fee, USD total,
iDataRiver's rate and the CNY total — each fee once.

The surcharge is changed **only on the Merchant Dashboard** (the SKU's fixed
pricing). The gateway reads the price from `GET /mapi/project/detail`
(`pricings[]`, ONLINE, `fixed`; the SKU-specific plan wins over the global
one) and the stock from `GET /mapi/project/sku/detail`, cached 1 minute for the Wallet and read
fresh for every checkout. Prices outside 1.00–1.20 USD, a non-MANUAL project,
empty stock or an ambiguous pricing hide the Alipay tab. There is no Admin
copy of the price, so the two can never disagree.

Credits use the USD/VND rate configured for USDT top-ups
(`BinanceUSDTConfig.usdt_to_vnd`, currently 26,000 → 1 USD = 26 credit) and
the site rate for quota, like SePay and Binance. The CNY total and the rate
come from `order/pay` (`amount`, `payCurrency`); the rate is `amount / total
USD` and a quote outside 5–10 CNY/USD is held for review. The Alipay fee
percentage comes from the order's `mPayments[].ratioRange`.

Backend environment:

| Variable | Value |
| --- | --- |
| `IDATARIVER_CHECKOUT_ENABLED` | `true` to show Alipay in the Wallet. Leave unset until the real-charge test passes. |
| `IDATARIVER_MERCHANT_ID` | Merchant ID (Merchant Dashboard). |
| `IDATARIVER_PROJECT_ID` | Manual Service (`MANUAL`) project ID. |
| `IDATARIVER_SKU_ID` | SKU of that project; each unit = 1 USD of credit; fixed price 1.04. |
| `IDATARIVER_MIN_USD` / `IDATARIVER_MAX_USD` | Optional, default `1` / `225`. Keep `max × 1.04 × 1.06` under the USD 253 Alipay limit (225 → 248.04). |
| `IDATARIVER_PUBLIC_URL` | Gateway HTTPS origin, e.g. `https://llm.trnhieu.dev`; no path. |
| `IDATARIVER_DEVELOPER_SECRET` | Configure only in the protected backend environment. Never paste into the UI, source, or logs. |

Callback URL: **`https://llm.trnhieu.dev/api/payment/idatariver/webhook`**.
The Gateway supplies it as the per-order `callbackUrl` in `/mapi/order/pay`.
Do not put this URL in the global Event Hook; that hook uses a different
payload. The receiver uses only the remote order ID to schedule verification.
The browser return to `/wallet/` does not settle anything.

**Mock checks, no merchant access or secret required** (run from source):

```sh
go test ./controller ./service ./model -run IDataRiver -count=1
(cd web && npx vitest run src/features/wallet src/features/topup-management)
(cd web && npm run build:check)
```

**Verification (how a payment is credited):** the callback is not signed by
iDataRiver, so its body is never trusted; it only schedules a check of the
order ID. The reconciler (also every minute without a callback) reads
`order/info` with the Developer Secret and credits only when the order is
`DONE` and matches the stored merchant, project, SKU, `quantity` and total
`price`, and the private `order/list` receipt shows `payMethod=alipay`,
`payTo=platform`, consumer-paid fee, the same price/quantity, a net profit of at
least the credited USD, and (when present) the same captured
`amount`/`payCurrency`. Crediting runs in one transaction on locked rows, so
repeated callbacks or two workers cannot credit twice. Any mismatch goes to
Top-up Management → Needs review.

**Before enabling for customers:** run one real Alipay charge on an isolated
environment (step-by-step guide in PR #67). Confirm that an order with
`quantity > 1` is accepted, that `order/info.price` is the order total (the
code assumes so; otherwise checkout lands in review), that a paid MANUAL order
becomes `DONE` without a manual delivery step (any other status lands in
review), that the order credits once, that a repeated callback does
not re-credit, and that a refund is flagged without deducting quota.

The iDataRiver Merchant API sits behind a bot filter: `Go-http-client` and
curl are accepted, `Python-urllib` gets HTTP 403. Use curl for manual checks.

Startup adds `idatariver_payments` through the existing migration path. No
backfill. To stop taking new orders, set checkout to `false` while retaining the
merchant ID and secret for outstanding reconciliation and refund callbacks.
Use **Top-up Management → Needs review → Alipay (iDataRiver)** to find the
provider order ID and review reason; reconcile refunds with the merchant
console and the existing audited wallet procedures. Native payment amounts
appear separately by currency as gross completed payments; iDataRiver does not
feed the VND-only totals.

## Promotions

Configured under **System Settings → Promotions**. Each type has one current
configuration with a start and end time stored in UTC:

- **Top-up bonus**: a minimum amount and a bonus percentage, applied only when
  the order reaches the threshold while the campaign is active.
- **Model discount**: a list of models (or `*` for all) and a discount
  percentage, applied in billing when the model and time match.
- The announcement is generated from the configuration and hides itself when
  the campaign is off or expired. The public `GET /api/promotion` returns only
  running or upcoming campaigns and needs no login.

## Upstream quota checks (`/quota-check`)

- **XPiki**: reads channels whose base URL is XPiki, checks each key's quota and
  the provider receipts used to reconcile token cost. The GPT/Astra and
  Claude/Opus pools are kept separate; cost is never inferred from LLM Gateway
  wallet deductions.
- **Kiro / Kiro token**: calls the Kiro public quota API
  (`service.KiroQuotaURL`) with each Bearer key and sums `used_credits`,
  `limit_credits` and `remaining_credits`. Keys are checked in parallel.
- The last result is kept in the browser's localStorage, so it shows only in the
  browser that ran the check. Only **Check** calls the upstream APIs.

XPiki request logs can show provider history or gateway logs and pair attempts
and fallbacks when metadata allows. Cost that cannot be reconciled stays
unknown, never 0. Read-time reconciliation does not modify stored logs or
wallets.

## Dashboard and logs

- The Activity and Usage Logs tabs share one time range. The URL carries
  `startTime`/`endTime` only after the user picks a range; otherwise the default
  range ends at the moment the tab is opened.
- The time filter goes straight into the log query, so older logs can be absent
  under a narrow range. Missing from the table does not mean deleted.
- Main pages: `/dashboard` (overview, activity, users, logs), `/request-logs`,
  `/quota-check`, `/pricing` (public) and `/price-management`,
  `/system-settings/promotions`, `/wallet`, `/topup-management` (root), and the
  admin pages `/channels`, `/models`, `/keys`, `/users`, `/system-settings`.
  `/usage-logs` redirects to the dashboard logs tab.

## Profit view (root)

- The admin Overview has an Activity/Profit switch; only root sees it. Data
  comes from `GET /api/data/profit` (RootAuth), computed at read time from
  successful (consume) logs per local day (UTC+7) x source x channel x model.
  It never writes logs, wallets or billing.
- **Cost rules live in code** (`model/admin_profit.go`), not in settings: Kiro
  token 400 VND/1M tokens; Kiro credit 40 VND/credit with per-model
  coefficients; XPiki (channels 29 and deleted 28) per-request credits at 130
  VND per 150,000 credits; 9router free. The price sheet on the page shows these
  rates; its drafts are not saved. A purchase-price change needs a code change
  and a deploy. Past figures are recomputed with the new rate, so add a dated
  rate (as for Kiro haiku before 2026-12-01) instead of editing one in place.
- A channel or model without a rate gives no cost (`null`, shown as missing),
  never 0. Add the rate when a new model or channel starts serving traffic.
- **Revenue:** site customers = credits used x (VND they paid / all credits they
  ever had, gifts included); keys of user 1 named `ckey` and `vilao` use their
  own price lists (vilao after its 20% platform fee), `funpay` at face value
  (1 credit = 1,000 VND), and other user 1 keys count as internal (cost only).
- Finished days are cached in memory until the next restart; today and
  unfinished days are always read from the logs.

## Cautions

- Never smoke-test a candidate build against production: startup migrates the
  schema and starts background jobs.
- Never delete logs, database mounts, volumes or history because a dashboard
  filter hides them.
- The source describes behaviour; confirm what an environment actually runs
  from the image revision label, `/readyz` and post-rollout checks.
