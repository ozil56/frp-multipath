# FRP Multipath

FRP Multipath 是基于 frp 的 TCP/UDP 多中继转发工具，最初为改善 Windows 远程桌面（RDP）的体验而开发。它在多条线路上重复发送数据，以额外带宽换取较少的交互卡顿。[下载最新版](https://github.com/ozil56/frp-multipath/releases/latest)

## 为什么做这个项目

起因是用单台腾讯云轻量应用服务器转发 RDP 时，晚高峰会出现画面停顿和键鼠响应变慢。平时即使吞吐量很高，偶发的排队、延迟尖峰和丢包也足以打断一次交互。单路 frp 转发会把这条线路的波动传到桌面。

腾讯云轻量应用服务器 **锐驰型** 标注 200 Mbps 公网峰值带宽。阿里云同类产品是 **轻量应用服务器（SAS）通用型**，官方标注最高 200 Mbps 公网峰值带宽。两家均将峰值描述为上限，高峰期共享资源争抢可能影响实际带宽。项目的卡顿观察来自特定线路，实际表现随地域、运营商和时段变化。腾讯云现行文档将流量穿透列入轻量应用服务器的禁止用途。部署中继时应选允许此用途的产品。[腾讯云实例套餐说明](https://cloud.tencent.com/document/product/1207/44755) · [阿里云实例规格族](https://help.aliyun.com/zh/simple-application-server/product-overview/instance-families/) · [阿里云使用限制](https://help.aliyun.com/zh/simple-application-server/product-overview/limits)

## 怎样用带宽换稳定性

访问端和发布端各运行一个增强版程序，通过多台独立 `frps` 转发。每份业务数据同时发往就绪路径。接收端使用先到的可交付副本，再丢弃重复副本。TCP 字节流仍按顺序交付，UDP 数据报可独立交付。一个慢中继的副本可以迟到，已经从其他线路到达的同一份数据可以继续处理。

每台中继可同时使用 TCP/TLS 和 QUIC/UDP，三台中继最多六条路径。六条路径都在发送时，同一份业务数据可能发出六份，另有传输开销。实际用量取决于同时就绪的路径。线路同时拥塞，或共享同一段已经拥塞的接入链路时，收益会下降。

## 适用场景

- 远程办公、家用或办公室电脑的 RDP 接入，尤其是单路平时可用、忙时偶发卡顿的链路。
- 有两台或更多可自管中继，客户端和目标电脑都能连到它们，愿意用额外流量换取更少的延迟尖峰。
- 其他需要及时响应的 TCP/UDP 服务也可通过本机端口转发。批量备份、大文件传输等以吞吐或流量成本为主的业务，通常更适合单路。

## 开始使用

1. 下载并解压 [v2.4.1](https://github.com/ozil56/frp-multipath/releases/tag/v2.4.1) 的 `FRP-Multipath-2.4.1.zip`。Windows x64 包含访问端和发布端，中继支持 Linux x64 和 Windows x64。
2. 在各中继上运行增强版 `frps`，为增强协议配置独立的 TCP/UDP 端口。访问端和发布端各使用一个 TOML 文件写入多台中继。同一发布目标在两端和各中继使用同一把共享密钥。
3. 在访问机打开 `windows-access/frpc-access.exe`，从托盘查看路径。将应用连到配置的本机监听地址。例如用 RDP 客户端连接 `127.0.0.1:16388`。

完整步骤和示例见 [部署指南](doc/multipath-setup.md)。访问端按需连接。打开本机 TCP 会话或收到首个 UDP 数据报时唤醒目标。TCP 会话打开期间保持连接，最后一个会话结束后约 30 秒释放。发布端保持在线等待访问端。

## 认证与三端配置

多路认证以**目标名称**为单位。本例发布名为 `wx-server` 的桌面，使用两台中继。把示例域名替换为自己的中继地址，把三份配置里的 `REPLACE_WX_SERVER_KEY` 替换成**同一个随机密钥**（32 字节随机数，写成 64 个小写十六进制字符）。每个目标使用自己的密钥，同一目标在所有中继上的密钥一致。发布包中的 `init` 可以生成三端的配套配置。

从当前源码构建的 frps 可在 **Proxies → Multi-Relay** 管理本机目标。在任一台点击 **Create credential** 并复制密钥，再各自登录其余要使用的 frps，用 **Paste existing** 填写同一个目标名和密钥。发布端和访问端也填写这一组目标名和密钥。每台 frps 独立保存，无需配置中继之间的关系。 [Multi-Relay 管理配置](doc/multi-relay-management.md)

### 1. wx-server 发布端 `frpc-multipath.toml`

把文件放在增强版 `frpc-multipath.exe` 旁。`name` 标明发布哪个目标，`role = "backend"` 声明发布角色，`local` 是 wx-server 自己的 RDP 服务地址。发布端用该目标的 `credential` 向两台中继认证。

```toml
version = 1

[[relays]]
name = "relay-1"
address = "relay-1.example.net:6500"
tcpAddress = "relay-1.example.net:6500"

[[relays]]
name = "relay-2"
address = "relay-2.example.net:6500"
tcpAddress = "relay-2.example.net:6500"

[[targets]]
name = "wx-server"
role = "backend"
local = "127.0.0.1:3389"
credential = "REPLACE_WX_SERVER_KEY"
```

### 2. Windows 访问端 `frpc-access.toml`

把文件放在 `frpc-access.exe` 旁。使用同样的中继地址、目标名称和密钥，角色改成 `ingress`。这里的 `local` 是访问电脑上的监听地址，远程桌面连接 `127.0.0.1:16388`。

```toml
version = 1

[[relays]]
name = "relay-1"
address = "relay-1.example.net:6500"
tcpAddress = "relay-1.example.net:6500"

[[relays]]
name = "relay-2"
address = "relay-2.example.net:6500"
tcpAddress = "relay-2.example.net:6500"

[[targets]]
name = "wx-server"
role = "ingress"
local = "127.0.0.1:16388"
credential = "REPLACE_WX_SERVER_KEY"
```

### 3. 每台增强版 frps 的 `relay.json`

两台中继各保存一份。`listen` 用于 QUIC/UDP，`tcpListen` 用于 TCP/TLS，`pairs` 是中继用来验证两端的目标和密钥。以 `frps -c frps.toml --multipath-config relay.json` 启动。

```json
{
  "listen": "0.0.0.0:6500",
  "tcpListen": "0.0.0.0:6500",
  "pairs": [
    {
      "name": "wx-server",
      "credential": "REPLACE_WX_SERVER_KEY"
    }
  ]
}
```

### 谁验证谁

1. **两端验证中继。** 发布端和访问端根据目标名称和共享密钥，在内存里建立对中继 TLS 证书的信任。上面的配置无需另行分发 CA 文件。
2. **中继分别验证两端。** 两端向各自连接的 frps 提交目标名、角色和与本次 TLS 连接绑定的认证证明。密钥原文留在配置文件里。每台 frps 按本机的目标密钥核验，验证通过后，将同名目标的 `backend` 和 `ingress` 配对。
3. **业务服务验证用户。** 隧道建立后，RDP 仍由 wx-server 验证 Windows 账号。该目标的共享密钥可用于声明访问或发布角色，应像密码一样保管。

### 与官方 FRP 的 `auth.token` 有什么区别

| 模式 | 密钥的作用范围 | 配置位置和验证方式 |
| --- | --- | --- |
| 官方 FRP 的 `token` 模式 | 一个 `frps` 实例的普通控制登录 | `frps.toml` 配置一个 `auth.token`。连到这台中继普通控制端口的官方 `frpc` 使用相同的 `auth.token`，由 `frps` 验证登录。 |
| FRP Multipath | 一个命名目标在各中继上的访问与发布 | 两端把 `credential` 写在对应的 `[[targets]]` 中。每台 `frps` 在增强端口上按本机配置文件或管理页录入的目标密钥核验两端，并按目标名称配对。 |

同一个增强版 `frps` 可以同时提供这两种入口。普通控制端口继续使用 `frps.toml` 的认证配置，增强端口独立使用 `relay.json`。 [官方 FRP 身份认证文档](https://gofrp.org/zh-cn/docs/features/common/authentication/)

## 源码与许可

改造基于 [fatedier/frp v0.71.1](https://github.com/fatedier/frp/tree/v0.71.1)，沿用 [Apache-2.0](LICENSE)。见 [改动说明](NOTICE)、[构建与测试](BUILD-MULTIPATH.txt) 和 [上游文档](README.upstream.md)。
