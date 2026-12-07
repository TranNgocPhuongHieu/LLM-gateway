import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SepayTopup, sepayBonusPercent, validSepayAmount } from "./sepay-topup";

const mocks = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), admin: false }));
vi.mock("@/lib/api", () => ({ api: mocks }));
vi.mock("@/hooks/use-admin", () => ({ useIsAdmin: () => mocks.admin }));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ i18n: { language: "vi" } }),
}));
vi.mock("@/hooks/use-copy-to-clipboard", () => ({
  useCopyToClipboard: () => ({ copyToClipboard: vi.fn(), copiedText: null }),
}));
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  sessionStorage.clear();
  mocks.admin = false;
});

describe("inline SePay bank QR top-up", () => {
  it("validates the agreed credit range", () => {
    expect(validSepayAmount(10000)).toBe(true);
    expect(validSepayAmount(1000000)).toBe(true);
    expect(validSepayAmount(999)).toBe(false);
    expect(validSepayAmount(1500)).toBe(false);
    expect(sepayBonusPercent(99000)).toBe(0);
    expect(sepayBonusPercent(100000)).toBe(2.5);
    expect(sepayBonusPercent(150000)).toBe(2.5);
    expect(sepayBonusPercent(200000)).toBe(3.75);
    expect(sepayBonusPercent(500000)).toBe(5);
    expect(sepayBonusPercent(1000000)).toBe(7.5);
  });
  it("renders the new two-panel wallet layout", async () => {
    mocks.get.mockResolvedValue({
      data: { success: true, data: { enabled: true, bank_enabled: true } },
    });
    render(<SepayTopup userId={1} onPaid={() => {}} />);
    await screen.findByRole("button", { name: "Tạo mã QR" });
    expect(screen.getByText("Mã QR sẽ hiện ngay tại đây")).toBeTruthy();
    expect(screen.getByLabelText("Hoặc nhập số tiền khác (VND)")).toBeTruthy();
    expect(screen.getAllByText("100.000 VND").length).toBeGreaterThan(0);
    const support = screen.getByRole("link", { name: "Telegram @tranhieu1310" });
    expect(support.getAttribute("href")).toBe("https://t.me/tranhieu1310");
    expect(support.parentElement?.textContent).toBe(
      "Sau 10 phút vẫn chưa thấy cộng? Gửi mã đơn trong Lịch sử nạp qua Telegram @tranhieu1310.",
    );
  });
  it("labels only bonus presets, in credits, with the current tiers", async () => {
    mocks.get.mockResolvedValue({
      data: { success: true, data: { enabled: true, bank_enabled: true } },
    });
    render(<SepayTopup userId={1} onPaid={() => {}} />);
    await screen.findByRole("button", { name: "Tạo mã QR" });
    const preset = (label: string) =>
      screen.getByRole("button", { name: new RegExp(`(^|[^0-9.])${label} VND`) }).textContent;
    expect(preset("10\\.000")).toBe("10.000 VND");
    expect(preset("100\\.000")).toBe("Phổ biến100.000 VND+2 credit thưởng");
    expect(preset("200\\.000")).toBe("200.000 VND+7 credit thưởng");
    expect(preset("500\\.000")).toBe("500.000 VND+25 credit thưởng");
    expect(preset("1\\.000\\.000")).toBe("1.000.000 VND+75 credit thưởng");
    expect(screen.queryByText("Không có thưởng")).toBeNull();
  });
  it("defaults to 100k, formats typed amounts and hints the next tier", async () => {
    mocks.get.mockResolvedValue({
      data: { success: true, data: { enabled: true, bank_enabled: true } },
    });
    render(<SepayTopup userId={1} onPaid={() => {}} />);
    await screen.findByRole("button", { name: "Tạo mã QR" });
    const input = screen.getByLabelText("Hoặc nhập số tiền khác (VND)") as HTMLInputElement;
    expect(input.value).toBe("100.000");
    expect(screen.getByTestId("receive-total").textContent).toBe("102 credit");
    expect(screen.getByTestId("receive-breakdown").textContent).toBe("100 + 2 thưởng (+2,5%)");
    expect(screen.getByTestId("next-tier-hint").textContent).toBe(
      "Nạp thêm 100.000 VND để được thưởng 3,75% (+7 credit).",
    );
    fireEvent.change(input, { target: { value: "150.0a00" } });
    expect(input.value).toBe("150.000");
    expect(screen.getByTestId("receive-total").textContent).toBe("153 credit");
    fireEvent.change(input, { target: { value: "50000" } });
    expect(screen.getByTestId("receive-total").textContent).toBe("50 credit");
    expect(screen.getByTestId("next-tier-hint").textContent).toContain("Nạp thêm 50.000 VND");
    fireEvent.change(input, { target: { value: "1000000" } });
    expect(screen.queryByTestId("next-tier-hint")).toBeNull();
    fireEvent.change(input, { target: { value: "" } });
    expect(screen.getByTestId("receive-total").textContent).toBe("— credit");
    expect(screen.getByRole("alert").textContent).toContain("Nhập số tiền từ 10.000");
  });
  it("shows QR in the same page and polls for automatic credit", async () => {
    const onPaid = vi.fn();
    mocks.get.mockImplementation((path: string) =>
      Promise.resolve({
        data: {
          success: true,
          data: path.endsWith("/config")
            ? { enabled: true, bank_enabled: true }
            : { status: "paid", amount_vnd: 50000, credits: 50 },
        },
      }),
    );
    mocks.post.mockResolvedValue({
      data: {
        success: true,
        data: {
          flow: "bank",
          status: "pending",
          trade_no: "NAP" + "A".repeat(28),
          qr_url: "https://vietqr.app/img?bank=TPBANK",
          bank_code: "TPBANK",
          bank_account: "123456789",
          bank_holder: "FIXTURE USER",
          transfer_content: "NAP" + "A".repeat(28),
          amount_vnd: 50000,
          credits: 50,
        },
      },
    });
    render(<SepayTopup userId={1} onPaid={onPaid} />);
    const button = await screen.findByRole("button", { name: "Tạo mã QR" });
    fireEvent.click(button);
    expect(await screen.findByAltText("Mã QR chuyển khoản")).toBeTruthy();
    await waitFor(() =>
      expect(screen.getByText("Nạp thành công")).toBeTruthy(),
    );
    expect(onPaid).toHaveBeenCalledTimes(1);
  });
  it("does not enable checkout while SePay is unavailable", async () => {
    mocks.get.mockResolvedValue({
      data: { success: true, data: { enabled: false, bank_enabled: false } },
    });
    render(<SepayTopup userId={1} onPaid={() => {}} />);
    expect(
      (await screen.findByRole("button", { name: "Tạo mã QR" })).hasAttribute(
        "disabled",
      ),
    ).toBe(true);
    expect(
      screen.getByText(/chưa được bật hoặc chưa đủ cấu hình/),
    ).toBeTruthy();
    expect(mocks.post).not.toHaveBeenCalled();
  });
});
