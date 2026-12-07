# LLM Gateway operations notes

Behaviour of the running site that operators need and that does not belong in
the public README. Deployment is in [DEPLOY.md](DEPLOY.md).

## Credits and billing

- The UI shows the internal unit as **credit**. The site convention is
  **1 credit = 1,000 VND**. Model prices are credits per 1M tokens, or per the
  model's own unit when it is not billed by token.
- Some fields, APIs and billing expressions still say quota or USD for data and
  contract compatibility. Users are not charged in USD.
- Top-ups go through SePay (bank QR) and USDT on Binance. Orders, callbacks and
  reconciliation are stored in the top-up/payment models. Old Epay/Stripe
  records stay readable, but those gateways no longer create orders.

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
