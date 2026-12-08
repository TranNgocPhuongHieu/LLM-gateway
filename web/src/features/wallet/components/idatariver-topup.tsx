import { useEffect, useRef, useState } from "react";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { normalizeInterfaceLanguage } from "@/i18n/languages";
import { createIDataRiverOrder, getIDataRiverOrder, isApiSuccess } from "../api";
import type { IDataRiverLimits, IDataRiverOrder, IDataRiverStatus } from "../types";
import { NextTierHint, PresetGrid, ReceiveSummary, SupportLink, TopupSteps, nextTier } from "./topup-parts";

export const IDATARIVER_PRESETS = [5, 10, 20, 50, 100];
const statusLabel: Record<IDataRiverStatus, [string, string]> = {
  creating: ["Đang tạo đơn thanh toán…", "Preparing checkout…"],
  pending: ["Đang chờ thanh toán", "Awaiting payment"],
  paid: ["Đã cộng credit", "Credit added"],
  expired: ["Đơn đã hết hạn", "Order expired"],
  review: ["Đang chờ admin kiểm tra", "Needs administrator review"],
  refund: ["Đã hoàn tiền, chờ admin xử lý", "Refunded, pending manual review"],
};
const isActive = (status?: IDataRiverStatus) => status === "creating" || status === "pending";
const refreshInterval = 5000;
const maxRefreshes = 60;

export const validIDataRiverAmount = (amount: number, limits?: IDataRiverLimits) =>
  !!limits && Number.isInteger(amount) && amount >= limits.min_usd && amount <= limits.max_usd;

// Mirrors model.BinanceConfig.BonusFor: first tier with min <= amount < max.
export const idataRiverBonusPercent = (amount: number, limits?: IDataRiverLimits) => {
  for (const tier of limits?.bonus_tiers ?? []) {
    if (amount < Number(tier.min_usdt)) continue;
    if (tier.max_usdt && amount >= Number(tier.max_usdt)) continue;
    return Number(tier.bonus_percent) || 0;
  }
  return 0;
};

// Mirrors service.IDataRiverCredit (server is authoritative): VND is floored
// before and after the bonus, credits are whole thousands of VND.
export const idataRiverCredits = (amount: number, limits?: IDataRiverLimits) => {
  const rate = Number(limits?.rate_vnd) || (limits?.credits_per_usd ?? 0) * 1000;
  const percent = idataRiverBonusPercent(amount, limits);
  const baseVND = Math.floor(amount * rate);
  const bonusVND = Math.floor((baseVND * percent) / 100);
  const base = Math.floor(baseVND / 1000);
  return { base, bonus: Math.floor((baseVND + bonusVND) / 1000) - base, percent };
};

export function IDataRiverTopup({
  resumeTradeNo,
  enabled,
  limits,
  onPaid,
}: {
  resumeTradeNo?: string;
  enabled: boolean;
  limits?: IDataRiverLimits;
  onPaid: () => void;
}) {
  const { t, i18n } = useTranslation();
  const locale = i18n.resolvedLanguage || i18n.language;
  const vi = normalizeInterfaceLanguage(locale) === "vi";
  const s = (vn: string, en: string) => (vi ? vn : en);
  const format = new Intl.NumberFormat(locale).format;
  const [rawAmount, setRawAmount] = useState("10");
  const amount = Number(rawAmount || 0);
  const valid = validIDataRiverAmount(amount, limits);
  const [order, setOrder] = useState<IDataRiverOrder>();
  const [tradeNo, setTradeNo] = useState(resumeTradeNo);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [refreshStopped, setRefreshStopped] = useState(false);
  const [refreshKey, setRefreshKey] = useState(0);
  // Reused only for a retry of the same amount, so a lost response can never
  // create a second provider order.
  const attempt = useRef<{ id: string; amount: number } | null>(null);
  const submitting = useRef(false);
  const notified = useRef("");
  const active = !!tradeNo && (!order || isActive(order.status));

  useEffect(() => {
    if (!tradeNo || !active) return;
    let cancelled = false;
    let count = 0;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      try {
        const res = await getIDataRiverOrder(tradeNo);
        if (cancelled) return;
        if (!isApiSuccess(res) || !res.data) {
          setError("Unable to read iDataRiver order");
        } else {
          setOrder(res.data);
          setError("");
          if (!isActive(res.data.status)) return;
        }
      } catch {
        if (!cancelled) setError("Unable to read iDataRiver order");
      }
      if (cancelled) return;
      if (++count < maxRefreshes) timer = setTimeout(refresh, refreshInterval);
      else setRefreshStopped(true);
    };
    void refresh();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [active, tradeNo, refreshKey]);

  useEffect(() => {
    if (order?.status === "paid" && notified.current !== order.trade_no) {
      notified.current = order.trade_no;
      onPaid();
    }
  }, [order, onPaid]);

  async function createOrder() {
    if (!enabled || !valid || submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      const request =
        attempt.current?.amount === amount ? attempt.current : { id: crypto.randomUUID(), amount };
      attempt.current = request;
      const res = await createIDataRiverOrder("alipay", request.id, request.amount);
      if (!isApiSuccess(res) || !res.data) {
        setError(res.message || "Unable to prepare iDataRiver checkout");
        return;
      }
      setOrder(res.data);
      setTradeNo(res.data.trade_no);
    } catch {
      setError("Unable to prepare iDataRiver checkout");
    } finally {
      setBusy(false);
      submitting.current = false;
    }
  }

  function reset() {
    attempt.current = null;
    setTradeNo(undefined);
    setOrder(undefined);
    setRefreshStopped(false);
    setError("");
  }

  const locked = busy || !!tradeNo;
  const quote = valid ? idataRiverCredits(amount, limits) : null;
  const tiers = (limits?.bonus_tiers ?? [])
    .map((tier) => ({ min: Number(tier.min_usdt), percent: Number(tier.bonus_percent) }))
    .filter((tier) => tier.percent > 0);
  const upgrade = quote && !tradeNo ? nextTier(amount, quote.percent, tiers, limits?.max_usd) : null;
  // A placed order shows its locked credits; split them only when the
  // current tiers still explain the total.
  const orderQuote = order ? idataRiverCredits(Number(order.amount_usd), limits) : null;
  const summary = order
    ? orderQuote && orderQuote.base + orderQuote.bonus === order.credits
      ? orderQuote
      : { base: order.credits, bonus: 0, percent: 0 }
    : quote;
  const estimatePrice =
    valid && limits ? (amount * Number(limits.unit_price_usd)).toFixed(2) : null;
  const rows: [string, string, boolean?][] = order
    ? [
        [s("Mã đơn", "Order"), order.trade_no],
        [s("Credit nhận được", "Credits received"), `${format(order.credits)} credit`],
        [s("Giá trị nạp", "Top-up value"), `${order.amount_usd} USD`],
        [
          s(`Phụ thu dịch vụ (${order.surcharge_percent}%)`, `Service surcharge (${order.surcharge_percent}%)`),
          `${order.surcharge_usd} USD`,
        ],
        [
          order.payment_fee_percent
            ? s(`Phí Alipay (${order.payment_fee_percent}%)`, `Alipay fee (${order.payment_fee_percent}%)`)
            : s("Phí Alipay", "Alipay fee"),
          order.payment_fee_usd
            ? `${order.payment_fee_usd} USD`
            : s("đã gồm trong tổng thanh toán", "included in the total"),
        ],
        ...(order.total_usd
          ? [[s("Tổng (USD)", "Total (USD)"), `${order.total_usd} USD`] as [string, string]]
          : []),
        ...(order.exchange_rate
          ? [[s("Tỷ giá iDataRiver", "iDataRiver rate"), `1 USD ≈ ${order.exchange_rate} ${order.pay_currency}`] as [string, string]]
          : []),
        ...(order.pay_amount
          ? [[s("Tổng thanh toán", "Total to pay"), `${order.pay_amount} ${order.pay_currency}`, true] as [string, string, boolean]]
          : []),
      ]
    : [];

  return (
    <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,1.3fr)_minmax(0,.85fr)]">
      <section className="rounded-2xl border bg-card p-5 sm:p-7">
        <h2 className="text-xl font-bold">{s("Nạp tiền bằng Alipay", "Top up with Alipay")}</h2>
        <p className="mt-2 text-sm text-muted-foreground">
          {limits
            ? s(
                `Nạp từ ${limits.min_usd} đến ${limits.max_usd} USD (số nguyên). 1 USD = ${format(limits.credits_per_usd)} credit.${tiers.length ? ` Thưởng: ${tiers.map((tier) => `từ ${format(tier.min)} USD +${format(tier.percent)}%`).join(" · ")}.` : ""} Phụ thu dịch vụ ${limits.surcharge_percent}% và phí Alipay do người nạp chịu, hiển thị rõ trước khi thanh toán.`,
                `Top up ${limits.min_usd}–${limits.max_usd} USD (whole dollars). 1 USD = ${format(limits.credits_per_usd)} credit.${tiers.length ? ` Bonus: ${tiers.map((tier) => `from ${format(tier.min)} USD +${format(tier.percent)}%`).join(" · ")}.` : ""} A ${limits.surcharge_percent}% service surcharge and the Alipay fee are paid by you and shown before you pay.`,
              )
            : s("Nạp qua Alipay đang tạm tắt.", "Alipay top-up is currently unavailable.")}
        </p>
        {enabled && limits && (
          <>
            <PresetGrid
              vi={vi}
              format={format}
              disabled={locked}
              selected={rawAmount}
              onSelect={setRawAmount}
              presets={IDATARIVER_PRESETS.filter((p) => validIDataRiverAmount(p, limits)).map((preset) => ({
                value: String(preset),
                label: `${preset} USD`,
                bonusCredits: idataRiverCredits(preset, limits).bonus,
              }))}
            />
            <label htmlFor="idatariver-amount" className="text-sm font-semibold">
              {s("Hoặc nhập số tiền khác (USD)", "Or enter another amount (USD)")}
            </label>
            <div className="relative mt-2">
              <Input
                id="idatariver-amount"
                type="text"
                inputMode="numeric"
                autoComplete="off"
                disabled={locked}
                value={rawAmount}
                onChange={(event) =>
                  setRawAmount(event.target.value.replace(/\D/g, "").replace(/^0+/, "").slice(0, 4))
                }
                className="h-14 rounded-xl pr-20 text-lg font-semibold"
              />
              <span className="absolute top-1/2 right-4 -translate-y-1/2 text-sm text-muted-foreground">
                USD
              </span>
            </div>
          </>
        )}
        <ReceiveSummary
          vi={vi}
          format={format}
          baseCredits={summary ? summary.base : null}
          bonusCredits={summary?.bonus ?? 0}
          bonusPercent={summary?.percent ?? 0}
          aside={
            <>
              <p className="text-xs text-muted-foreground">
                {s("Giá đơn (chưa gồm phí Alipay)", "Order price (before Alipay fee)")}
              </p>
              <p className="mt-1 font-bold">{order ? order.price_usd : (estimatePrice ?? "—")} USD</p>
            </>
          }
        />
        {upgrade && (
          <NextTierHint>
            {s(
              `Nạp thêm ${format(upgrade.min - amount)} USD để được thưởng ${format(upgrade.percent)}% (+${format(idataRiverCredits(upgrade.min, limits).bonus)} credit).`,
              `Add ${format(upgrade.min - amount)} USD to get a ${format(upgrade.percent)}% bonus (+${format(idataRiverCredits(upgrade.min, limits).bonus)} credit).`,
            )}
          </NextTierHint>
        )}
        {enabled && limits && !valid && !tradeNo && (
          <p role="alert" className="mb-3 text-sm text-destructive">
            {s(
              `Nhập số nguyên từ ${limits.min_usd} đến ${limits.max_usd} USD.`,
              `Enter a whole number from ${limits.min_usd} to ${limits.max_usd} USD.`,
            )}
          </p>
        )}
        {enabled && limits && !tradeNo && (
          <Button type="button" className="w-full" onClick={() => void createOrder()} disabled={busy || !valid}>
            {busy && <Loader2 className="mr-2 size-4 animate-spin" />}
            {s("Tạo đơn thanh toán", "Create payment")}
          </Button>
        )}
        {error && (
          <p role="alert" className="mt-3 text-sm text-destructive">
            {t(error)}
          </p>
        )}
      </section>
      <section className="rounded-2xl border bg-card p-5 sm:p-7" aria-live="polite">
        {order || tradeNo ? (
          <div className="space-y-4">
            <p className="font-semibold">{s(...statusLabel[order?.status ?? "creating"])}</p>
            {rows.length > 0 && (
              <dl className="divide-y rounded-xl border text-sm" data-testid="idatariver-breakdown">
                {rows.map(([label, value, strong]) => (
                  <div key={label} className="flex items-start justify-between gap-3 px-4 py-2.5">
                    <dt className="text-muted-foreground">{label}</dt>
                    <dd className={`break-all text-right ${strong ? "text-base font-bold" : "font-medium"}`}>
                      {value}
                    </dd>
                  </div>
                ))}
              </dl>
            )}
            {order?.pay_amount && (
              <p className="text-xs text-muted-foreground">
                {s(
                  "Số tiền và tỷ giá do iDataRiver trả về; đây là số Alipay sẽ trừ.",
                  "Amount and rate come from iDataRiver; this is what Alipay will charge.",
                )}
              </p>
            )}
            {order?.status === "pending" && order.pay_url && (
              <a className={`${buttonVariants()} w-full`} href={order.pay_url} referrerPolicy="no-referrer">
                {s("Thanh toán bằng Alipay", "Pay with Alipay")}
              </a>
            )}
            {refreshStopped && active && (
              <Button
                type="button"
                variant="outline"
                className="w-full"
                onClick={() => {
                  setRefreshStopped(false);
                  setRefreshKey((key) => key + 1);
                }}
              >
                {s("Kiểm tra lại trạng thái", "Check payment status")}
              </Button>
            )}
            {enabled && order && (
              <Button type="button" variant="outline" className="w-full" onClick={reset}>
                {s("Tạo đơn nạp mới", "Start a new top-up")}
              </Button>
            )}
          </div>
        ) : (
          <TopupSteps
            title={s("Chi tiết thanh toán sẽ hiện tại đây", "Payment details will appear here")}
            steps={[
              s("Chọn số USD rồi bấm “Tạo đơn thanh toán”.", "Choose an amount and click “Create payment”."),
              s(
                "Kiểm tra credit nhận được, phí và tổng tiền CNY, rồi bấm “Thanh toán bằng Alipay”.",
                "Check the credits, fees and CNY total, then click “Pay with Alipay”.",
              ),
              s(
                "Credit tự cộng vào ví sau khi iDataRiver xác nhận, thường trong 1–2 phút.",
                "Credits arrive automatically once iDataRiver confirms, usually within 1–2 minutes.",
              ),
            ]}
            footer={
              <>
                {s(
                  "Đã thanh toán mà sau 10 phút chưa thấy cộng? Gửi mã đơn qua ",
                  "Paid but not credited after 10 minutes? Send the order number via ",
                )}
                <SupportLink />.
              </>
            }
          />
        )}
      </section>
    </div>
  );
}
