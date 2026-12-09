# Multi-Relay 管理页

带管理功能的增强版 frps 沿用已有的 Dashboard 登录。启用后，左栏 **Proxies** 下出现 **Multi-Relay**。

## 添加目标

1. 登录任一台计划使用的 frps，进入 **Proxies → Multi-Relay**。选择 **Generate new**，填目标名，例如 `office-pc`，点击 **Create credential**，再点击 **Copy**。
2. 分别登录其余要使用的 frps，选择 **Paste existing**，填入同一个目标名和刚复制的密钥，点击 **Add credential**。
3. 将同一个目标名和密钥填写到 frpc 和 frpc-access 的 `[[targets]]`，并列出已录入该目标的中继。 [两端 TOML 示例](../README.md#认证与三端配置)

每次保存立即在当前 frps 生效。不需要为 frps 配置相互访问地址或分享 Dashboard 账号。为同一目标重复录入相同密钥可以直接通过。已有同名目标使用另一把密钥时，页面会报冲突，原密钥保留。

## 查看、编辑和删除目标

**Source** 列显示目标来源。`Config file` 对应 `relay.json` 的 `pairs`，`Dashboard` 对应网页保存的记录。两个标签都表示有效配置，发布端和访问端的在线状态与该列无关。

- 点击目标行的 **View key** 查看或复制当前生效的共享密钥。配置文件和网页录入的目标都支持。此操作要求配置并使用 Dashboard 用户名和密码。
- **Edit** 可以修改目标名或更换密钥。密钥留空会沿用现有值。更改会关闭该目标在当前中继上的连接。请把新名称或新密钥填到发布端、访问端及其他使用的中继。
- **Delete** 确认后立即删除本机目标并关闭该目标在本机的连接。其他目标和其他中继独立运行。
- 网页编辑或删除配置文件中的共享密钥目标时，结果保存在本机管理状态中，优先于 `relay.json` 的原条目。恢复配置时请成套保留 `relay.json` 与 `targets.json`。老版本使用客户端证书身份配置的目标仍通过文件维护。

## 启用管理页

在每台 frps 的 `relay.json` 根级加入以下配置，再分别重启一次 frps。

```json
{
  "management": {
    "stateFile": "/var/lib/frps-multi-relay/targets.json"
  }
}
```

为运行 frps 的账户创建这个文件的父目录，Linux 权限设为 `0700`。程序将管理页新增的目标保存到这台 frps 的 `targets.json`，请按含密钥的配置文件备份。原先在 `relay.json` 的 `pairs` 中配置的目标继续生效。
