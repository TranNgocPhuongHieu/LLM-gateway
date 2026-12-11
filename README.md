# LLM Gateway

LLM Gateway là một cổng API AI tự host. Bạn đặt nó trước các nhà cung cấp mô
hình (OpenAI, Anthropic, Gemini và các dịch vụ tương thích), phát API key cho
người dùng, còn gateway lo phần còn lại: xác thực, chọn kênh upstream, chuyển
đổi định dạng request/response, ghi log và trừ credit theo bảng giá bạn cấu
hình.

Dự án là bản fork thu gọn của [new-api](https://github.com/QuantumNous/new-api),
có thêm nạp tiền qua SePay, khuyến mãi, kiểm tra quota upstream và dashboard
hoạt động.

## Tính năng chính

- **Một endpoint, nhiều giao thức.** Client gọi theo chuẩn OpenAI
  (`/v1/chat/completions`, `/v1/responses`), Anthropic (`/v1/messages`) hoặc
  Gemini; gateway chuyển sang giao thức của kênh upstream. Có cả embeddings,
  rerank, audio, image và OpenAI Realtime.
- **Điều phối kênh.** Chia request theo group, priority và weight; một kênh có
  thể chứa nhiều key. Kênh lỗi trước khi trả output thì request được thử lại
  trên kênh khác. Request đã trả một phần output thì không gửi lại, để client
  không nhận câu trả lời trùng.
- **Credit và bảng giá.** Giá theo input, output, cache-read, cache-write, theo
  request hoặc theo bậc. Chi phí được giữ trước khi gọi và quyết toán theo số
  token thực tế.
- **Người dùng và bảo mật.** Đăng ký/đăng nhập, 2FA, passkey, xác minh lại cho
  thao tác nhạy cảm; phân quyền người dùng, admin và root.
- **Nạp tiền và khuyến mãi.** Nạp qua QR ngân hàng (SePay) và USDT; khuyến mãi
  cộng thêm credit khi nạp hoặc giảm giá theo model, có thời gian hiệu lực.
- **Dashboard.** Tổng quan chi tiêu và lỗi, biểu đồ theo model và người dùng,
  nhật ký từng request. Root có thêm tab Lợi nhuận: doanh thu, giá vốn upstream
  và lãi theo ngày, nguồn bán, kênh và model.

## Chạy nhanh bằng Docker

```sh
docker build -t llm-gateway .
docker run -d --name llm-gateway -p 3000:3000 \
  -v "$PWD/data:/data" \
  -e SESSION_SECRET="$(openssl rand -hex 32)" \
  llm-gateway
```

Mở <http://localhost:3000>; lần đầu, trang thiết lập sẽ yêu cầu tạo tài khoản
root. Không cấu hình database thì gateway dùng SQLite tại `data/one-api.db`.

Tiếp theo, trong giao diện quản trị:

1. Thêm kênh ở `/channels`: base URL và API key của nhà cung cấp.
2. Đặt giá model ở `/price-management`.
3. Tạo API key ở `/keys`, rồi gọi thử:

```sh
curl http://localhost:3000/v1/chat/completions \
  -H "Authorization: Bearer <API key>" \
  -H "Content-Type: application/json" \
  -d '{"model": "<tên model>", "messages": [{"role": "user", "content": "Xin chào"}]}'
```

## Cấu hình

Toàn bộ biến môi trường có trong [.env.example](.env.example). Các biến hay
dùng:

| Biến | Ý nghĩa |
|---|---|
| `SESSION_SECRET` | Khoá ký phiên đăng nhập. Đặt một chuỗi ngẫu nhiên cố định; nếu thay đổi, mọi phiên đăng nhập sẽ mất. |
| `SQL_DSN` | Kết nối PostgreSQL hoặc MySQL. Bỏ trống để dùng SQLite (`SQLITE_PATH`). |
| `LOG_SQL_DSN` | Database riêng cho log (tuỳ chọn). |
| `REDIS_CONN_STRING` | Redis cho cache và rate limit (tuỳ chọn, nên có khi chạy thật). |
| `SESSION_COOKIE_SECURE`, `SESSION_COOKIE_TRUSTED_URL` | Đặt `true` và khai báo domain khi chạy sau HTTPS. |
| `TRUSTED_PROXIES` | Địa chỉ reverse proxy được tin cậy, hoặc `none`. |
| `PORT` | Cổng lắng nghe, mặc định `3000`. |

Khi chạy thật, nên dùng PostgreSQL và Redis, đặt gateway sau reverse proxy có
HTTPS và bật `SESSION_COOKIE_SECURE=true`.

`GET /healthz` cho biết tiến trình còn sống; `GET /readyz` kiểm tra database,
Redis và trạng thái khởi động. Hai endpoint này không thay cho kiểm tra nghiệp
vụ.

## Phát triển

Cần Go `>= 1.26` và Bun `1.4.0` (đúng phiên bản trong `Dockerfile`).

```sh
# Backend, từ thư mục gốc repo
go run .

# Frontend, ở terminal khác
cd web
bun install --frozen-lockfile
bun run dev
```

Khi `FRONTEND_BASE_URL` để trống, backend phục vụ bản frontend đã build; khi có
giá trị, các route web chuyển hướng sang địa chỉ đó (ví dụ dev server).

### Kiểm tra

```sh
# Backend
go test ./...
(cd relaykit && go test ./...)

# Frontend
cd web
bun run build:check     # typecheck + build
npx vitest run          # chạy bằng Node, như CI
bun run lint
```

CI chạy test backend, relaykit, typecheck/build và vitest cho mọi pull request.

### Cấu trúc thư mục

```text
controller/   HTTP handler
router/       đăng ký route API, relay và web
middleware/   xác thực, phân quyền, rate limit, audit
service/      chọn kênh, chuyển đổi, quota, billing, thanh toán
model/        model GORM và truy vấn
relay/        adaptor cho từng nhà cung cấp, retry và stream
relaykit/     module Go riêng: DTO và chuyển đổi giao thức
setting/      cấu hình hệ thống, giá và tỉ lệ
web/          frontend React + TanStack Router, tiếng Việt và tiếng Anh
ops/          tài liệu vận hành và deploy
```

Bản đồ code chi tiết cho người đóng góp và AI agent nằm trong
[AGENTS.md](AGENTS.md).

### Lưu ý khi sửa code

- Route API, JSON key, cột database, định dạng relay và key trong
  `web/src/i18n/locales/vi.json` là contract: đổi một bên thì phải kiểm tra cả
  backend, frontend và test liên quan.
- Khi khởi động, gateway tự migrate schema và chạy job nền. Đừng trỏ bản đang
  thử nghiệm vào database production.

## Vận hành

Ghi chú cho bản đang chạy thật (deploy, quy ước credit, kiểm tra quota
upstream, dashboard) nằm trong [ops/DEPLOY.md](ops/DEPLOY.md) và
[ops/OPERATIONS.md](ops/OPERATIONS.md).

## Giấy phép

Dự án dùng giấy phép [GNU Affero General Public License v3.0](./LICENSE). Bản
sửa đổi có giao diện phải giữ thông báo ghi công frontend và liên kết tới dự án
gốc <https://github.com/QuantumNous/new-api>, vốn phát triển từ
[One API](https://github.com/songquanpeng/one-api) (MIT). Nếu tổ chức của bạn
không chấp nhận AGPLv3, hãy đọc `LICENSE` trước khi phân phối.
