import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button, buttonVariants } from "@/components/ui/button";
import { normalizeInterfaceLanguage } from "@/i18n/languages";
import { createIDataRiverOrder, getIDataRiverOrder, isApiSuccess } from "../api";
import type { IDataRiverMethod, IDataRiverOrder, IDataRiverStatus } from "../types";
import { ReceiveSummary } from "./topup-parts";

const methods = { alipay: "Alipay", wxpay: "WeChat Pay" } as const;
const statusLabel: Record<IDataRiverStatus, string> = {
  creating: "Preparing checkout",
  pending: "Awaiting payment confirmation",
  paid: "Successful",
  expired: "Expired",
  review: "Needs administrator review",
  refund: "Refund pending manual review",
};
const isActive = (status?: IDataRiverStatus) => status === "creating" || status === "pending";
const refreshInterval = 5000;
const maxRefreshes = 60;

export function IDataRiverTopup({
  resumeTradeNo, enabled, onPaid,
}: { resumeTradeNo?: string; enabled: boolean; onPaid: () => void }) {
  const { t, i18n } = useTranslation();
  const locale = i18n.resolvedLanguage || i18n.language;
  const vi = normalizeInterfaceLanguage(locale) === "vi";
  const format = new Intl.NumberFormat(locale);
  const [method, setMethod] = useState<IDataRiverMethod>("alipay");
  const [order, setOrder] = useState<IDataRiverOrder>();
  const [tradeNo, setTradeNo] = useState(resumeTradeNo);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [refreshStopped, setRefreshStopped] = useState(false);
  const [refreshKey, setRefreshKey] = useState(0);
  const attempt = useRef<{ id: string; method: IDataRiverMethod } | null>(null);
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
    return () => { cancelled = true; clearTimeout(timer); };
  }, [active, tradeNo, refreshKey]);

  useEffect(() => {
    if (order?.status === "paid" && notified.current !== order.trade_no) {
      notified.current = order.trade_no;
      onPaid();
    }
  }, [order, onPaid]);

  async function createOrder() {
    if (!enabled || submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      const request = attempt.current ?? { id: crypto.randomUUID(), method };
      attempt.current = request;
      const res = await createIDataRiverOrder(request.method, request.id);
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

  return (
    <section className="space-y-4 rounded-2xl border bg-card p-5 sm:p-7">
      <h2 className="text-lg font-semibold">Alipay / WeChat Pay</h2>
      {!tradeNo && enabled && (
        <div className="flex flex-wrap gap-2">
          {(Object.keys(methods) as IDataRiverMethod[]).map((option) => (
            <Button key={option} type="button" variant={method === option ? "default" : "outline"}
              aria-pressed={method === option} disabled={busy || !!attempt.current} onClick={() => setMethod(option)}>
              {methods[option]}
            </Button>
          ))}
        </div>
      )}
      {order && <p className="text-sm text-muted-foreground">{methods[order.method]} · {order.trade_no}</p>}
      <ReceiveSummary baseCredits={order?.credits ?? 5} bonusCredits={0} bonusPercent={0}
        format={format.format} vi={vi}
        aside={order?.pay_amount && (
          <>
            <p className="text-xs text-muted-foreground">{t("Total to pay")}</p>
            <p className="text-lg font-semibold">{order.pay_amount} {order.pay_currency}</p>
          </>
        )}
      />
      {tradeNo && <p className="text-sm" aria-live="polite">{t(statusLabel[order?.status ?? "creating"])}</p>}
      {order?.pay_amount && (
        <p className="text-sm text-muted-foreground">
          {t("Order price")}: {order.price_usd} USD · {t("Platform fee")}: {order.platform_fee_usd} USD.
          {" "}{t("The total already includes the payment gateway fee.")}
        </p>
      )}
      {error && <p role="alert" className="text-sm text-destructive">{t(error)}</p>}
      <div className="flex flex-wrap gap-2">
        {!tradeNo && enabled && (
          <Button type="button" onClick={() => void createOrder()} disabled={busy}>{t("Get payment total")}</Button>
        )}
        {order?.status === "pending" && order.pay_url && (
          <a className={buttonVariants()} href={order.pay_url} referrerPolicy="no-referrer">
            {t("Continue to payment")}
          </a>
        )}
        {refreshStopped && active && (
          <Button type="button" variant="outline" onClick={() => {
            setRefreshStopped(false);
            setRefreshKey((key) => key + 1);
          }}>{t("Check payment status")}</Button>
        )}
        {enabled && order && !isActive(order.status) && (
          <Button type="button" variant="outline" onClick={() => {
            attempt.current = null;
            setTradeNo(undefined);
            setOrder(undefined);
            setRefreshStopped(false);
          }}>{t("Start a new top-up")}</Button>
        )}
      </div>
    </section>
  );
}
