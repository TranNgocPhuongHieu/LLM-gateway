// @vitest-environment jsdom
import { render, screen, waitFor, cleanup } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { getSelf } from "@/lib/api";
import { Wallet } from "./index";
const mocks = vi.hoisted(() => ({
  history: vi.fn(),
  topupInfo: { enable_sepay_topup: true, enable_binance_topup: true } as Record<string, unknown>,
}));
vi.mock("@/lib/api", () => ({
  getSelf: vi.fn(async () => ({ success: true, data: { id: 7, quota: 456 } })),
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'vi' } }),
}));
vi.mock("./hooks", () => ({
  useTopupInfo: () => ({ topupInfo: mocks.topupInfo, loading: false }),
}));
vi.mock("@/components/layout", () => ({
  SectionPageLayout: Object.assign(
    ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
    {
      Title: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
      Content: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
    },
  ),
}));
vi.mock("./components/wallet-stats-card", () => ({
  WalletStatsCard: ({ user }: { user: { quota: number } | null }) => (
    <div>Balance: {user?.quota ?? "unknown"}</div>
  ),
}));
vi.mock("./components/sepay-topup", () => ({
  SepayTopup: ({ onPaid }: { onPaid: () => void }) => <button onClick={onPaid}>SePay paid</button>,
}));
vi.mock("./components/binance-usdt-topup", () => ({
  BinanceUsdtTopup: () => <div>USDT checkout</div>,
}));
vi.mock("./components/dialogs/billing-history-dialog", () => ({
  BillingHistory: ({ refreshKey }: { refreshKey: number }) => <section id='wallet-history'>Inline top-up history: {refreshKey}</section>,
}));
vi.mock('./hooks/use-billing-history', () => ({ useBillingHistory: mocks.history }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});
Object.defineProperty(window, 'matchMedia', { writable: true, value: () => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }) });

describe("wallet cleanup preserves supported payment paths", () => {
  it("keeps iDataRiver hidden by default and refreshes after a SePay payment", async () => {
    render(<Wallet />);
    await screen.findByText("Balance: 456");
    expect(getSelf).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Bank QR" })).toBeTruthy();
    expect(screen.getByTestId("topup-support").textContent).toBe(
      "Gặp vấn đề khi nạp tiền? Nhắn Telegram @tranhieu1310 kèm mã đơn.",
    );
    expect(screen.getByRole("link", { name: "Telegram @tranhieu1310" }).getAttribute("href")).toBe(
      "https://t.me/tranhieu1310",
    );
    expect(screen.queryByText(/Stripe|Alipay|WeChat/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "SePay paid" }));
    await waitFor(() => expect(getSelf).toHaveBeenCalledTimes(2));
    expect(screen.getByText('Inline top-up history: 1')).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "USDT" }));
    expect(screen.getByText("USDT checkout")).toBeTruthy();
  });
  it("offers iDataRiver only when allowed by the backend", async () => {
    const previous = mocks.topupInfo;
    mocks.topupInfo = { ...previous, enable_idatariver_topup: true, idatariver: { min_usd: 1, max_usd: 225, unit_price_usd: "1.04", surcharge_percent: "4", credits_per_usd: 26 } };
    try {
      render(<Wallet />);
      await userEvent.click(await screen.findByRole("button", { name: "Alipay" }));
      expect(screen.getByRole("button", { name: "Tạo đơn thanh toán" })).toBeTruthy();
      expect(screen.getByRole("button", { name: "Bank QR" })).toBeTruthy();
      expect(screen.getByRole("button", { name: "USDT" })).toBeTruthy();
    } finally {
      mocks.topupInfo = previous;
    }
  });
  it("hides the USDT tab when Binance top-up is unavailable", async () => {
    mocks.topupInfo = { enable_sepay_topup: true, enable_binance_topup: false };
    try {
      render(<Wallet />);
      await screen.findByText("Balance: 456");
      expect(screen.getByRole("button", { name: "Bank QR" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "USDT" })).toBeNull();
    } finally {
      mocks.topupInfo = { enable_sepay_topup: true, enable_binance_topup: true };
    }
  });
  it("does not render subscription purchasing", async () => {
    render(<Wallet />);
    await screen.findByText("Balance: 456");
    expect(screen.queryByText("Subscription Plans")).toBeNull();
  });
  it('renders SePay history inline with VND and credits, without admin controls for users', async () => {
    const refresh = vi.fn();
    mocks.history.mockReturnValue({
      records: [{ id: 1, user_id: 7, trade_no: 'SPfixture', payment_provider: 'sepay', payment_method: 'sepay_bank_transfer', amount: 100, money: 100000, status: 'pending', create_time: 1792500000, sepay: { credits: 100, amount_vnd: 100000 } }],
      total: 1, page: 1, pageSize: 10, keyword: '', loading: false, isAdmin: false,
      handlePageChange: vi.fn(), handlePageSizeChange: vi.fn(), handleSearch: vi.fn(), refresh,
    });
    const { BillingHistory } = await vi.importActual<typeof import('./components/dialogs/billing-history-dialog')>('./components/dialogs/billing-history-dialog');
    render(<BillingHistory refreshKey={3} />);
    expect(screen.getByRole('heading', { name: 'Top-up History' })).toBeTruthy();
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.getByText('100.000 VND')).toBeTruthy();
    expect(screen.getByText('100 credit')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Reconcile Payment' })).toBeNull();
    expect(mocks.history).toHaveBeenCalledWith({ refreshKey: 3, scope: 'self' });
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    expect(refresh).toHaveBeenCalledTimes(1);
    cleanup();
    mocks.history.mockReturnValue({ ...mocks.history.mock.results[0].value, isAdmin: true });
    render(<BillingHistory />);
    expect(screen.queryByRole('button', { name: 'Complete Order' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Reconcile Payment' })).toBeNull();
    expect(screen.getByText('SePay will verify this payment automatically after IPN confirmation.')).toBeTruthy();
  });
  it('shows USDT history in credits and USDT, quietly dims expired orders', async () => {
    mocks.history.mockReturnValue({
      records: [
        { id: 2, user_id: 12, trade_no: 'BNpaid', payment_provider: 'binance', payment_method: 'binance_usdt_BEP20', amount: 858, money: 780000, status: 'success', create_time: 1795188415, binance: { amount_usdt: '30.600000', payable_amount_usdt: '30.600000', network: 'BEP20', status: 'paid' } },
        { id: 3, user_id: 12, trade_no: 'BNexpired', payment_provider: 'binance', payment_method: 'binance_usdt_TRC20', amount: 260, money: 260000, status: 'expired', create_time: 1794996922, binance: { amount_usdt: '10.200001', network: 'TRC20', status: 'expired' } },
      ],
      total: 2, page: 1, pageSize: 10, keyword: '', loading: false, isAdmin: false,
      handlePageChange: vi.fn(), handlePageSizeChange: vi.fn(), handleSearch: vi.fn(), refresh: vi.fn(),
    });
    const { BillingHistory } = await vi.importActual<typeof import('./components/dialogs/billing-history-dialog')>('./components/dialogs/billing-history-dialog');
    const view = render(<BillingHistory />);
    expect(screen.getByText('858 credit')).toBeTruthy();
    expect(screen.getByText('260 credit')).toBeTruthy();
    expect(screen.queryByText(/6[.,]760/)).toBeNull();
    expect(screen.getByText('30,6 USDT')).toBeTruthy();
    expect(screen.getByText('USDT · BEP20')).toBeTruthy();
    expect(screen.getByText('USDT · TRC20')).toBeTruthy();
    expect(view.container.querySelectorAll('[data-inactive]')).toHaveLength(1);
    expect(view.container.querySelector('.text-red-600')).toBeNull();
  });
  it('offers no manual Complete Order action for pending USDT orders', async () => {
    mocks.history.mockReturnValue({
      records: [
        { id: 4, user_id: 12, trade_no: 'BNpending', payment_provider: 'binance', payment_method: 'binance_usdt_BEP20', amount: 260, money: 260000, status: 'pending', create_time: 1795188415, binance: { amount_usdt: '10.200001', network: 'BEP20', status: 'pending' } },
      ],
      total: 1, page: 1, pageSize: 10, keyword: '', loading: false, isAdmin: true,
      handlePageChange: vi.fn(), handlePageSizeChange: vi.fn(), handleSearch: vi.fn(), refresh: vi.fn(),
    });
    const { BillingHistory } = await vi.importActual<typeof import('./components/dialogs/billing-history-dialog')>('./components/dialogs/billing-history-dialog');
    render(<BillingHistory scope='all' />);
    expect(screen.getByText('260 credit')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Complete Order' })).toBeNull();
  });
});
