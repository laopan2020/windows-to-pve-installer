# windows-to-pve-installer

Windows 一键重装 Proxmox VE：双击 exe，填好选项，重启自动安装官方 PVE ISO。直接装 PVE 镜像，不是先装 Debian 再装 PVE 软件包。

## 用法

1. **先备份！会清空整块目标硬盘，包括 Windows 和所有分区。**
2. UEFI 机器在 BIOS 里关闭 Secure Boot；BIOS/Legacy 机器无此步骤。
3. 右键 exe → 以管理员身份运行。
4. 填 root 密码、主机名、网络（DHCP 或静态 IP），选目标硬盘、网卡、ISO 来源（在线下载或本地 ISO）。
5. 核对弹窗确认（目标硬盘型号容量与清空警告），点确定，等准备完成。
6. 点「立即重启」，自动安装约 5–15 分钟，期间不要断电。
7. 装完浏览器访问 `https://<机器IP>:8006`，用户 `root`，密码是你设置的。

## 说明

- 只支持 PVE 8.2 及以上**原版** ISO（官方自动安装自 8.2 引入）；第三方修改过的 ISO 可能不兼容。
- 支持 UEFI 和 BIOS/Legacy 引导的 x86_64 机器，自动检测；不支持 ARM。
- 引导是临时第一启动：安装失败重启自动回 Windows，永久启动顺序不变。若重启直接进 Windows，进 BIOS 启动菜单手动选 `Install Proxmox VE`。
- C 盘需要至少约 4GB 空闲，内存建议至少 4GB。
- 多硬盘机器务必选对目标盘。
- exe 未签名，SmartScreen 拦截时点「更多信息 → 仍要运行」。
- 零运行时依赖，不依赖 PowerShell/WebView2，精简系统也能用。

## 原理

参考 [bin456789/reinstall](https://github.com/bin456789/reinstall) 的改引导做法，加 PVE 官方无人值守安装（answer.toml）：exe 准备 ISO 和引导项，重启后 GRUB 加载安装内核，小 initrd 把 ISO 复制进内存、清理目标盘旧签名，再交给官方安装器无人值守装完。

## 编译

```bash
cd src
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -s -w" -o ../pve-installer.exe .
```
