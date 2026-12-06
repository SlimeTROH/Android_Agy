# AndroidAgy

[![MIT License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
![Android 8.0+](https://img.shields.io/badge/Android-8.0%2B-3DDC84)
![Go 1.24+](https://img.shields.io/badge/Go-1.24%2B-00ADD8)

AndroidAgy 是 Antigravity 的 Android 远程客户端。在手机上查看和接续 PC 会话，跟踪任务进度、审批工具调用，并在手机和工作区之间传输文件。

**English summary.** Control Antigravity sessions from a native Android app. Connect over LAN or through a shared, self-hosted relay. QR pairing distributes a separate end-to-end encryption key for each PC and works without Google Play Services.

- [功能](#功能)
- [快速开始](#快速开始)
- [Antigravity 自动启动插件](#antigravity-自动启动插件)
- [构建](#构建)
- [目录结构](#目录结构)

## 功能

- 桌面和手机创建的会话统一显示，支持按项目分组；实时流式逐字展示回复，空闲时可切换模型、思考强度、执行模式和审批策略。
- 查看实时与累计 Token 用量，准确显示上下文占用比例、缓存命中率与输出速率（tok/s）。
- 用 **/** 打开指令面板，搜索内置指令和 PC 上的插件、技能。
- 双向传输图片和文件，单个文件限 20 MiB。可浏览 PC 工作区，在手机预览、保存或分享。
- 公网中转支持 TLS 1.3 与 SPKI 证书公钥固定。原生 Relay 可为 IP 或域名生成自签名证书。
- 独立主机密钥保护会话、截图和双向文件。多人可共用一个 Relay，手机也可连接不同 Relay 上的多台 PC。
- 扫码配对使用 CameraX 和 ZXing，无需 Google Play Services 或 ML Kit。开启后台监控后可接收审批和任务完成通知。

## 快速开始

> **开箱即用**：可直接从 GitHub [Releases](../../releases) 下载预编译的 `AndroidAgy-v1.0.0.apk` 与 `AndroidAgy-windows-v1.0.0.zip`（含 `agy-bridge.exe`、`agy-relay.exe`、一键部署脚本与 Antigravity 插件），无需本机安装 Go 或 Android SDK。

在运行 Antigravity 的 PC 上确保已登录的 `agy` 命令在 PATH 上。将 APK 安装到 Android 8.0+ 手机（也可用 USB 安装）：

~~~powershell
adb install -r .\dist\AndroidAgy-release.apk
~~~

推荐安装下方 **Antigravity 自动启动插件**：在 Antigravity 侧边栏打开 **手机远程**，即可在插件面板内直接切换「局域网直连 / 公网加密中转」、填写中转地址与密钥并保存，随后直接在插件面板内展示二维码扫码配对（也支持浏览器访问 [本地配对页](http://127.0.0.1:8788/pair)）。

### 1. 局域网直连

将手机和 PC 接入同一可信局域网。在 PC 上从仓库根目录运行下列命令。如果 Windows 防火墙提示，请允许专用网络访问 TCP 8787。

~~~powershell
.\scripts\start-direct.ps1 -Workspace 'C:\path\to\your-project'
~~~

### 2. Windows 原生加密中转

在公网 Windows 主机上用实际 IP 或域名替换下例的文档地址，然后运行下列命令。**-OpenFirewall** 需要提升权限；服务器提供商的安全组和 NAT 端口转发也需允许目标 TCP 端口。

~~~powershell
.\deploy\windows\start-relay.ps1 -PublicHost 203.0.113.42 -OpenFirewall -WriteBridgeConfig .\.androidagy\vps.json
~~~

通过可信渠道将服务器生成的配置复制到 Antigravity PC 仓库中的 **.androidagy/vps.json**。该配置含注册密钥，须私下保存。然后在 Antigravity PC 上运行 Bridge 并扫码。

~~~powershell
.\scripts\start-vps.ps1 -Workspace 'C:\path\to\your-project'
~~~

保持 Relay 状态目录，重启后会复用证书和注册密钥。Windows Server 和 Windows 10/11 的计划任务、网络及迁移说明见 [Windows Relay 指南](deploy/windows/README.md)。

### 3. Linux VPS 中转

有公网域名时，可由 Caddy 管理 HTTPS/WSS。将域名指向 VPS，放行 TCP 80 和 443，设置 **AGY_RELAY_DOMAIN** 与随机生成的 **AGY_RELAY_ENROLLMENT_KEY**，然后在服务器运行 Compose。

~~~sh
docker compose -f deploy/linux/docker-compose.yml up -d --build
~~~

在 Antigravity PC 上，将同一注册密钥和 **wss://relay.example.com/ws/host** 配置到私有的 **.androidagy/vps.json**，再运行 **.\scripts\start-vps.ps1**。可参考 [配置模板](deploy/vps.example.json)。独立二进制与 systemd 的安装步骤、无域名原生加密部署及协议详见 [架构与部署](docs/ARCHITECTURE.md#build-and-operate)。

### 4. 共享公网 Relay

在 Relay 服务器启动时加上 `--open-enrollment --max-hosts 10000`，按部署方式配置 HTTPS。把启动日志中的 `agy-relay://v1?...` 链接发给 PC 用户。用户在运行 Antigravity 的电脑上启动：

~~~powershell
.\agy-bridge.exe --relay-link '<复制的 Relay 链接>'
~~~

在电脑打开本地配对页 `http://127.0.0.1:8788/pair`，用手机扫码或粘贴私密配对链接。升级 Bridge 后，请重新扫码来获取这台 PC 的加密密钥。Relay 链接可共享，配对二维码和 `agy-pair://` 链接应私下传递。协议和配额见 [共享 Relay 与端到端加密](docs/ARCHITECTURE.md#shared-relays-and-end-to-end-encryption)。

## Antigravity 自动启动插件

安装 Node.js 并把 **node** 加入 PATH。从仓库根目录（或解压后的 Release 目录）运行以下命令，再重启 Antigravity：

~~~powershell
.\scripts\install-plugin.ps1
~~~

安装完成后：
- 每次启动 Antigravity 会自动在后台拉起并守护 `agy-bridge.exe`；
- 在侧边栏打开 **手机远程**（或在对话中输入 `/phone`），切换到 **连接配置** 标签即可直接配置局域网直连或公网加密中转（地址、Enrollment Key、TLS 1.3 指纹与工作区目录），保存后自动重连并在 **扫码配对** 标签内直接展示实时二维码。移动目录后重新运行安装脚本即可更新路径。

## 构建

在 Windows 上从仓库根目录运行以下命令。后端构建输出 Windows Relay、Bridge 和 Linux amd64 Relay。Android 工具链脚本安装可移植的 JDK 17 与 Android SDK 35，可通过 **-ToolchainRoot** 指定安装目录，并为两个 Android 脚本使用同一目录。

~~~powershell
.\scripts\build-backend.ps1
.\scripts\setup-android-toolchain.ps1
.\scripts\build-android.ps1
~~~

Android 构建运行单元测试与本地 Bridge 集成测试，签名并验证 **dist/AndroidAgy-debug.apk** 和 **dist/AndroidAgy-release.apk**。集成测试需要 PC 上可运行的 agy。首次发布后请私下备份 **android/keystore/**，后续构建复用签名身份，便于原位升级。

## 目录结构

~~~text
android/               Kotlin / Jetpack Compose 客户端
cmd/bridge/            PC Bridge 入口
cmd/relay/             独立 Relay 入口
internal/              中转、认证、会话和引擎实现
pkg/protocol/          Wire protocol 公共类型
deploy/linux/          Docker Compose、Caddy 和 systemd
deploy/windows/        Windows 加密 Relay 启动与计划任务
plugin/android-agy/    Antigravity 自动启动及配对面板
scripts/               构建、启动和插件安装
docs/                  架构、协议与部署
~~~

欢迎贡献。提交前请阅读 [贡献指南](CONTRIBUTING.md)。本项目使用 [MIT License](LICENSE)。
