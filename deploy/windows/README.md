# Windows 原生 Relay / Native Windows relay

Windows Server、Windows 10/11 可直接运行 `agy-relay.exe`。默认使用 ECDSA 自签名证书，支持 TLS 1.3，并通过 SPKI pin 认证服务器。公网 IP 可以直接作证书 SAN。

`agy-relay.exe` runs on Windows Server and Windows 10/11. It serves HTTPS and WSS directly with a self-signed ECDSA certificate, negotiates TLS 1.3 with capable clients, and authenticates the server through an SPKI pin. The certificate SAN can be a public IP address.

## 前台启动 / Run in the foreground

从仓库根目录运行。指定真实的公网 IP 或 DNS 名，下例使用文档地址。

Run from the repository root. Replace the documentation address with your relay’s public IP or DNS name.

```powershell
.\deploy\windows\start-relay.ps1 -PublicHost 203.0.113.42 -OpenFirewall
```

- `bin\agy-relay.exe` 缺失时会使用 Go 自动构建。已有二进制时可直接启动。
- `-OpenFirewall` 需要提升权限的 PowerShell，会为 Relay 程序打开监听端口。还需在 VPS 安全组开放 TCP 443，或在路由器把公网端口转发到这台机器。
- 默认公网端口和本地监听端口均为 443。端口映射场景可用 `-Port 443 -Listen '0.0.0.0:8443'`。只在受信任网络使用 `-PlainHttp`，该选项对外发布 HTTP 地址。
- 默认状态目录为 `.androidagy\relay`。初次启动生成的注册密钥位于 `enrollment.key`，证书、私钥及 pin 位于 `tls\`。使用 `-StateDir` 可指定其他目录。

- If `bin\agy-relay.exe` is absent, the launcher builds it with Go. An existing binary runs without Go.
- `-OpenFirewall` requires elevated PowerShell and allows the executable on its TCP listen port. Open TCP 443 in the VPS security group or forward the public port from your router to this PC.
- The public and local ports default to 443. Use `-Port 443 -Listen '0.0.0.0:8443'` when forwarding between different ports. Use `-PlainHttp` only on a trusted network. It advertises an HTTP URL.
- The default state directory is `.androidagy\relay`. On first launch it generates `enrollment.key`, the TLS certificate and key, and `tls\pin.txt`. Use `-StateDir` to choose another directory.

## Bridge 连接 / Connect the Bridge

Relay 启动时会打印 WebSocket 地址与 SPKI pin。通过可信的方式，将 `relayWs`、`enrollmentKey` 和 `tlsPin` 填入 Bridge 电脑的 `.androidagy\vps.json`，可参考 [配置示例](../vps.example.json)。也可在启动 Relay 时指定 `-WriteBridgeConfig 'C:\path\to\vps.json'`，生成包含注册密钥的配置文件。把文件放到 Bridge 电脑的 `.androidagy\vps.json`，并限制文件访问权限。

Relay logs the WebSocket URL and SPKI pin at startup. Transfer `relayWs`, `enrollmentKey`, and `tlsPin` over a trusted channel to `.androidagy\vps.json` on the Bridge PC using the [example](../vps.example.json). To export these values from the launcher, pass `-WriteBridgeConfig 'C:\path\to\vps.json'`. Restrict access to this file because it contains the enrollment key.

```powershell
.\scripts\start-vps.ps1
```

在 AndroidAgy 中扫描 Bridge 配对二维码。二维码中的 `sha256/…` pin 会在连接中校验服务器证书，证书的 SAN 必须与公网地址一致。证书更新导致 pin 变化时，更新 Bridge 配置并重新配对手机。

Scan the Bridge pairing QR in AndroidAgy. The `sha256/…` pin in the QR verifies the relay’s public key, and the certificate SAN must match the public address. If replacing the certificate changes the pin, update the Bridge configuration and pair phones again.

## 开机自启 / Run at startup

停止前台进程，再从提升权限的 PowerShell 安装。脚本复制二进制到 `%ProgramFiles%\AndroidAgy`，注册并启动隐藏的 `AndroidAgyRelay` 计划任务。任务以 Local Service 身份运行，开机启动，失败时每分钟自动重试，最多 20 次。

Stop the foreground process and run the installer in elevated PowerShell. It copies the binary to `%ProgramFiles%\AndroidAgy`, registers and starts the hidden `AndroidAgyRelay` scheduled task, and runs the task at startup as Local Service. Windows retries once a minute after a failure, up to 20 times.

```powershell
.\deploy\windows\install-windows-service.ps1 -PublicHost 203.0.113.42 -OpenFirewall
Get-ScheduledTaskInfo -TaskName AndroidAgyRelay
```

计划任务默认使用 `%ProgramData%\AndroidAgy\relay`。从前台部署迁移时，停止源进程和目标任务，复制整个状态目录的内容并让文件继承目标目录的权限，再启动任务。使用自定义 `-StateDir` 或保留源 ACL 的工具时，确认 Local Service（SID `S-1-5-19`）能修改目录及现有文件，包括 `enrollment.key` 和 `tls\` 下的证书和私钥。限制其他非管理账户的访问。

The task uses `%ProgramData%\AndroidAgy\relay` by default. To migrate an existing foreground relay, stop the source process and destination task, copy the entire state directory with files inheriting the destination permissions, then start the task. For a custom `-StateDir` or a copy that preserves source ACLs, grant Local Service (SID `S-1-5-19`) Modify access to the directory and existing files, including `enrollment.key` and the certificate and key under `tls\`. Restrict access for other non-administrative accounts.

更新时重新运行 `.\scripts\build-backend.ps1` 和安装脚本，沿用相同的状态目录。备份或迁移整个目录，以保留配对设备、注册密钥、TLS 私钥和 pin。

To update, run `.\scripts\build-backend.ps1` and rerun the installer with the same state directory. Back up or migrate the entire state directory to preserve paired devices, enrollment credentials, the TLS key, and its pin.

```powershell
.\deploy\windows\uninstall-windows-service.ps1
```

卸载脚本停止并移除计划任务。保留的状态目录可供重新安装使用；如果不再部署，按需删除安装文件及 Windows 防火墙规则。

The uninstaller stops and removes the scheduled task. The state directory remains available for reinstall. Remove the installed files and Windows Firewall rule if you are retiring the deployment.
