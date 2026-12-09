## FRP Multipath 2.4.2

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

### frps 管理与升级

启用 **Proxies → Multi-Relay** 后，可以查看 TCP/UDP 监听端口、复制 `[[relays]]`，以及生成、复制、查看、编辑和删除目标密钥。各中继独立维护。用 **Paste existing** 将同一目标的密钥录入其它中继。

v2.4.2 可直接读取 v2.4.0 和 v2.4.1 的端点配置。v2.4.0 访问端升级时，将 `rdp-race.toml` 放在新程序旁并改名为 `frpc-access.toml`，也可通过 `-c` 指定旧文件。增强版 frps 沿用普通 FRP 的控制端口和 `auth.token`，保持对官方 frpc 的兼容。

### 下载

- `FRP-Multipath-2.4.2.zip` 包含 Windows x64 访问端、发布端、Linux x64 和 Windows x64 中继，以及配置示例和部署指南。
- `FRP-Multipath-2.4.2-source.zip` 包含 v2.4.2 标签对应的源码。用 `SHA256SUMS.txt` 校验两个压缩包。

[README 与三端配置示例](https://github.com/ozil56/frp-multipath/blob/v2.4.2/README.md) · [部署指南](https://github.com/ozil56/frp-multipath/blob/v2.4.2/doc/multipath-setup.md) · [中继管理页说明](https://github.com/ozil56/frp-multipath/blob/v2.4.2/doc/multi-relay-management.md)
