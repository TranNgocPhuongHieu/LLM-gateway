import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BinanceUsdtTopup } from "./binance-usdt-topup";

const mocks = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
// react-i18next returns a stable t; an unstable mock would re-run effects forever.
const i18n = vi.hoisted(() => ({ t: (key: string) => key, i18n: { language: "vi" } }));
vi.mock("@/lib/api", () => ({ api: mocks }));
vi.mock("react-i18next", () => ({ useTranslation: () => i18n }));
vi.mock("qrcode.react", () => ({
  QRCodeSVG: ({ value }: { value: string }) => <div data-testid="qr">{value}</div>,
}));

const address = "0x00000000000000000000000000000000000000b1";
const tiers = [
  { min_usdt: "10", max_usdt: "20", bonus_percent: "0" },
  { min_usdt: "20", max_usdt: "50", bonus_percent: "10" },
  { min_usdt: "50", max_usdt: "100", bonus_percent: "15" },
  { min_usdt: "100", bonus_percent: "20" },
];
const topupInfo = {
  data: {
    success: true,
    data: {
      binance_min_usdt: "10",
      binance_max_usdt: "1000",
      binance_usdt_to_vnd: "26000",
      binance_bonus_tiers: tiers,
      binance_addresses: { BEP20: address },
    },
  },
};

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.useRealTimers();
});

async function submit(value: string) {
  fireEvent.change(screen.getByRole("textbox"), { target: { value } });
  fireEvent.click(screen.getByRole("button", { name: "I have sent it · Check now" }));
}

describe("USDT checkout", () => {
  it("shows the bare address in the QR without asking for an amount or a fee", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    mocks.get.mockResolvedValue(topupInfo);
    render(<BinanceUsdtTopup onPaid={() => {}} />);

    expect((await screen.findByTestId("qr")).textContent).toBe(address);
    expect(screen.getByTestId("usdt-address").textContent).toBe(address);
    expect(screen.getByTestId("usdt-rate").textContent).toBe("1 USDT = 26 credit · Minimum top-up 10 USDT");
    expect(screen.getByTestId("usdt-bonus-tiers").textContent).toBe(
      "Bonus tiers: from 20 USDT +10% · from 50 USDT +15% · from 100 USDT +20%",
    );
    expect(screen.queryByText(/fee/i)).toBeNull();
    expect((screen.getByRole("button", { name: "TRC20 TRON" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Copy address" }));
    expect(writeText).toHaveBeenCalledWith(address);
  });

  it("claims a transaction and reports the credited amount once", async () => {
    mocks.get.mockResolvedValue(topupInfo);
    mocks.post.mockResolvedValue({
      data: { success: true, data: { status: "paid", trade_no: "BN-1", amount_usdt: "20.040000", credits: 573 } },
    });
    const onPaid = vi.fn();
    render(<BinanceUsdtTopup onPaid={onPaid} />);
    await screen.findByTestId("qr");
    await submit(" Off-chain transfer 412345678 ");

    expect((await screen.findByTestId("usdt-claim-result")).textContent).toBe("Credit added20,04 USDT → +573 credit");
    expect(mocks.post).toHaveBeenCalledWith("/api/user/binance/claim", { tx_id: "Off-chain transfer 412345678" });
    expect(onPaid).toHaveBeenCalledTimes(1);
  });

  it("explains a claim held for administrator approval", async () => {
    mocks.get.mockResolvedValue(topupInfo);
    mocks.post.mockResolvedValue({
      data: {
        success: true,
        data: { status: "review", trade_no: "BN-2", amount_usdt: "50.000000", credits: 1495, reason: "on-chain transaction requires administrator approval" },
      },
    });
    const onPaid = vi.fn();
    render(<BinanceUsdtTopup onPaid={onPaid} />);
    await screen.findByTestId("qr");
    await submit("0xabc");

    expect((await screen.findByTestId("usdt-claim-result")).textContent).toBe(
      "Waiting for administrator approval50 USDT → +1.495 crediton-chain transaction requires administrator approvalTelegram @tranhieu1310",
    );
    expect(screen.getByRole("link", { name: "Telegram @tranhieu1310" }).getAttribute("href")).toBe(
      "https://t.me/tranhieu1310",
    );
    expect(onPaid).not.toHaveBeenCalled();
  });

  it("shows server errors such as a reused transaction", async () => {
    mocks.get.mockResolvedValue(topupInfo);
    mocks.post.mockResolvedValue({ data: { success: false, message: "this transaction was already used" } });
    render(<BinanceUsdtTopup onPaid={() => {}} />);
    await screen.findByTestId("qr");
    await submit("412345678");
    expect(await screen.findByText("this transaction was already used")).toBeTruthy();
    expect(screen.queryByTestId("usdt-claim-result")).toBeNull();
  });

  it("re-checks a transaction that Binance has not reported yet", async () => {
    mocks.get.mockResolvedValue(topupInfo);
    mocks.post
      .mockResolvedValueOnce({ data: { success: true, data: { status: "not_found" } } })
      .mockResolvedValueOnce({ data: { success: true, data: { status: "paid", trade_no: "BN-3", amount_usdt: "10", credits: 260 } } });
    const onPaid = vi.fn();
    render(<BinanceUsdtTopup onPaid={onPaid} />);
    await screen.findByTestId("qr");
    vi.useFakeTimers();
    await act(async () => {
      await submit("412345678");
    });
    expect(screen.getByTestId("usdt-claim-result").textContent).toBe(
      "Transaction not found yet. Checking again automatically…",
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15000);
    });
    expect(mocks.post).toHaveBeenCalledTimes(2);
    expect(screen.getByTestId("usdt-claim-result").textContent).toBe("Credit added10 USDT → +260 credit");
    expect(onPaid).toHaveBeenCalledTimes(1);
  });

  it("points to Telegram support once automatic re-checks give up", async () => {
    mocks.get.mockResolvedValue(topupInfo);
    mocks.post.mockResolvedValue({ data: { success: true, data: { status: "not_found" } } });
    render(<BinanceUsdtTopup onPaid={() => {}} />);
    await screen.findByTestId("qr");
    vi.useFakeTimers();
    await act(async () => {
      await submit("412345678");
    });
    expect(screen.queryByRole("link", { name: "Telegram @tranhieu1310" })).toBeNull();
    // Each re-check re-arms the next timer after React re-renders.
    for (let i = 0; i < 20; i++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(15000);
      });
    }
    expect(mocks.post).toHaveBeenCalledTimes(21);
    expect(screen.getByTestId("usdt-claim-result").textContent).toBe(
      "Still not found. Check the transaction ID, or send it to the admin for support.Telegram @tranhieu1310",
    );
    expect(screen.getByRole("link", { name: "Telegram @tranhieu1310" }).getAttribute("href")).toBe(
      "https://t.me/tranhieu1310",
    );
  });
});
