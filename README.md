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

增强版 `frps` 可同时运行普通官方 FRP 服务。官方 `frpc` 继续使用原控制端口和配置。多路功能需要两端都使用增强程序，接入单独配置的增强端口。

## 源码与许可

改造基于 [fatedier/frp v0.71.1](https://github.com/fatedier/frp/tree/v0.71.1)，沿用 [Apache-2.0](LICENSE)。见 [改动说明](NOTICE)、[构建与测试](BUILD-MULTIPATH.txt) 和 [上游文档](README.upstream.md)。
