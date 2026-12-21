# 第三方组件与许可 / Third-Party Components & Licenses

联枢（RelayHub）的原创部分采用 [MITNC-1.0](LICENSE)。第三方代码仍按各自的许可发布。
下表列出本项目直接依赖或按许可要求需要署名的第三方项目。**每项的最终条款以其原仓库 `LICENSE` 为准**；若本表与上游不一致，以上游为准。

---

## 1. 前端代码来源（重要署名）

### New API · 模型广场前端
- 用途：`web/plaza/` 是 New API `features/pricing` 模型广场页面的**本地副本**，接口层已改写为 RelayHub 的 `GET /api/plaza/pricing`；构建产物 `web/plaza-dist/` 通过 `go:embed` 内嵌进二进制。
- 原项目：New API（`github.com/Calcium-Ion/new-api`），MIT License。
- 说明：该目录中的原始代码版权归 New API 作者所有，本项目在其基础上做了接口迁移与样式调整；分发时保留原始版权与许可声明。
- 若你二次分发本项目，请同时保留 New API 的 `LICENSE` 与版权声明。

### 参考实现（未直接复制代码）
- **new-api**、**sub2api**：作为接口形态、字段语义与业务流程的参考，用于适配器（`internal/adapters/`）的实现。参考用的源码包不参与编译。

---

## 2. Go 依赖（编译进二进制）

| 组件 | 用途 | 许可 |
| --- | --- | --- |
| `github.com/bogdanfinn/tls-client` | uTLS 浏览器指纹模拟 | BSD-3-Clause |
| `github.com/bogdanfinn/fhttp` | 与 tls-client 配套的 HTTP 客户端 | BSD-3-Clause |
| `github.com/bogdanfinn/utls` | TLS 指纹 | BSD-3-Clause |
| `github.com/go-rod/rod` | 驱动本机 Chrome / Edge | MIT |
| `github.com/go-rod/stealth` | 反自动化特征检测 | MIT |
| `github.com/jchv/go-webview2` | Windows 原生 WebView2 窗口 | MIT |
| `modernc.org/sqlite` | 纯 Go SQLite（免 CGO） | BSD-3-Clause |
| `golang.org/x/crypto`、`x/net`、`x/sync`、`x/sys`、`x/text` | 标准扩展库 | BSD-3-Clause |
| `github.com/google/uuid` | UUID | BSD-3-Clause |
| `github.com/dustin/go-humanize` | 数值人类可读化 | MIT |
| `github.com/klauspost/compress` | 压缩 | BSD-3-Clause / MIT（混合） |
| `github.com/andybalholm/brotli` | Brotli 解码 | MIT |
| `github.com/cloudflare/circl` | 密码学原语 | BSD-3-Clause |
| `github.com/quic-go/*`、`github.com/Dharmey747/quic-go-utls` | HTTP/3 与 uTLS 结合 | MIT |

> 完整依赖树见 `go.mod` / `go.sum`。

---

## 3. 前端依赖（仅在构建时使用，产物内嵌）

| 组件 | 用途 | 许可 |
| --- | --- | --- |
| React / React DOM | UI 框架 | MIT |
| Vite | 构建工具 | MIT |
| TypeScript | 类型系统 | Apache-2.0 |
| Tailwind CSS | 样式工具链 | MIT |
| `@tanstack/react-query` | 数据请求与缓存 | MIT |
| `zustand` | 状态管理 | MIT |
| `i18next` / `react-i18next` | 国际化 | MIT |
| `@base-ui/react` | 无障碍基础组件 | MIT |
| `lucide-react` | 图标 | ISC |
| `@lobehub/icons` | 模型厂商图标 | MIT |
| `@hugeicons/*` | 图标 | 见上游（免费版 MIT） |
| `class-variance-authority`、`clsx`、`tailwind-merge` | 样式组合工具 | MIT |

控制台（`web/static/`）为原生 HTML / CSS / JS，另内置 **ECharts**（Apache-2.0）用于图表。

---

## 4. Cloudflare 挑战求解（`tools/cfsolve/`）

- 内容：`tools/cfsolve/challenge`（求解器二进制）与 `tools/cfsolve/profiles/`（按浏览器指纹组织的解算样本数据）。
- 用途：在无浏览器可用或 Rod 失败时，作为完成 Cloudflare / Turnstile 挑战的后备路径。
- 来源说明：该工具为可独立运行的二进制，仓库内未附其源代码与许可文件；**其版权与许可归原作者所有，以其随附条款为准**。若你在本项目基础上再分发，请自行确认该二进制的来源与许可，或将其从发行包中移除（移除后仅影响 Turnstile 自动求解的后备路径，其余功能不受影响）。
- 另：项目支持可选的 **FlareSolverr**、**2Captcha**、**CapSolver** 作为第三方后备服务，这些为外部服务，按其各自服务条款使用，代码不随本项目分发。

---

## 5. 其它

- 站点适配涉及的 new-api / one-api / sub2api 项目名称与接口，商标与版权归各自所有者。
- 本项目与上述任何上游项目**没有官方关联**，也未获得其背书。

---

## 鸣谢 / Acknowledgements

- **New API** —— 模型广场前端的直接来源，也是本项目适配器最重要的接口参考。
- **one-api** —— 中转站接口形态的起点，生态里几乎所有实现都受其影响。
- **sub2api** —— 提供另一套字段语义，让适配层更通用。
- **tls-client / utls / fhttp（bogdanfinn）** —— 让 Go 也能像浏览器一样谈 TLS。
- **go-rod / stealth** —— 让"用本机真浏览器过 Turnstile"成为可能，且不需要打包 Chromium。
- **modernc.org/sqlite** —— 纯 Go SQLite，`CGO_ENABLED=0` 的单二进制得以成立。
- **go-webview2** —— Windows 下无需 Electron 也能有原生窗口。
- **Cloudflare 挑战求解器与 profile 作者** —— `tools/cfsolve` 的解算样本来自这一方向上的公开积累。
- **ECharts、React、Tailwind、Vite 及所有开源作者** —— 本项目的地基。
