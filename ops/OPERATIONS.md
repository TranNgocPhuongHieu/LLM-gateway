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

### iDataRiver (Alipay / WeChat Pay)

Disabled by default. The first release supports one repeat-sale DIGITAL SKU
per order for 5 API credits, converted with the existing `QuotaPerUnit`.
No custom amounts or bonuses. With a verified USD 0.16 platform fee, the SKU
must cost USD 5.16. The backend refuses to open checkout if the SKU price
differs from USD 5 plus the configured fee or if iDataRiver says the merchant
covers the gateway fee. In Merchant Settings → Payments, set the customer to
pay the gateway fee. The Wallet shows `order/pay`'s total and currency without
adding that fee again.

Backend environment:

| Variable | Value |
| --- | --- |
| `IDATARIVER_CHECKOUT_ENABLED` | Leave unset or `false` until the rollout gates below pass. |
| `IDATARIVER_MERCHANT_ID` | Merchant ID. |
| `IDATARIVER_PROJECT_ID` | Approved DIGITAL project ID. |
| `IDATARIVER_SKU_ID` | The repeat-sale SKU ID for 5 API credits. |
| `IDATARIVER_PUBLIC_URL` | Gateway HTTPS origin, e.g. `https://llm.trnhieu.dev`; no path. |
| `IDATARIVER_PLATFORM_FEE_USD` | Verified per-order platform fee, e.g. `0.16` only if confirmed for this SKU. If the fee changes, update the SKU price and this value together before reopening checkout. |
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

**Before enabling for customers:** confirm MCC approval and both payment
methods for the approved credit SKU. On an isolated environment and with
separate authorization for a real charge, verify the full merchant response:
`order/info` must report `DONE`, the expected merchant/project/SKU and USD
order price. The private `order/list` receipt must match the channel, fee
payer, actual platform fee, net USD 5, and amount/currency shown at checkout.
The public API docs do not guarantee that the receipt exposes the captured
`amount` and `payCurrency` fields used by the mocks. Confirm the authoritative
fields with iDataRiver and validate the mapping; if absent or different, the
current code sends the order to manual review rather than crediting it. Confirm
that a repeated callback does not re-credit, and verify a refund is flagged
without deducting quota. Do not promote until this real-response contract and
the fee configuration pass.

Startup adds `idatariver_payments` through the existing migration path. No
backfill. To stop taking new orders, set checkout to `false` while retaining the
merchant ID and secret for outstanding reconciliation and refund callbacks.
Use **Top-up Management → Needs review → Alipay / WeChat Pay** to find the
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

## Cautions

- Never smoke-test a candidate build against production: startup migrates the
  schema and starts background jobs.
- Never delete logs, database mounts, volumes or history because a dashboard
  filter hides them.
- The source describes behaviour; confirm what an environment actually runs
  from the image revision label, `/readyz` and post-rollout checks.
