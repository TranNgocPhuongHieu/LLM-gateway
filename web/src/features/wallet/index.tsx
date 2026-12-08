/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useState, useEffect, useCallback } from "react";
import { useTranslation } from "react-i18next";

import { SectionPageLayout } from "@/components/layout";
import { normalizeInterfaceLanguage } from "@/i18n/languages";
import { getSelf } from "@/lib/api";
import { BillingHistory } from "./components/dialogs/billing-history-dialog";
import { WalletStatsCard } from "./components/wallet-stats-card";
import { SepayTopup } from "./components/sepay-topup";
import { BinanceUsdtTopup } from "./components/binance-usdt-topup";
import { IDataRiverTopup } from "./components/idatariver-topup";
import { TopupSupportNote } from "./components/topup-parts";
import { useTopupInfo } from "./hooks";
import type { UserWalletData } from "./types";

interface WalletProps {
  initialShowHistory?: boolean;
  iDataRiverTradeNo?: string;
}

export function Wallet(props: WalletProps) {
  const { t, i18n } = useTranslation();
  const vi =
    normalizeInterfaceLanguage(i18n.resolvedLanguage || i18n.language) === "vi";
  const [user, setUser] = useState<UserWalletData | null>(null);
  const [userLoading, setUserLoading] = useState(true);
  const [historyRefreshKey, setHistoryRefreshKey] = useState(0);
  const [topupTab, setTopupTab] = useState<"sepay" | "binance" | "idatariver">(
    props.iDataRiverTradeNo ? "idatariver" : "sepay",
  );
  const showHistory = () =>
    document
      .getElementById("wallet-history")
      ?.scrollIntoView({ behavior: "smooth", block: "start" });

  const { topupInfo } = useTopupInfo();
  const showIDataRiver = !!(topupInfo?.enable_idatariver_topup || props.iDataRiverTradeNo);

  // Fetch and refresh user data
  const fetchUser = useCallback(async () => {
    try {
      setUserLoading(true);
      const response = await getSelf();
      if (response.success && response.data) {
        setUser(response.data as UserWalletData);
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error("Failed to fetch user data:", error);
    } finally {
      setUserLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchUser();
  }, [fetchUser]);

  useEffect(() => {
    if (props.initialShowHistory) {
      showHistory();
    }
  }, [props.initialShowHistory]);

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t("Wallet")}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <div className="mx-auto flex w-full max-w-7xl flex-col gap-4 sm:gap-5">
          <WalletStatsCard user={user} loading={userLoading} />
          {user?.id ? (
            <div id="wallet-add-funds" className="scroll-mt-4 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex w-fit rounded-xl border bg-card p-1">
                  <button
                    type="button"
                    className={`rounded-lg px-5 py-2 text-sm font-semibold ${topupTab === "sepay" ? "bg-primary text-primary-foreground" : "text-muted-foreground"}`}
                    onClick={() => setTopupTab("sepay")}
                  >
                    {t("Bank QR")}
                  </button>
                  {topupInfo?.enable_binance_topup ? (
                    <button
                      type="button"
                      className={`rounded-lg px-5 py-2 text-sm font-semibold ${topupTab === "binance" ? "bg-primary text-primary-foreground" : "text-muted-foreground"}`}
                      onClick={() => setTopupTab("binance")}
                    >
                      USDT
                    </button>
                  ) : null}
                  {showIDataRiver && (
                    <button type="button"
                      className={`rounded-lg px-5 py-2 text-sm font-semibold ${topupTab === "idatariver" ? "bg-primary text-primary-foreground" : "text-muted-foreground"}`}
                      onClick={() => setTopupTab("idatariver")}
                    >
                      Alipay
                    </button>
                  )}
                </div>
                <TopupSupportNote vi={vi} />
              </div>
              {topupTab === "sepay" ? (
                <SepayTopup
                  userId={user.id}
                  onPaid={() => {
                    void fetchUser();
                    setHistoryRefreshKey((key) => key + 1);
                  }}
                />
              ) : topupTab === "binance" ? (
                <BinanceUsdtTopup
                  onPaid={() => {
                    void fetchUser();
                    setHistoryRefreshKey((key) => key + 1);
                  }}
                />
              ) : showIDataRiver ? (
                <IDataRiverTopup
                  enabled={!!topupInfo?.enable_idatariver_topup}
                  limits={topupInfo?.idatariver}
                  resumeTradeNo={props.iDataRiverTradeNo}
                  onPaid={() => {
                    void fetchUser();
                    setHistoryRefreshKey((key) => key + 1);
                  }}
                />
              ) : null}
            </div>
          ) : null}

          <BillingHistory refreshKey={historyRefreshKey} />
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  );
}
