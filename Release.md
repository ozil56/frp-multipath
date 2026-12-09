## FRP Multipath 2.4.1

Windows 通用访问端现随包放在 `windows-access`，程序为 `frpc-access.exe`，同目录配置为 `frpc-access.toml`。`init` 也使用新配置名。远程桌面快捷方式放在 `examples/rdp`，供 RDP 场景使用。

从 2.4.0 升级时，把原 `rdp-race.toml` 复制为 `frpc-access.toml` 放到新程序旁，或者通过 `-c` 指定旧配置路径。原配置内容和密钥可直接沿用。中继协议兼容 2.4.0。

`FRP-Multipath-2.4.1.zip` 包含 Windows x64 访问端、发布端，Linux x64 与 Windows x64 中继、配置示例和部署说明。`FRP-Multipath-2.4.1-source.zip` 包含对应标签的源码。`SHA256SUMS.txt` 用于核对两个压缩包。
