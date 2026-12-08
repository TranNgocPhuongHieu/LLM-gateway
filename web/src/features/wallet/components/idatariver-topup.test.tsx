// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { IDataRiverTopup } from "./idatariver-topup";

const api = vi.hoisted(() => ({ create: vi.fn(), read: vi.fn() }));
vi.mock("../api", () => ({
  createIDataRiverOrder: api.create,
  getIDataRiverOrder: api.read,
  isApiSuccess: (response: { success?: boolean }) => response.success,
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: "en" } }),
}));
const order = {
  trade_no: "IDR_abc", method: "wxpay", price_usd: "5.16", platform_fee_usd: "0.16",
  credits: 5, pay_amount: "38.25", pay_currency: "CNY", pay_url: "https://checkout.example/pay",
  status: "pending",
};

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

describe("iDataRiver fixed-credit checkout", () => {
  it("shows the API total unchanged before opening hosted checkout", async () => {
    api.create.mockResolvedValue({ success: true, data: order });
    api.read.mockResolvedValue({ success: true, data: order });
    render(<IDataRiverTopup enabled onPaid={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "WeChat Pay" }));
    fireEvent.click(screen.getByRole("button", { name: "Get payment total" }));

    expect((await screen.findByRole("link", { name: "Continue to payment" })).getAttribute("href")).toBe(order.pay_url);
    expect(screen.getByText("38.25 CNY")).toBeTruthy();
    expect(screen.getByTestId("receive-total").textContent).toContain("5");
    expect(screen.getByText(/Platform fee: 0.16 USD/)).toBeTruthy();
    expect(api.create).toHaveBeenCalledOnce();
    expect(api.create).toHaveBeenCalledWith("wxpay", expect.any(String));
  });

  it("reuses the same request ID after a lost response", async () => {
    api.create.mockRejectedValueOnce(new Error("disconnected")).mockResolvedValueOnce({ success: true, data: order });
    api.read.mockResolvedValue({ success: true, data: order });
    render(<IDataRiverTopup enabled onPaid={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Get payment total" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Get payment total" }));
    await screen.findByRole("link", { name: "Continue to payment" });
    expect(api.create.mock.calls[0]).toEqual(api.create.mock.calls[1]);
  });

  it("does not treat the return URL as proof of payment", async () => {
    api.read.mockResolvedValue({ success: true, data: { ...order, status: "review" } });
    const onPaid = vi.fn();
    render(<IDataRiverTopup resumeTradeNo={order.trade_no} enabled={false} onPaid={onPaid} />);
    expect(await screen.findByText("Needs administrator review")).toBeTruthy();
    expect(onPaid).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Get payment total" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Continue to payment" })).toBeNull();
  });

  it("refreshes the wallet only after the server reports credit", async () => {
    api.read.mockResolvedValue({ success: true, data: { ...order, status: "paid" } });
    const onPaid = vi.fn();
    render(<IDataRiverTopup resumeTradeNo={order.trade_no} enabled={false} onPaid={onPaid} />);
    await waitFor(() => expect(onPaid).toHaveBeenCalledOnce());
  });
});
