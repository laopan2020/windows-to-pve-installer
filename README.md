# PVE 一键安装工具（Windows 双击版）


> 2026-12-31 GUI 换 Gio 框架（纯 Go 即时模式 UI，零运行时依赖，不依赖 WebView2/PowerShell），深炭标题带+Proxmox 橙主题、卡片分组、紧凑布局、条件显示、浮层下拉（不挤压布局，点击外部关闭，触发框与输入框同高 28dp 紧凑）。无边框模式：去掉 Windows 原生标题栏，软件自绘顶部标题栏（60dp 高，左白底 PVE 图标+标题，右上角最小化/最大化-还原/关闭，关闭 hover 红底），标题栏可拖动、双击最大化/还原，窗口边缘可拖动缩放。中文字体运行时加载系统微软雅黑/黑体，不嵌大字体。

在 Windows 里双击 `pve-installer.exe`（右键以管理员身份运行），图形界面里
填好全部选项（引导方式、root 密码、主机名、网络、目标硬盘、网卡、ISO 来源），
点「开始制作」后弹窗二次确认（显示目标硬盘型号容量与清空警告），日志窗口看进度，完成后点「立即重启」，
物理机自动装成 Proxmox VE 官方 ISO 安装，不是 Debian 里装包。

**版本门槛**：官方自动安装（answer.toml）自 PVE 8.2 引入（官方管理指南），
本工具只支持 8.2 及以上原版 ISO：在线版本列表已去掉低版本，本地/自定义
ISO 识别出低于 8.2 直接拦截，识别不了版本会弹窗提示风险。第三方修改过的
ISO 可能不兼容（2026-12-30 真机实测，换原版即成功），请用原版镜像。

## 原理

参考 bin456789/reinstall 的做法（改引导、重启进内存安装环境），加上 PVE 官方无人值守安装：

1. exe 获取 PVE ISO：在线下载（可选版本 9.3-1/9.2-1/9.1-1/8.4-1，
   下载源可选官方/清华/中科大镜像或自定义链接，失败自动切其它源）
   或选择本地已有 ISO 文件（自动校验含 boot/linux26 与 boot/initrd.img）
2. 从 ISO 提取 `/boot/linux26`（内核）和 `/boot/initrd.img`
3. 生成 `answer.toml`（root 密码、主机名、网络、目标磁盘）+ `auto-installer-mode.toml`，
   注入 ISO 副本 `proxmox.iso` 根目录（和官方 `proxmox-auto-install-assistant prepare-iso --fetch-from iso` 同款文件）
4. exe 用 `GetFirmwareType` API 自动检测 UEFI 还是 BIOS/Legacy 引导
   （旧版靠 GetFirmwareEnvironmentVariable 错误码猜，BIOS 环境会被误判
   UEFI 然后报挂载 EFI 分区失败，2026-12-30 真机实测，已修复）；
   界面下拉框显示检测值，可改强制 UEFI / 强制 BIOS。走对应路径
   （BIOS 路径不碰 ESP/EFI 分区）：
   - UEFI：内嵌 GRUB EFI（grub-mkimage 生成，自动搜索 C 盘 `/pve-install/grub.cfg`）
     放到 ESP 分区 `EFI\pve-install\grubx64.efi`，`bcdedit` 复制 `{bootmgr}`
     引导项指向 GRUB，只设 `{fwbootmgr}` bootsequence 临时第一启动
     （一次性），displayorder 只加末尾保留条目、永久顺序仍是 Windows
     ——安装失败重启自动回 Windows，不会永久卡在安装引导。个别固件
     忽略 bootsequence 直接进 Windows 时（2026-12-30 真机出现过），
     重启进 BIOS 启动菜单手动选 `Install Proxmox VE` 条目即可。
     制作前先清理旧的 Install Proxmox VE
     条目，设完回读 `bcdedit /enum {fwbootmgr}` 验证并打印
   - BIOS：内嵌 `g2ldr`（lnxboot + 41KB 小 core，bootmgr 加载上限 64KB，
     内嵌配置自动搜索 `/pve-install/grub.cfg`）放 `C:\g2ldr`，动态模块解压到
     `C:\pve-install\grub\i386-pc\`，`bcdedit` 建 bootsector 引导项
     （device partition=C:，path `\g2ldr`），只设 bootsequence 临时
     第一启动（一次性，失败自动回 Windows），displayorder 加末尾保留
     条目供手动选择，设完回读 `bcdedit /enum {bootmgr}` 验证
     （条目在 bootsequence 且 displayorder 未置顶）
5. 生成小 initrd `initrd-small.img`（约 55MB）：提取原版 `/init` 追加为
   `/init.orig`，我们的脚本追加为 `/init` 覆盖原版（内核按顺序解包
   cpio，后同名条目覆盖先的），注入后的 `proxmox.iso` 留在
   `C:\pve-install\`。**不用 `rdinit=/pve-init` 参数触发**：PVE 安装器
   会把安装时内核参数带进已安装系统（`installer.cfg`），装完的系统里
   没有该脚本，启动报 `Failed to create /dev/root: -2`
   （2026-12-30 真机 SATA/NVMe 实测，同 Ventoy rdinit 案例，已修复；
   `isopath=`/`rootfstype=ramfs` 等自注入参数一并去掉，ISO 改复制到
   单独 tmpfs）。first-boot 钩子在已安装系统首次启动后才跑，救不了
   rdinit 导致的起不来，故不用它做修复。
   旧方案把 ISO 打包进 initrd（合并约 1.9GB），UEFI GRUB 加载需要整块
   连续内存，8GB 虚拟机实测报 `start_image 0x9`（EFI_OUT_OF_RESOURCES），
   已删除（不再生成合并 initrd，省约 1.9GB 磁盘和制作时间）
6. 重启 → GRUB 加载内核 + 小 initrd（只传官方参数
   `proxmox-start-auto-installer` 等）→ 脚本（/init）加载驱动
   （initrd 内含 ntfs3 模块，vfat/ext4/loop 内置）、扫描全部分区找到
   含 proxmox.iso 的 NTFS 分区，把 ISO 复制进 tmpfs 内存并符号链接为
   `/proxmox.iso`（内存不足时直接符号链接源文件 loop 挂载），
   然后彻底卸载源分区并验证无占用（见下），再 exec 原版 `/init.orig` →
   安装器 loop 挂载 ISO、读 answer.toml 无人值守装完 → 自动重启进
   PVE。ISO 先复制进内存，源分区在目标盘上也不挡安装器清盘
7. **重装同盘**：旧 PVE 布局的 LVM 标签在旧 p3 起始处（约 316MB
   偏移），只清旧分区头够不到；官方安装器新建 p1/p2/p3 后新 p3
   起始处正好压着旧 LVM 标签，`pvcreate` 因残留签名拒绝
   （`unable to initialize physical volume`，2026-12-30 真机
   dmsetup/pvs/holders 均空证实与占用无关）。做法：ISO 复制进
   tmpfs 后先彻底卸载源分区并验证（umount 成功、/proc/mounts 无
   残留、fuser 查占用、losetup 检查，卸载不掉停住进 shell），
   停旧 LVM/swap 后，按 exe 选定盘信息（/pve-target.conf，序列号
   唯一匹配 > 盘名 > 型号+容量 > 单盘兜底，定位不确定跳过绝不
   清错盘）对目标盘整盘 blkdiscard，失败/验不过则 dd 清零前 1GB
   + 尾部 16MB 覆盖未来分区签名位置；partprobe/blockdev --rereadpt
   刷新分区表、udevadm settle、blkid 验证无签名，最终确认无磁盘
   分区挂载后才 exec 官方安装器。启动日志看
   `wiping target disk` / `verified clean` 两行

文件都在 `C:\pve-install\`。

## 用法

1. **先备份！会清空整块目标硬盘，包括 Windows 和所有分区。**
2. UEFI 机器在 BIOS 里关闭 Secure Boot（GRUB 未签名，开着无法引导）；BIOS/Legacy 机器无此步骤
3. 右键 exe → 以管理员身份运行
4. 输入 root 密码、主机名、网络（DHCP 或静态 IP）
5. **选目标硬盘**：列出全部物理磁盘（型号/容量/总线/序列号），选哪块装哪块
   （该总线唯一一块时按推断盘名 nvme0n1/sda，同总线多块按序列号多键匹配）；选 0 自动锁定第一块内置盘（优先 NVMe），
   选 m 手动填 Linux 盘名（如 `sda`、`nvme0n1`）
   （硬盘/网卡枚举走纯 Windows API，不依赖 PowerShell/wmic，精简系统也能用）
6. **选网卡**：列出物理网卡（名称/MAC/状态），静态 IP 时按 MAC 锁定管理口；
   选 0 自动第一块有线网卡。注意 DHCP 模式 PVE 用自动获取到地址的网卡，
   选网卡仅静态 IP 时生效（PVE 的 answer 格式 DHCP 模式不允许写网卡 filter）
7. 选 ISO 来源：在线下载（选版本和下载源/自定义链接）或本地 ISO（输入或拖入路径）
8. 核对弹窗的安装确认（目标硬盘型号容量/网卡/网络），点确定，
   等 ISO 下载/复制（约 1.7GB）和准备完成
9. 重启，自动安装约 5–15 分钟，期间不要断电
10. 装完浏览器访问 `https://<机器IP>:8006`，用户 `root`，密码是你设置的

## 风险与限制

- **清整盘**：目标磁盘全部数据没了，不可恢复。先备份。
- 支持 **UEFI 和 BIOS/Legacy** 引导的 x86_64 机器（自动检测）；不支持 ARM。
- Secure Boot 必须关（仅 UEFI 机器）。
- C 盘需要至少约 4GB 空闲（原 ISO + proxmox.iso）。
- 内存建议至少 4GB（安装时 ISO 复制进内存约占 1.8GB；小 initrd 本身
  只有约 55MB，不再需要 GRUB 阶段的大块连续内存）。
- 目标磁盘自动模式按总线类型匹配第一块 ata/nvme/scsi 盘，
  多硬盘机器务必在列表里选对目标盘（按序列号锁定），避免装错盘。
- 安装失败时 PVE 安装器会停在报错界面（reboot-on-error=false），可接显示器看原因；
  此时 Windows 已被清掉，只能 U 盘重装救援——重要机器先在虚拟机/闲置机上试。
- exe 未签名，Windows SmartScreen 可能拦截，点「更多信息 → 仍要运行」。
- 引导是临时第一启动（bootsequence 一次性）：安装失败/中断后重启
  自动回 Windows，永久启动顺序不变。若重启直接进了 Windows 没进
  安装（个别固件忽略 bootsequence），进 BIOS 启动菜单手动选
  `Install Proxmox VE` 条目。安装成功后 PVE 会覆盖引导，不用管旧条目。
  若想取消安装，管理员 cmd 删掉引导条目：
  先 `bcdedit /enum all` 找到描述为 `Install Proxmox VE` 的条目 ID，
  再 `bcdedit /delete {该ID}`；UEFI 还可
  `bcdedit /set {fwbootmgr} displayorder {bootmgr} /addfirst` 把 Windows 放回第一位。

## 验证情况（诚实说明）

已实测：
- Go 交叉编译 Windows exe 成功（PE32+ x86-64）
- 版本列表核实（2026-12-30）：官方 download.proxmox.com/iso/ 实际有
  9.3-1/9.2-1/9.1-1/8.4-1；清华镜像全部 200；
  中科大镜像目录存在但云端请求 403（疑似地区限制）；南大镜像缺 9.3-1 未放入
- 用真实 PVE 9.3-1 ISO（1.7GB）测试：内核/initrd 提取成功，
  answer.toml + auto-installer-mode.toml 注入后 xorriso 能正确识别长文件名，
  且 ISO 根目录原有条目（.base/.installer 等）完整保留
  （旧注入实现会覆盖它们，2026-12-30 QEMU 实测发现并修复）
- 生成的 answer.toml 用官方 `proxmox-auto-install-assistant validate-answer`（9.2.9）校验通过：
  DHCP/静态 IP × 自动盘/序列号盘/指定盘名共 7 种组合全部通过。
  静态 IP 模式网卡 filter 必填（缺了报 `no filter defined`，2026-12-30 真机实测已修复）；
  DHCP 模式不允许写网卡 filter（写了校验解析失败），故仅静态 IP 写
- 官方 prepare-iso 产物对照过：注入的两个文件与官方一致
- **小 initrd QEMU 实测（2026-12-30）**：4GB 内存、NTFS 分区放 proxmox.iso，
  pve-init 扫描找到 `/dev/sda1 (ntfs)`、复制 ISO 进内存、原版 init
  loop 挂载成功，answer.toml 读取成功，自动安装开始（Selected disk /dev/sdb，
  progress 推进；TCG 太慢未装完）。initrd 内含 ntfs3 模块、vfat/ext4/loop 内置已核实
- **rdinit 修复后 QEMU 复测（2026-12-30）**：4GB 内存、无 rdinit/
  isopath/rootfstype 参数直引内核，日志：脚本找到 ISO、复制到 tmpfs、
  `wiping old signatures on target disk /dev/sdb`、exec /init.orig、
  `found proxmox ISO image inside initrd image`、answer 读取成功、
  `Selected disk: /dev/sdb`、progress 推进（TCG 太慢未装完，未验证
  装完重启进 PVE 那一段）。目标盘预置旧分区+LVM 签名模拟重装。
  answer.toml 本次未改（不用 first-boot），此前官方 validate-answer
  7 种组合校验结论不变
- **QEMU 全流程实测（2026-12-30，修复后）**：合并 initrd 引导，
  安装器输出 `found proxmox ISO image inside initrd image`，
  成功读取 answer.toml 并开始无人值守安装（分区、解包进度正常推进）。
  修复前同环境复现真机报错 `no device with valid ISO found`。
  期间还发现并修复：cpio 归档需 512 对齐（否则 invalid magic）、
  tmpfs rootfs 解包 write error（改 rootfstype=ramfs）、
  filter glob 只支持首尾 `*`（`[ans]*` 字符类必失败，已弃用）；静态 IP 网卡双键
  `ID_NET_NAME_MAC`+`INTERFACE=e*` 兜底；确认界面打印 filter/disk-list 行方便定位
- reinstall 的 Windows 引导做法（mountvol 挂 ESP + bcdedit copy/bootsequence）照此实现
- BIOS 版 g2ldr 用 GRUB 2.12（Alpine grub-bios，同 reinstall 的 BIOS 版本选择）
  grub-mkimage 生成：41,582 字节，在 bootmgr 64KB 加载上限内
- BIOS GRUB 引导链在 QEMU 实测：小 core 内嵌配置搜索 grub.cfg、
  动态加载 normal/linux 模块执行配置成功（用 ISO9660 变体验证同一逻辑，
  NTFS 变体只换文件系统模块）

未实测（云端没法测）：
- 修复后真实物理机重启引导全过程（用户真机已验证到 GRUB 菜单，
  修复后的合并 initrd 引导未真机测；QEMU 直引内核已验证安装流程）
- BIOS 真机上 bootmgr 加载 g2ldr、GRUB 读 NTFS 分区上的内核/合并 initrd
  （合并 initrd 约 1.9GB，BIOS GRUB 加载大 initrd 未真机测）
- 不同主板 UEFI 对未签名 GRUB 的兼容性

建议先在一台闲置机或虚拟机（对应你的 UEFI/BIOS 模式）上完整试一遍再上正式机器。

## 源码

`src/`：main.go（主流程）、iso.go（ISO9660 解析/提取）、inject.go（注入 answer 文件）、
cpio.go（newc 追加辅助）、gui.go（Gio 现代界面：纯 Go 零运行时依赖，深炭标题带+Proxmox 橙主题、卡片分组、紧凑布局、条件显示——静态 IP/本地 ISO/自定义链接/手动盘名子项选母项才显示、弹窗二次确认、日志区、小分辨率整页滚动；中文字体运行时加载系统微软雅黑/黑体；rsrc 与白底 PVE 图标一并嵌入）、icon.ico/icon.png（白底 PVE 图标，素材取自 proxmox.com 官方 logo，rsrc 嵌入）、smallinitrd.go（小 initrd：/init 替换脚本 + 原版 /init.orig + 目标盘签名清理）、
grubx64.efi（UEFI 内嵌 GRUB）、g2ldr + grub-bios-mods.zip（BIOS 内嵌 GRUB 小 core + 动态模块），均 grub-mkimage 生成。
重新编译：`rsrc -ico src/icon.ico -o src/rsrc_windows_amd64.syso` 后
`GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -s -w" -o pve-installer.exe ./src`（在 src 目录内执行则 `-o ../pve-installer.exe .`）

## 虚拟机测试注意事项（2026-12-30）

- **内存建议 4GB 以上**：默认小 initrd 约 55MB，8GB 虚拟机合并 initrd 报 `start_image() returned 0x9` 的问题已绕开；
- **Secure Boot 必须关闭**（内嵌 GRUB 未签名）。
- 磁盘控制器建议 SATA/SCSI（盘名 sda）；PVE VirtIO 盘名为 vda，手动填盘名时注意。VMware 建议 NVMe/SCSI/SATA 均可。
- GRUB 菜单有 debug 项（verbose 日志），报错时选它看具体哪步失败；菜单会打印 root 设备和 /pve-install 目录内容。
