# 联枢 · RelayHub for Android（纯原生版）

基于 [yaojin-oline/relayhub](https://github.com/yaojin-oline/relayhub) 打造的 **Android 原生客户端 + 精简纯 Go REST 核心**，彻底移除 Web 前端与 WebView，采用 **Kotlin + Jetpack Compose + Material 3** 原生重构。

## 核心特性

- **100% Android 原生前端**：无 WebView、无内置 HTML/JS/React 前端；图表采用纯 Jetpack Compose `Canvas` 绘制。
- **侧边栏迁移至底部导航栏**：完整保留原侧边栏 6 个一级模块——**仪表盘、账号列表（带站点计数角标）、模型广场、调用记录、用量画像、设置**。
- **设置细则迁移至设置-顶部导航栏**：在「设置」页顶部使用原生 `ScrollableTabRow` 展示全部 6 项细则——**网络与验证、自动化与同步、模型与画像、域名规则、数据与备份、同步记录**（含未保存变更圆点提示）。
- **双模式后端运行**：
  - **本机内嵌 Go 核心（默认）**：将纯 Go（`CGO_ENABLED=0`）精简后端交叉编译为 `librelayhub.so` 打包进 `jniLibs`，由 `CoreEngineService` 前台服务拉起并监听 `127.0.0.1:8787`。
  - **远程 RelayHub 服务模式**：可在「设置 → 网络与验证」一键切换至 PC / NAS / 云端已部署的 RelayHub 实例（支持 Basic Auth）。
- **完整图标与视觉规范**：沿用联枢 Zinc + Precision Blue 深浅色设计系统，内置自适应矢量图标（Adaptive Icon）、多分辨率 PNG 桌面图标（`mdpi`–`xxxhdpi`）、顶栏品牌图标与前台服务单色通知图标。

## 目录结构

```text
relayhub-android/
├── go-core/                         # 精简后的纯 Go REST API 核心（无 Web UI / 无 WebView2）
│   ├── cmd/relayhub-android/        # Android 无头核心入口
│   ├── internal/                    # 复用上游 adapters / api / model / netx / secure / service / store
│   └── scripts/                     # Linux/macOS (.sh) & Windows (.ps1) 交叉编译脚本
├── app/
│   └── src/main/
│       ├── res/                     # 完整自适应矢量图标 + mdpi~xxxhdpi PNG 图标 + 通知栏图标
│       └── java/com/relayhub/android/
│           ├── data/                # Retrofit API、Kotlinx Serialization DTO、本地偏好与仓库
│           ├── service/             # CoreEngineManager & CoreEngineService 前台核心保活
│           └── ui/                  # Compose 主题、底部导航栏、原生图表与 6 大功能页
└── .github/workflows/build-android.yml  # GitHub Actions 一键自动编译 Go 核心 + 打包 APK
```

## 构建步骤

### 方式一：GitHub Actions 云端自动构建（推荐）

推送到 GitHub 后，打开仓库 **Actions → Build RelayHub Android APK → Run workflow**，自动编译 `arm64-v8a / armeabi-v7a / x86_64` 三个架构的 `librelayhub.so` 并生成可安装的 Debug APK。

### 方式二：本地构建

1. **编译 Android 纯 Go 核心**（需要 Go 1.26+，无需 CGO / NDK）：
   ```bash
   # Linux / macOS
   chmod +x go-core/scripts/build_android_core.sh
   ./go-core/scripts/build_android_core.sh
   ```
   ```powershell
   # Windows PowerShell
   .\go-core\scripts\build_android_core.ps1
   ```
2. **用 Android Studio 打开本项目根目录**（或使用 Gradle 8.10+ + JDK 17）：
   ```bash
   gradle assembleDebug
   ```
   生成的 APK 位于 `app/build/outputs/apk/debug/app-debug.apk`。

## 许可协议

本项目的原创部分采用 **MITNC-1.0（MIT + NO CLAUDE）**，详见 [`LICENSE`](LICENSE) 与 [`THIRD-PARTY.md`](THIRD-PARTY.md)。
