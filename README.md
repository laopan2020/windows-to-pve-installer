# windows-to-pve-installer（Rust 重构试验版）

Go 版（main 分支，v1.1.4）的 Rust 重构，目标功能对等、体积和内存更小。本分支为 `rust` 分支。
**预览阶段（prerelease，版本号对齐 Go 版，如 v1.1.4-rust），功能尚未完整真机测试，不要拿主力机验证安装流程；正式使用请用 Go 版最新正式版。**

## 选型

| | egui/eframe（选） | Slint |
|---|---|---|
| 模式 | immediate mode，和 Go 版 Gio 同思路，表单/弹窗/日志滚动直写 | 声明式 .slint，复杂条件表单和模态弹窗绕 |
| 无边框标题栏 | winit `ViewportCommand::StartDrag/Minimized/Maximized/Close` 现成 | 拖动/按钮要自己接 winit，API 较弱 |
| 中文 | 默认字体无 CJK，运行时读 `C:\Windows\Fonts\msyh.ttc` 注入（同 Gio 做法，不打包字体） | 系统字体 shaping 原生支持 CJK，这点占优 |
| 渲染/体积 | glow（OpenGL）渲染器，不用 wgpu；strip+LTO+opt-z 后预计 4–7 MB（含内嵌 GRUB 约 1 MB） | software 渲染器体积也小，skia 版大 |
| 运行时依赖 | 零（OpenGL 系统自带） | 零 |

结论：界面是重头（Go 版 gui.go 2642 行），egui 迁移路径最短，选 egui/eframe + glow。
下载走 ureq + Windows 系统 Schannel（native-tls），不打包 rustls/aws-lc；
zstd 只需解压，用纯 Rust 的 ruzstd，避免 C 库交叉编译。

## 结构

- `src/core/`：与 GUI 无关的核心逻辑，Go 版直译，可单测
  - `config.rs`：Config、answer.toml 生成/校验、[first-boot]、ELF 校验、选盘/选网卡
  - `iso.rs`：ISO9660 解析、根目录注入（Rock Ridge）、validate/prepare
  - `initrd.rs`：小 initrd（cpio 追加）、内嵌 GRUB zstd 解压
  - `download.rs`：下载、SHA256 官方校验、换源重下
  - `version.rs`：版本/架构/下载源、更新检查
- `src/boot.rs`：run_install / export_auto_iso、UEFI/BIOS bcdedit 一次性引导
- `src/win.rs`：Win32 枚举硬盘/网卡、管理员/UEFI 检测、CREATE_NO_WINDOW 子进程
- `src/gui.rs`：egui 界面（无边框标题栏、卡片、弹窗、日志、底部栏）
- `src/main.rs`：接线（Action 消费、后台线程 + 日志通道、rfd 文件对话框）
- `assets/`：内嵌 GRUB（zstd）、pve-init.sh、图标

## 构建

云端 Linux 交叉编译 Windows exe 需要 llvm-mingw（linker/dlltool）：

```sh
export PATH=$HOME/workspace/toolchains/llvm-mingw-20251216-ucrt-ubuntu-22.04-x86_64/bin:$HOME/.cargo/bin:$PATH
cargo build --release --target x86_64-pc-windows-gnu
# 产物 target/x86_64-pc-windows-gnu/release/pve-installer.exe
PVE_VERSION=v1.2.0 cargo build --release --target x86_64-pc-windows-gnu  # 注入版本号
cargo test --release   # 核心单测（Linux 上跑）
```

GitHub Actions：推送 `v*-rust` 标签后在 ubuntu 上用 llvm-mingw 交叉编译，自动发布 prerelease（见 `.github/workflows/release-rust.yml`）。

## 状态

已完成：核心模块全量移植 + 单测、界面按 Go 版 v1.1.4 对齐（两列全宽、真模态弹窗、高级三卡片）、图标/manifest 嵌入、窗口自适应工作区、后台任务日志通道。
未实测：完整安装流程真机验证（界面已按截图逐轮对齐）。
