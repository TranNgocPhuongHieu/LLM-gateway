import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Copy, Loader2 } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { SupportLink } from "./topup-parts";

type Network = "BEP20" | "TRC20";
type BonusTier = { min_usdt: string; max_usdt?: string; bonus_percent: string };
type ClaimResult = {
  status: "paid" | "review" | "confirming" | "not_found" | string;
  trade_no?: string;
  amount_usdt?: string;
  credits?: number;
  reason?: string;
};

// Pending claims are re-checked every 15 s for up to 5 minutes.
const RETRY_MS = 15000;
const MAX_RETRIES = 20;

// Binance amounts keep six decimal places server-side. For people reading the
// page, remove insignificant zeroes while preserving the exact value.
const formatUsdt = (value: string | number, locale: string) => {
  const raw = String(value).trim();
  const [integer, fraction = ""] = raw.split(".");
  const normalized = `${integer || "0"}.${fraction.replace(/0+$/, "")}`.replace(/\.$/, "");
  return locale.startsWith("vi") ? normalized.replace(".", ",") : normalized;
};

export function BinanceUsdtTopup({ onPaid }: { onPaid: () => void }) {
  const { t, i18n } = useTranslation();
  const [network, setNetwork] = useState<Network>("BEP20");
  const [config, setConfig] = useState<{
    min: string;
    rate: number;
    bonusTiers: BonusTier[];
    addresses: Record<string, string>;
  } | null>(null);
  const [txId, setTxId] = useState("");
  const [result, setResult] = useState<ClaimResult | null>(null);
  const [retries, setRetries] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const notified = useRef("");
  const vi = i18n.language.startsWith("vi");
  const locale = vi ? "vi-VN" : "en-US";
  const number = (value: string | number) => Number(value).toLocaleString(locale);
  const address = config?.addresses[network] ?? "";

  useEffect(() => {
    void api
      .get("/api/user/topup/info")
      .then(({ data }) => {
        const value = data?.data;
        if (!value) return;
        const addresses: Record<string, string> = value.binance_addresses ?? {};
        setConfig({
          min: value.binance_min_usdt ?? "10",
          rate: Number(value.binance_usdt_to_vnd) || 0,
          bonusTiers: Array.isArray(value.binance_bonus_tiers) ? value.binance_bonus_tiers : [],
          addresses,
        });
        const firstEnabled = (["BEP20", "TRC20"] as Network[]).find((item) => addresses[item]);
        if (firstEnabled) setNetwork(firstEnabled);
      })
      .catch(() => setError(t("Unable to load USDT configuration.")));
  }, [t]);

  async function claim(value: string, silent: boolean) {
    if (!silent) {
      setBusy(true);
      setError("");
      setResult(null);
      setRetries(0);
    }
    try {
      const response = await api.post("/api/user/binance/claim", { tx_id: value });
      if (!response.data?.success) {
        setResult(null);
        setError(response.data?.message ? t(response.data.message) : t("Unable to check the transaction. Please try again."));
        return;
      }
      const next = response.data.data as ClaimResult;
      setResult(next);
      if (next.status === "paid" && next.trade_no && notified.current !== next.trade_no) {
        notified.current = next.trade_no;
        onPaid();
      }
    } catch {
      if (!silent) setError(t("Unable to check the transaction. Please try again."));
    } finally {
      if (!silent) setBusy(false);
    }
  }

  const waiting = result?.status === "not_found" || result?.status === "confirming";
  useEffect(() => {
    if (!waiting || retries >= MAX_RETRIES) return;
    const timer = window.setTimeout(() => {
      setRetries((count) => count + 1);
      void claim(txId, true);
    }, RETRY_MS);
    return () => window.clearTimeout(timer);
    // claim reads the latest txId; re-arm only when the result or count changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [waiting, retries, result]);

  const tiers = config?.bonusTiers ?? [];
  const bonusTiers = tiers.filter((tier) => Number(tier.bonus_percent) > 0);
  const gaveUp = waiting && retries >= MAX_RETRIES;

  return (
    <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
      <section className="space-y-5 rounded-2xl border bg-card p-5 sm:p-7">
        <div>
          <h2 className="text-xl font-bold">{t("Top up with USDT")}</h2>
          <p className="mt-2 text-sm text-muted-foreground">
            {t("Send any amount of USDT to the address below, then enter the transaction ID to receive credits.")}
          </p>
          <p className="mt-1 text-sm text-muted-foreground" data-testid="usdt-rate">
            1 USDT = {config ? number(config.rate / 1000) : "—"} credit · {t("Minimum top-up")}{" "}
            {config?.min ?? "10"} USDT
          </p>
          {bonusTiers.length > 0 && (
            <p className="mt-1 text-sm text-muted-foreground" data-testid="usdt-bonus-tiers">
              {t("Bonus tiers")}:{" "}
              {bonusTiers
                .map((tier) => `${t("from")} ${formatUsdt(tier.min_usdt, locale)} USDT +${formatUsdt(tier.bonus_percent, locale)}%`)
                .join(" · ")}
            </p>
          )}
        </div>
        <div>
          <div className="mb-2 text-sm font-medium">{t("Transfer network")}</div>
          <div className="grid gap-3 sm:grid-cols-2">
            {(["BEP20", "TRC20"] as Network[]).map((item) => (
              <button
                key={item}
                type="button"
                disabled={!config?.addresses[item]}
                onClick={() => setNetwork(item)}
                className={`rounded-xl border p-4 text-left disabled:cursor-not-allowed disabled:opacity-50 ${network === item ? "border-primary ring-1 ring-primary" : "border-border"}`}
              >
                <div className="font-semibold">{item}</div>
                <div className="text-sm text-muted-foreground">
                  {item === "BEP20" ? "BNB Smart Chain" : "TRON"}
                </div>
              </button>
            ))}
          </div>
          <p className="mt-2 text-sm text-amber-500">
            {t("Sending on the wrong network may result in permanent loss.")}
          </p>
        </div>
        {address ? (
          <div className="flex flex-col items-center gap-4 sm:flex-row sm:items-start">
            <div className="rounded-xl bg-white p-3">
              <QRCodeSVG value={address} size={160} />
            </div>
            <div className="min-w-0 space-y-2 text-sm">
              <div className="text-muted-foreground">
                {t("Deposit address")} ({network})
              </div>
              <div className="flex items-start gap-1">
                <span className="break-all font-mono" data-testid="usdt-address">
                  {address}
                </span>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("Copy address")}
                  onClick={() => void navigator.clipboard?.writeText(address)}
                >
                  <Copy className="size-4" />
                </Button>
              </div>
              <p className="text-xs text-muted-foreground">
                {t("Credits are calculated from the amount actually received.")}
              </p>
            </div>
          </div>
        ) : (
          config && <p className="text-sm text-destructive">{t("Binance top-up is unavailable")}</p>
        )}
      </section>
      <section className="space-y-4 rounded-2xl border bg-card p-5 sm:p-7" aria-live="polite">
        <form
          className="space-y-3"
          onSubmit={(event) => {
            event.preventDefault();
            if (txId.trim()) void claim(txId.trim(), false);
          }}
        >
          <label className="block text-sm font-medium">
            {t("Transaction ID")}
            <Input
              className="mt-2 font-mono"
              value={txId}
              onChange={(event) => setTxId(event.target.value)}
              placeholder={t("Paste the TxID, a BscScan/Tronscan link, or the Binance internal transfer ID")}
            />
          </label>
          <Button type="submit" className="w-full" disabled={busy || !txId.trim() || !address}>
            {busy && <Loader2 className="mr-2 size-4 animate-spin" />}
            {t("I have sent it · Check now")}
          </Button>
          <p className="text-xs text-muted-foreground">
            {t("Where to find it: Binance → Wallet → Transaction history → Withdrawal → the transaction's TxID (internal transfers show “Off-chain transfer …”).")}
          </p>
        </form>
        {error && <p className="text-sm text-destructive">{error}</p>}
        {result && (
          <div className="rounded-xl border p-4 text-sm" data-testid="usdt-claim-result">
            {result.status === "paid" && (
              <>
                <p className="font-semibold text-success">{t("Credit added")}</p>
                <p className="mt-1">
                  {formatUsdt(result.amount_usdt ?? "0", locale)} USDT → +{number(result.credits ?? 0)} credit
                </p>
              </>
            )}
            {result.status === "review" && (
              <>
                <p className="font-semibold text-warning">{t("Waiting for administrator approval")}</p>
                <p className="mt-1">
                  {formatUsdt(result.amount_usdt ?? "0", locale)} USDT → +{number(result.credits ?? 0)} credit
                </p>
                {result.reason && <p className="mt-1 text-muted-foreground">{t(result.reason)}</p>}
                <p className="mt-2">
                  <SupportLink />
                </p>
              </>
            )}
            {result.status === "confirming" && !gaveUp && (
              <p className="flex items-center gap-2">
                <Loader2 className="size-4 animate-spin" />
                {t("Binance is still confirming this transaction. Checking again automatically…")}
              </p>
            )}
            {result.status === "not_found" && !gaveUp && (
              <p className="flex items-center gap-2">
                <Loader2 className="size-4 animate-spin" />
                {t("Transaction not found yet. Checking again automatically…")}
              </p>
            )}
            {gaveUp && (
              <>
                <p className="text-destructive">
                  {t("Still not found. Check the transaction ID, or send it to the admin for support.")}
                </p>
                <p className="mt-2">
                  <SupportLink />
                </p>
              </>
            )}
          </div>
        )}
      </section>
    </div>
  );
}
