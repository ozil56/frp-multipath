# Multi-Relay 管理页

带管理功能的增强版 frps 使用已有的 Dashboard 登录和 Basic Auth。启用后，左侧 **Proxies** 下出现 **Multi-Relay**。单台中继可以独立签发，多个中继可指定一台作为签发入口。

## 签发中继

在 `relay.json` 根级加入 `management`。给运行 frps 的账户创建 `stateFile` 的父目录，Linux 权限设为 `0700`。该文件由程序持久化保存，需随配置备份。已有 `pairs` 继续生效，新增目标由管理页保存。

```json
{
  "management": {
    "stateFile": "/var/lib/frps-multi-relay/targets.json",
    "peers": [
      {"url": "https://relay-2.example.net", "user": "PEER_ADMIN", "password": "REPLACE_PEER_DASHBOARD_PASSWORD"}
    ]
  }
}
```

`peers` 使用各从中继的 HTTPS 管理地址和登录凭据。单机部署可省略 `peers`。设置后应保护 `relay.json` 的读取权限。

## 其他中继

在各从中继的 `relay.json` 根级加入 `management`，将 `controllerURL` 指向签发入口。

```json
{
  "management": {
    "stateFile": "/var/lib/frps-multi-relay/targets.json",
    "controllerURL": "https://relay-1.example.net"
  }
}
```

开启功能时需要重启各自的 frps。之后新增目标会在线加载。若一台中继暂时不可达，页面会提示同步失败。重试同一个目标名会继续同步原密钥，成功后才显示密钥。

在签发页输入目标名，点击 **Create credential** 后点 **Copy**。发布端和访问端在各自的 `[[targets]]` 中填写同名目标和同一把密钥。 [两端 TOML 示例](../README.md#认证与三端配置)
