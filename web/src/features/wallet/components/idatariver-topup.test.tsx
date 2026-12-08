// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { IDataRiverTopup, idataRiverCredits } from "./idatariver-topup";

const api = vi.hoisted(() => ({ create: vi.fn(), read: vi.fn() }));
vi.mock("../api", () => ({
  createIDataRiverOrder: api.create,
  getIDataRiverOrder: api.read,
  isApiSuccess: (response: { success?: boolean }) => response.success,
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: "en" } }),
}));
const limits = { min_usd: 1, max_usd: 225, unit_price_usd: "1.04", surcharge_percent: "4", credits_per_usd: 26 };
const order = {
  trade_no: "IDR_abc", method: "alipay", amount_usd: 20, credits: 520, unit_price_usd: "1.04",
  price_usd: "20.80", surcharge_percent: "4", surcharge_usd: "0.80", payment_fee_percent: "6",
  payment_fee_usd: "1.25", total_usd: "22.05", exchange_rate: "7.1800", pay_amount: "158.32", pay_currency: "CNY",
  pay_url: "https://checkout.example/pay", status: "pending",
};

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

describe("iDataRiver Alipay checkout", () => {
  it("sends the chosen amount and shows the provider breakdown unchanged", async () => {
    api.create.mockResolvedValue({ success: true, data: order });
    api.read.mockResolvedValue({ success: true, data: order });
    render(<IDataRiverTopup enabled limits={limits} onPaid={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "20 USD" }));
    expect(screen.getByTestId("receive-total").textContent).toContain("520");
    expect(screen.getByText("20.80 USD")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Create payment" }));

    expect((await screen.findByRole("link", { name: "Pay with Alipay" })).getAttribute("href")).toBe(order.pay_url);
    const breakdown = screen.getByTestId("idatariver-breakdown").textContent;
    expect(breakdown).toContain("158.32 CNY");
    expect(breakdown).toContain("Alipay fee (6%)1.25 USD");
    expect(breakdown).toContain("Service surcharge (4%)0.80 USD");
    expect(breakdown).not.toContain("platform fee");
    expect(breakdown).toContain("1 USD ≈ 7.1800 CNY");
    expect(api.create).toHaveBeenCalledOnce();
    expect(api.create).toHaveBeenCalledWith("alipay", expect.any(String), 20);
  });

  it("previews USDT bonus tiers exactly like the server", () => {
    const tiered = {
      ...limits,
      rate_vnd: "26000",
      bonus_tiers: [
        { min_usdt: "10", max_usdt: "20", bonus_percent: "0" },
        { min_usdt: "20", max_usdt: "50", bonus_percent: "5" },
        { min_usdt: "50", max_usdt: "100", bonus_percent: "7.5" },
        { min_usdt: "100", bonus_percent: "10" },
      ],
    };
    // Same cases as service.TestIDataRiverCreditsUseUSDTBonusTiers.
    for (const [usd, total] of [[1, 26], [19, 494], [20, 546], [50, 1397], [99, 2767], [100, 2860], [225, 6435]]) {
      const q = idataRiverCredits(usd, tiered);
      expect(q.base + q.bonus).toBe(total);
    }
    render(<IDataRiverTopup enabled limits={tiered} onPaid={vi.fn()} />);
    expect(screen.getByText(/Bonus: from 20 USD \+5% · from 50 USD \+7.5% · from 100 USD \+10%/)).toBeTruthy();
    const input = screen.getByLabelText("Or enter another amount (USD)");
    fireEvent.change(input, { target: { value: "50" } });
    expect(screen.getByTestId("receive-total").textContent).toContain("1,397");
    fireEvent.change(input, { target: { value: "15" } });
    expect(screen.getByTestId("receive-total").textContent).toContain("390");
    expect(screen.getByTestId("next-tier-hint").textContent).toBe("Add 5 USD to get a 5% bonus (+26 credit).");
    fireEvent.change(input, { target: { value: "150" } });
    expect(screen.queryByTestId("next-tier-hint")).toBeNull();
  });

  it("accepts a custom amount and blocks values outside the limits", () => {
    render(<IDataRiverTopup enabled limits={limits} onPaid={vi.fn()} />);
    const input = screen.getByLabelText("Or enter another amount (USD)");
    fireEvent.change(input, { target: { value: "226" } });
    expect(screen.getByRole("alert").textContent).toContain("1 to 225");
    expect((screen.getByRole("button", { name: "Create payment" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(input, { target: { value: "37" } });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByTestId("receive-total").textContent).toContain("962");
  });

  it("reuses the same request ID after a lost response for the same amount", async () => {
    api.create.mockRejectedValueOnce(new Error("disconnected")).mockResolvedValueOnce({ success: true, data: order });
    api.read.mockResolvedValue({ success: true, data: order });
    render(<IDataRiverTopup enabled limits={limits} onPaid={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Create payment" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Create payment" }));
    await screen.findByRole("link", { name: "Pay with Alipay" });
    expect(api.create.mock.calls[0]).toEqual(api.create.mock.calls[1]);
  });

  it("does not treat the return URL as proof of payment", async () => {
    api.read.mockResolvedValue({ success: true, data: { ...order, status: "review" } });
    const onPaid = vi.fn();
    render(<IDataRiverTopup resumeTradeNo={order.trade_no} enabled={false} onPaid={onPaid} />);
    expect(await screen.findByText("Needs administrator review")).toBeTruthy();
    expect(onPaid).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Create payment" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Pay with Alipay" })).toBeNull();
  });

  it("refreshes the wallet only after the server reports credit", async () => {
    api.read.mockResolvedValue({ success: true, data: { ...order, status: "paid" } });
    const onPaid = vi.fn();
    render(<IDataRiverTopup resumeTradeNo={order.trade_no} enabled={false} onPaid={onPaid} />);
    await waitFor(() => expect(onPaid).toHaveBeenCalledOnce());
  });
});
