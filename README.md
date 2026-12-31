# windows-to-pve-installer

Windows 一键重装 Proxmox VE：双击 exe，填好选项，重启自动安装官方 PVE ISO。直接装 PVE 镜像，不是先装 Debian 再装 PVE 软件包。

<table><tr>
<td align="center"><img src="screenshot.png?v=1.1.4" width="280" alt="主界面"><br>主界面</td>
<td align="center"><img src="screenshot-custom.png?v=1.1.4" width="280" alt="自定义配置"><br>自定义配置</td>
<td align="center"><img src="screenshot-advanced.png?v=1.1.4" width="280" alt="高级"><br>高级</td>
</tr></table>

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
- 本机安装支持 UEFI 和 BIOS/Legacy 引导的 x86_64 机器，自动检测。官方 arm64 ISO（9.2/9.3，`proxmox-ve_<版本>-arm64.iso`）可在线下载或选本地文件，但只能用「高级 → 导出自动安装 ISO」导出后刻 U 盘到 ARM 机器装（本机 x86 装不了，点「开始制作」会被拦截提示）；Windows on ARM 本机安装暂不支持（exe 为 x64）。
- 引导是临时第一启动：安装失败重启自动回 Windows，永久启动顺序不变。若重启直接进 Windows，进 BIOS 启动菜单手动选 `Install Proxmox VE`。
- C 盘需要至少约 4GB 空闲，内存建议至少 4GB。
- 多硬盘机器务必选对目标盘。
- exe 未签名，SmartScreen 拦截时点「更多信息 → 仍要运行」。
- 零运行时依赖，不依赖 PowerShell/WebView2，精简系统也能用。
- 在线下载 ISO 自动校验官方 SHA256（拉官方 SHA256SUMS 比对），不符自动换源重下；自定义链接跳过校验并在日志注明；本地 ISO 可选校验（不符只警告）。
- 窗口底部有项目链接和检查更新：启动后台查 GitHub 最新版，有新版底部提示可点下载，无网静默。
- 「自定义配置」可查看并编辑当前生成的 answer.toml 全文，保存后使用编辑版注入 ISO；「恢复默认」回到自动生成。注意编辑框里 root 密码是明文。
- 「高级」里可导出自动安装 ISO：按当前配置生成 ISO 保存到自选位置，不改引导、不重启；刻 U 盘启动后 10 秒自动进入无人值守安装。
- 「高级」里可选 answer 获取方式（官方三种）：ISO 内嵌（默认）；HTTP 网络获取（填 answer URL，如 autopve 服务端的 `http://host:8080/answer`，留空则由 DHCP option 250 / DNS TXT 提供，https 可填证书 SHA256 指纹）；独立分区（把 answer.toml 放到卷标 `proxmox-ais` 分区根目录，自定义卷标需 PVE 8.3+）。本机安装和导出 ISO 都按所选方式写入 `auto-installer-mode.toml`；http/分区模式下主机名/密码/网络由获取到的 answer 决定。服务端示例：[natankeddem/autopve](https://github.com/natankeddem/autopve)。
- 「高级」里可导出 answer.toml 文件，方便放到独立分区或上传到服务端（含 root 密码明文，注意保管）。
- 「高级 → 首次开机脚本」：装完首次开机自动跑一次（官方 `[first-boot]`，需 PVE 8.3+）。可粘贴脚本、选择脚本文件（读入编辑框）或选择 Linux ELF 二进制文件（原样注入 ISO 根目录 `proxmox-first-boot` 自动运行，建议静态链接，最大 1 MiB；二进制须与 ISO 同架构——x86_64 ISO 配 x86_64、arm64 ISO 配 aarch64，选错或 Windows exe 会被拦截，脚本不限架构），也可填 URL（from-url 下载执行，脚本或二进制均可）。脚本没写 `#!` 自动补 `#!/bin/sh`；执行时机可选完全启动后（fully-up，默认）/网络通后/网络起来前。本机安装和导出 ISO 都带上；自定义配置里已写 `[first-boot]` 时以自定义为准。

## 原理

参考 [bin456789/reinstall](https://github.com/bin456789/reinstall) 的改引导做法，加 PVE 官方无人值守安装（answer.toml）：exe 准备 ISO 和引导项，重启后 GRUB 加载安装内核，小 initrd 把 ISO 复制进内存、清理目标盘旧签名，再交给官方安装器无人值守装完。

## 编译

需要 Go 1.27.5。

```bash
cd src
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w -X main.version=v1.1.4" -o ../pve-installer.exe .
```

不带 `-X main.version=...` 时界面版本显示 `dev`。推送 `v*` 标签后 GitHub Actions 自动测试、编译并发布 Release（附 exe 和 SHA256 校验文件）。
