## FRP Multipath 2.4.5

FRP Multipath 为远程桌面等实时 TCP/UDP 应用提供多中继转发。访问端和发布端可通过多台独立中继并行传输。

### 同一目标的访问切换

同一个目标可同时服务多个访问端。每个访问端的 TCP 和 QUIC / UDP 分支使用各自独立的会话，发布端分别创建面向实际服务的连接。Windows RDP 在自己的协议层处理桌面交接及自动重连。

### 简化 TOML

发布端使用 `frpc.exe` 旁的 `frpc.toml`，Windows 访问端使用 `frpc-access.exe` 旁的 `frpc-access.toml`。解压后可直接运行。把多台中继写入各自的同一份 TOML。两端按程序名推断角色，可以省略 `version`、`role` 和中继显示名称。

```toml
[[relays]]
name = "中继 A"
endpoint = "relay-1.example.net:6500"

[[relays]]
udpAddress = "relay-2.example.net:6500"
tcpAddress = "relay-2.example.net:6501"

[[targets]]
name = "desktop"
localPort = 16388
credential = "REPLACE_DESKTOP_KEY"
```

这是访问端示例，应用连接 `127.0.0.1:16388`。发布端使用相同的目标名和密钥，远程桌面示例改填 `localPort = 3389`。发布端也可用 `local = "192.168.1.50:3389"` 指向局域网设备。把示例密钥替换为 frps 管理页生成的目标密钥，同一目标在两端和所有中继使用同一个值。

`endpoint` 同时启用 TCP / TLS 和 QUIC / UDP。端口不同时分别写 `udpAddress` 和 `tcpAddress`。只写 `udpAddress` 时仅使用 QUIC / UDP。

### Windows 访问端面板

- 双击 `frpc-access.exe`，也可以从系统托盘的「FRP 多中继连接」打开面板。
- 在「连接设置」添加、修改或移除中继。TCP 和 UDP 共用地址时，两个地址框填同一个值。点击「保存设置」写回当前 TOML。转发目标和密钥在 TOML 的 `[[targets]]` 中维护。
- 在「连接状态」上方选择本机转发目标，下方只显示它的分支。TCP 和 QUIC / UDP 共用该中继的显示名称。名称留空时各自显示 `IP:PORT`。关闭窗口后程序留在托盘，无本机转发时显示「待命」。

### frps 管理

在 **Proxies → Multi-Relay**，点击 **Copy [[relays]]** 获取当前中继的 TOML 配置。管理页还可查看 TCP/UDP 监听端口，以及生成、复制、查看、编辑和删除目标密钥。各中继独立维护。用 **Paste existing** 将同一目标的密钥录入其他中继。

增强版 frps 也可以在普通 FRP 控制端口接入官方 frpc，并使用 `frps.toml` 中的 `auth.token` 验证登录。

### 下载

- `FRP-Multipath-2.4.5.zip` 包含 Windows x64 访问端、发布端、Linux x64 和 Windows x64 中继，以及配置示例和部署指南。
- `FRP-Multipath-2.4.5-source.zip` 包含本次发布的源码。用 `SHA256SUMS.txt` 校验两个压缩包。

[README 与三端配置示例](https://github.com/ozil56/frp-multipath/blob/v2.4.5/README.md) · [部署指南](https://github.com/ozil56/frp-multipath/blob/v2.4.5/doc/multipath-setup.md) · [中继管理页说明](https://github.com/ozil56/frp-multipath/blob/v2.4.5/doc/multi-relay-management.md)
