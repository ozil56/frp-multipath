# FRP Multipath 部署指南

访问端通过本机端口转发 TCP 和 UDP。本例使用一个 Windows RDP 目标、两台或更多中继。先在目标机上启用 RDP，确认拥有该电脑的登录权限。访问本机的 RDP 入口使用 `127.0.0.1:16388`，发布机上的本地目标使用 `127.0.0.1:3389`，中继示例端口是 TCP/UDP `6500`。部署其他应用时，填写相应的访问入口和后端地址。

## 生成三端配置

在 [v2.4.1](https://github.com/ozil56/frp-multipath/releases/tag/v2.4.1) 下载 `FRP-Multipath-2.4.1.zip` 并解压。将根目录的 `deployment.example.json` 复制为 `deployment.json`。用自己的中继地址替换 `relay-*.example.net`，在 `targets` 中删除不用的示例目标。用 PowerShell 从解压目录运行以下命令，输出目录应尚不存在。

```powershell
$p = Start-Process .\windows-frpc\frpc.exe -ArgumentList 'init -spec deployment.json -out private-profiles' -Wait -PassThru
$p.ExitCode
```

成功返回 `0`。生成的配置包含目标共享密钥，按生成目录分发给对应主机。发布端与访问端各有一份 TOML，其中可以列出所有中继。发布机换设备时，可复制原发布端的 EXE 和 TOML。先停止旧机上的同一目标，若新机的后端地址不同再修改 `local`。

## 配置中继

将相应系统的 `frps` 和生成的 `relay.json` 放在各台中继。给 `relay.json` 设置仅运行账户可读的权限。增强端口放行 TCP 和 UDP 两种协议，开放范围应符合服务商规则和实际访问来源。

Linux 中继的启动示例为 `./frps -c frps.toml --multipath-config relay.json`，Windows 为 `.\frps.exe -c frps.toml --multipath-config relay.json`。其中 `frps.toml` 是普通 FRP 服务的配置，已有安装沿用原文件。全新安装可以将发布包内 `frps.example.toml` 复制为 `frps.toml`，普通控制端口此时仅监听中继本机。对外开放普通控制端口时，参照源码中的 [上游 frps 示例](../conf/frps_full_example.toml) 设置监听和认证。

## 启动两端

- 在目标电脑放置 `windows-frpc\frpc.exe` 和对应 `publisher-*` 目录的 `frpc.toml`，双击程序。
- 在访问电脑放置 `windows-access\frpc-access.exe` 和 `access\frpc-access.toml`，双击程序。打开托盘里的「FRP 多中继连接」，可在「连接设置」里维护多台中继。
- 打开远程桌面 `mstsc /v:127.0.0.1:16388`，用目标电脑的 Windows 账号登录。发布包的 `examples\rdp` 有可选的远程桌面快捷方式。查看托盘的逐路径状态。访问端没有本地会话时显示待命，使用对应端口后才连接中继。

程序读取同目录、同名的 TOML。当前源码构建的两端按程序名推断角色，发布端使用 `frpc.exe` 或 `frpc-multipath.exe`，访问端使用 `frpc-access.exe`。老配置显式写的 `role` 继续生效。若需要显式指定配置，可使用 `.\frpc.exe run -c .\frpc.toml`，或先执行 `.\frpc.exe check -c .\frpc.toml` 检查（退出码 `0` 表示通过）。

如需在管理员 PowerShell 注册开机启动服务，可直接指向原目录的程序及配置。

```powershell
$exe = (Resolve-Path .\frpc.exe).Path
$cfg = (Resolve-Path .\frpc.toml).Path
$command = '"{0}" service -name FRPMultipath -c "{1}"' -f $exe, $cfg
New-Service -Name FRPMultipath -BinaryPathName $command -StartupType Automatic
Start-Service FRPMultipath
```

访问端使用 `frpc-access.exe` 和 `frpc-access.toml`。程序以高权限服务账户运行时，只有管理员应能修改程序和配置。需要随用户登录显示托盘时，可在该用户的 `shell:startup` 中放一个指向同一程序、参数为 `tray` 的快捷方式。

## 当前源码支持的简化 TOML

使用 [源码构建说明](../BUILD-MULTIPATH.txt) 构建的端点支持以下配置。v2.4.0 和 v2.4.1 发布包的端点继续使用各自包内的示例格式。新版可以读取这些旧配置。

```toml
[[relays]]
endpoint = "relay-1.example.net:6500"

[[relays]]
udpAddress = "relay-2.example.net:6500"
tcpAddress = "relay-2.example.net:6501"

[[targets]]
name = "desktop"
localPort = 3389
credential = "REPLACE_DESKTOP"
```

- 省略 `version` 时按版本 1 读取。中继的 `name` 可选，省略时显示地址。目标的 `name` 用于和两端及中继匹配，仍须填写。
- `endpoint` 同时启用 QUIC/UDP 和 TLS/TCP。分别配置时，`udpAddress` 指 QUIC/UDP，`tcpAddress` 指 TLS/TCP。只填写 `udpAddress` 时仅建立 QUIC 路径。旧 `address` 继续表示 QUIC/UDP。
- `localPort` 使用 `127.0.0.1`。发布端也可以用 `local = "192.168.1.50:3389"` 连接可达的局域网服务。访问端的 `local` 始终是回环监听，例如 `127.0.0.1:16388` 或 `[::1]:16388`。
- 在新版 frps 管理页的 **Proxies → Multi-Relay → Relay connection** 可查看本机监听端口并复制单台中继的 `[[relays]]`。默认使用管理页的域名，可改为客户端实际使用的主机名或 IP。使用旧端点时点击 **Copy for 2.4.0–2.4.1**。如果做了外部端口映射，请在复制后填入外部端口。

## 从 2.4.0 升级访问端

退出旧进程后，把原 `rdp-race.toml` 复制到新程序旁，命名为 `frpc-access.toml`。原配置内容和密钥可直接沿用。也可以用 `.\frpc-access.exe -c .\rdp-race.toml` 显式读取旧文件。使用系统服务或托盘自启的安装，在切换时更新原启动项的程序与配置路径。
