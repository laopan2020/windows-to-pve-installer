// GUI 层：Gio（纯 Go 即时模式 UI，零运行时依赖，不依赖 WebView2/PowerShell）。
// 中文字体运行时加载系统微软雅黑/黑体（C:\Windows\Fonts），不嵌字体
// （Gio 内置 gofont 字体集占约 4MB，已去掉以缩小 exe）。
// 安装核心逻辑在 main.go runInstall，本文件只做界面与参数收集。
package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	gtfont "github.com/go-text/typesetting/font"
	gtot "github.com/go-text/typesetting/font/opentype"
)

//go:embed icon.png
var iconPNG []byte

var (
	colBg       = color.NRGBA{R: 0xEE, G: 0xF0, B: 0xF3, A: 0xFF}
	colCard     = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	colDark     = color.NRGBA{R: 0x23, G: 0x27, B: 0x2E, A: 0xFF}
	colBackdrop = color.NRGBA{R: 0x14, G: 0x16, B: 0x1B, A: 0x8C} // 弹窗遮罩
	colOrange   = color.NRGBA{R: 0xE5, G: 0x70, B: 0x00, A: 0xFF}
	colText     = color.NRGBA{R: 0x23, G: 0x27, B: 0x2E, A: 0xFF}
	colMuted    = color.NRGBA{R: 0x5A, G: 0x62, B: 0x70, A: 0xFF}
	colBorder   = color.NRGBA{R: 0xC9, G: 0xCF, B: 0xD8, A: 0xFF}
	colRed      = color.NRGBA{R: 0xC0, G: 0x39, B: 0x2B, A: 0xFF}
	colLink     = color.NRGBA{R: 0x17, G: 0x69, B: 0xAA, A: 0xFF}
	colLogBg    = color.NRGBA{R: 0x1B, G: 0x1E, B: 0x24, A: 0xFF}
	colLogFg    = color.NRGBA{R: 0xC8, G: 0xD0, B: 0xDC, A: 0xFF}
)

var (
	disks    []winDisk
	nics     []winNIC
	win      *app.Window
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")
)

// setWindowIcon 给窗口设置大小图标。Gio 建窗口类时只找资源 ID
// 32512/1 的图标，而 rsrc 嵌入的图标组 ID 是 2，两边对不上，窗口类
// 图标为空，任务栏缩略图标题旁和 Alt-Tab 就显示默认图标。这里拿到
// HWND 后从 exe 资源加载图标，用 WM_SETICON 设置大小图标。
//
// 注意：这里运行在 Gio 事件协程里，窗口消息由主线程处理。绝不能用
// SendMessageW 同步等主线程处理——主线程可能正等事件协程回帧，互相
// 等待会让窗口打开即卡死。改用 PostMessageW 异步投递，且同一 HWND
// 只设置一次；也不再改窗口类（SetClassLongPtrW），WM_SETICON 已足够
// 覆盖任务栏缩略图、Alt-Tab 和标题栏图标。
var (
	iconMu   sync.Mutex
	iconHWND uintptr
)

func setWindowIcon(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	iconMu.Lock()
	if iconHWND == hwnd {
		iconMu.Unlock()
		return
	}
	iconHWND = hwnd
	iconMu.Unlock()

	go func() {
		user32 := syscall.NewLazyDLL("user32.dll")
		hInst, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
		loadImage := user32.NewProc("LoadImageW")
		getMetric := user32.NewProc("GetSystemMetrics")
		load := func(size uintptr) uintptr {
			// 图标组 ID：rsrc 生成为 2，兜底再试 1。
			for _, id := range []uintptr{2, 1} {
				h, _, _ := loadImage.Call(hInst, id, 1 /*IMAGE_ICON*/, size, size, 0x8000 /*LR_SHARED*/)
				if h != 0 {
					return h
				}
			}
			return 0
		}
		smSize, _, _ := getMetric.Call(49)  // SM_CXSMICON
		bigSize, _, _ := getMetric.Call(11) // SM_CXICON
		if smSize == 0 {
			smSize = 16
		}
		if bigSize == 0 {
			bigSize = 32
		}
		small, big := load(smSize), load(bigSize)
		post := user32.NewProc("PostMessageW")
		const wmSetIcon = 0x0080
		if small != 0 {
			post.Call(hwnd, wmSetIcon, 0 /*ICON_SMALL*/, small)
		}
		if big != 0 {
			post.Call(hwnd, wmSetIcon, 1 /*ICON_BIG*/, big)
		}
	}()
}

// ---- 窗口大小自适应屏幕 ----
// 期望高度按默认状态全部内容实测算（2026-12-31 Win11 截图逐卡量）：
// 标题栏 60 + 基本设置 177 + 网络 115 + 硬件 115 + ISO 来源 174
// + 按钮行 50 + 日志 234 + 底部栏 36 = 961。注意标签实际高度是
// 字体 ascent+descent（12sp 雅黑约 17dp），不是字号本身，按字号
// 名义值算会少约 50dp（v1.1.3 的 928 就差 33dp 要往下滑）。
// v1.1.8 还原 v1.1.7 的全面收紧（日志框、卡片内边距、区块间距
// 全部恢复原值），只缩小最下面的间隔：日志卡底部留白 18->4
// （-14），内容约 947，期望取 948，只留 1dp 余量。屏幕工作区够大就完整显示不滚动；
// 工作区放不下时窗口宽/高直接贴合工作区（高度与桌面工作区对齐，
// 不超出屏幕、不被任务栏遮住），内容靠已有的整页 List 滚动，
// 底部按钮和日志都能滚到。展开静态 IP/手动盘名等额外行后内容变高，
// 同样滚动。不设 app.MaxSize：Gio 在 Windows 下设了 MaxSize 会禁用
// 最大化按钮。
const (
	desiredWinW = 760
	desiredWinH = 948
	minWinW     = 520
	minWinH     = 480
)

type winRect struct{ Left, Top, Right, Bottom int32 }
type winPoint struct{ X, Y int32 }

// setPerMonitorV2 把当前线程设为 Per-Monitor V2 DPI 感知（与 Gio
// 窗口线程一致），这样工作区/光标等坐标都是物理像素，不被系统按
// 主屏缩放虚拟化。调用方需先 LockOSThread 且不要 Unlock（线程随
// 协程结束销毁），避免污染线程池里其它协程的 DPI 上下文。
func setPerMonitorV2(user32 *syscall.LazyDLL) {
	proc := user32.NewProc("SetThreadDpiAwarenessContext")
	if proc.Find() == nil {
		proc.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	}
}

func windowDPI(user32 *syscall.LazyDLL, hwnd uintptr) int {
	// GetDpiForWindow 是 Win10+；老系统退回系统 DPI，再退回 96。
	if hwnd != 0 {
		if proc := user32.NewProc("GetDpiForWindow"); proc.Find() == nil {
			if dpi, _, _ := proc.Call(hwnd); dpi > 0 {
				return int(dpi)
			}
		}
	}
	if proc := user32.NewProc("GetDpiForSystem"); proc.Find() == nil {
		if dpi, _, _ := proc.Call(); dpi > 0 {
			return int(dpi)
		}
	}
	return 96
}

// primaryWorkAreaDP 返回主屏工作区（去掉任务栏）的 dp 尺寸。
func primaryWorkAreaDP() (int, int, bool) {
	type result struct {
		w, h int
		ok   bool
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread() // 不 Unlock，见 setPerMonitorV2 注释
		user32 := syscall.NewLazyDLL("user32.dll")
		setPerMonitorV2(user32)
		var r winRect
		// SPI_GETWORKAREA = 0x0030
		ret, _, _ := user32.NewProc("SystemParametersInfoW").Call(
			0x0030, 0, uintptr(unsafe.Pointer(&r)), 0)
		if ret == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
			ch <- result{}
			return
		}
		dpi := windowDPI(user32, 0)
		ch <- result{
			w:  int(r.Right-r.Left) * 96 / dpi,
			h:  int(r.Bottom-r.Top) * 96 / dpi,
			ok: true,
		}
	}()
	r := <-ch
	return r.w, r.h, r.ok
}

// initialWindowSize 算启动窗口 dp 尺寸：期望尺寸不超过主屏工作区，
// 最小尺寸同样不超过工作区（小屏/高缩放下 MinSize 太大也会把窗口
// 顶出屏幕）。窗口实际落点屏幕不同时，fitWindowToWorkArea 再修正。
func initialWindowSize() (w, h, minW, minH int) {
	w, h, minW, minH = desiredWinW, desiredWinH, minWinW, minWinH
	if ww, wh, ok := primaryWorkAreaDP(); ok {
		if w > ww {
			w = ww
		}
		if h > wh {
			h = wh
		}
		if minW > ww {
			minW = ww
		}
		if minH > wh {
			minH = wh
		}
	}
	return
}

// fitWindowToWorkArea 窗口建好后按它所在显示器的工作区精确定位：
// 期望尺寸放得下就居中完整显示；放不下宽/高贴合工作区（小屏时
// 窗口高度与桌面工作区上下对齐）。用 SWP_ASYNCWINDOWPOS 异步投递，
// 不在 Gio 事件协程里同步等主线程，避免重蹈图标卡死覆辙。
func fitWindowToWorkArea(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	go func() {
		runtime.LockOSThread() // 不 Unlock，见 setPerMonitorV2 注释
		user32 := syscall.NewLazyDLL("user32.dll")
		setPerMonitorV2(user32)
		// MONITOR_DEFAULTTONEAREST = 2
		mon, _, _ := user32.NewProc("MonitorFromWindow").Call(hwnd, 2)
		if mon == 0 {
			return
		}
		var mi struct {
			CbSize  uint32
			Monitor winRect
			Work    winRect
			Flags   uint32
		}
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		ret, _, _ := user32.NewProc("GetMonitorInfoW").Call(mon, uintptr(unsafe.Pointer(&mi)))
		if ret == 0 {
			return
		}
		workW := int(mi.Work.Right - mi.Work.Left)
		workH := int(mi.Work.Bottom - mi.Work.Top)
		if workW <= 0 || workH <= 0 {
			return
		}
		dpi := windowDPI(user32, hwnd)
		width := desiredWinW * dpi / 96
		height := desiredWinH * dpi / 96
		if width > workW {
			width = workW
		}
		if height > workH {
			height = workH
		}
		x := int(mi.Work.Left) + (workW-width)/2
		y := int(mi.Work.Top) + (workH-height)/2
		// SWP_NOZORDER | SWP_NOACTIVATE | SWP_ASYNCWINDOWPOS
		user32.NewProc("SetWindowPos").Call(hwnd, 0,
			uintptr(x), uintptr(y), uintptr(width), uintptr(height),
			0x0004|0x0010|0x4000)
	}()
}

// ---- 标题栏按钮 hover ----
// 不能只靠 widget.Clickable.Hovered()：鼠标从按钮滑进标题栏拖动区
// （HTCAPTION）、缩放边框或窗口外时，Windows 不再给客户区发
// WM_POINTERUPDATE，Gio 收不到 Move/Leave，hover 状态就卡在高亮
// 不恢复。这里自己轮询光标物理位置与按钮矩形比对，滑出立刻恢复。
// 轮询 50ms 一次、只在状态变化时重绘，开销可忽略。
func (u *ui) startHoverPoll(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	u.winMu.Lock()
	u.hwnd = hwnd
	if u.hoverPollStarted {
		u.winMu.Unlock()
		return
	}
	u.hoverPollStarted = true
	u.winMu.Unlock()
	go u.hoverPollLoop()
}

func (u *ui) hoverPollLoop() {
	runtime.LockOSThread() // 不 Unlock，见 setPerMonitorV2 注释
	user32 := syscall.NewLazyDLL("user32.dll")
	setPerMonitorV2(user32)
	getCursorPos := user32.NewProc("GetCursorPos")
	clientToScreen := user32.NewProc("ClientToScreen")
	isIconic := user32.NewProc("IsIconic")
	isVisible := user32.NewProc("IsWindowVisible")
	for range time.Tick(50 * time.Millisecond) {
		u.winMu.Lock()
		hwnd, rects, cur := u.hwnd, u.winBtnRects, u.winHover
		u.winMu.Unlock()
		idx := -1
		if hwnd != 0 {
			vis, _, _ := isVisible.Call(hwnd)
			iconic, _, _ := isIconic.Call(hwnd)
			if vis != 0 && iconic == 0 {
				var pt winPoint
				if ret, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ret != 0 {
					origin := winPoint{}
					if ret, _, _ := clientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin))); ret != 0 {
						cx, cy := int(pt.X-origin.X), int(pt.Y-origin.Y)
						for i, r := range rects {
							if cx >= r.Min.X && cx < r.Max.X && cy >= r.Min.Y && cy < r.Max.Y {
								idx = i
								break
							}
						}
					}
				}
			}
		}
		if idx != cur {
			u.winMu.Lock()
			u.winHover = idx
			u.winMu.Unlock()
			if win != nil {
				win.Invalidate()
			}
		}
	}
}

func f32Pt(x, y int) f32.Point { return f32.Pt(float32(x), float32(y)) }

func u16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

// ---- 日志 ----
var (
	logMu    sync.Mutex
	logLines []string
)

func guiLog(s string) {
	logMu.Lock()
	logLines = append(logLines, s)
	logMu.Unlock()
	if win != nil {
		win.Invalidate()
	}
}

// ---- 表单数据与校验（逻辑与旧版一致） ----
type formData struct {
	Boot, NetMode, Disk, NIC, ISOSource, Version, Mirror int
	Arch                                                 int // 在线下载架构 0=x86_64 1=arm64
	FetchMode                                            int // 0=ISO内嵌 1=HTTP 2=独立分区
	Host, Pass, Pass2, CIDR, GW, DNS                     string
	DiskManual, CustomURL, LocalPath                     string
	AnswerURL, CertFP, PartitionLabel                    string
	FirstBootMode, FirstBootOrdering                     int // 方式 0=不启用 1=粘贴/选择文件 2=URL；时机 0=fully-up 1=network-online 2=before-network
	FirstBootScript, FirstBootURL                        string
	FirstBootFile                                        []byte // 选择的 ELF 二进制（与 ISO 同架构），非空优先注入
	FirstBootFileName                                    string
	CustomAnswer                                         string
}

var pendingCfg *config
var pendingUEFI bool
var pendingISO isoChoice

// applyFirstBoot 把界面首次开机脚本选项写进 config。
func applyFirstBoot(cfg *config, f formData) {
	switch f.FirstBootMode {
	case 1:
		cfg.firstBootMode = "iso"
	case 2:
		cfg.firstBootMode = "url"
	}
	cfg.firstBootScript = f.FirstBootScript
	cfg.firstBootFile = f.FirstBootFile
	cfg.firstBootFileName = f.FirstBootFileName
	cfg.firstBootURL = strings.TrimSpace(f.FirstBootURL)
	cfg.firstBootOrdering = []string{"fully-up", "network-online", "before-network"}[min(max(f.FirstBootOrdering, 0), 2)]
}

// validateFirstBoot 校验生效的首次开机脚本配置（自定义段优先）。
func validateFirstBoot(cfg *config) string {
	fb := cfg.firstBoot()
	switch fb.mode {
	case "iso":
		if len(cfg.firstBootFile) > 0 {
			if len(cfg.firstBootFile) > firstBootMaxSize {
				return "首次开机二进制超过官方上限 1 MiB"
			}
			if msg, _ := validateFirstBootELF(cfg.firstBootFile, cfg.isoArch); msg != "" {
				return "首次开机二进制不合规：" + msg
			}
			break
		}
		script := cfg.normalizedFirstBootScript()
		if script == "" {
			if fb.custom {
				return "自定义配置里 [first-boot] 是 from-iso，但还没填脚本/选文件：请到「高级 → 首次开机脚本」选「粘贴/选择文件」填入脚本或选择二进制（会注入 ISO 根目录 proxmox-first-boot）"
			}
			return "首次开机脚本选了「粘贴/选择文件」但内容为空，请填脚本、选择文件或改回不启用"
		}
		if len(script) > firstBootMaxSize {
			return "首次开机脚本超过官方上限 1 MiB，请精简"
		}
	case "url":
		u, err := url.Parse(fb.url)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "首次开机脚本 URL 格式不对，应为 http://主机/first-boot.sh 这类完整地址"
		}
	}
	return ""
}

// prepareFor 按界面选项生成 config 并校验。export=false 为本机安装
// （arm64 ISO 拦截，当前 x86 机器装不了）；export=true 为导出自动
// 安装 ISO（arm64 完整支持，刻 U 盘到 ARM 机器装）。
func prepareFor(f formData, export bool) (summary string, warnings []string, errMsg string) {
	cfg := &config{password: f.Pass, customAnswer: f.CustomAnswer,
		answerURL: strings.TrimSpace(f.AnswerURL), certFP: strings.TrimSpace(f.CertFP),
		partitionLabel: strings.TrimSpace(f.PartitionLabel)}
	switch f.FetchMode {
	case 1:
		cfg.fetchMode = "http"
	case 2:
		cfg.fetchMode = "partition"
	default:
		cfg.fetchMode = "iso"
	}
	applyFirstBoot(cfg, f)
	// 首次开机二进制校验要等 ISO 架构定下来（见下面 iso 确定后）。
	if cfg.fetchMode == "http" {
		if cfg.answerURL != "" {
			u, err := url.Parse(cfg.answerURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return "", nil, "answer URL 格式不对，应为 http://主机:8080/answer 这类完整地址（留空则由 DHCP/DNS 提供）"
			}
			if cfg.certFP != "" && u.Scheme != "https" {
				return "", nil, "证书指纹只用于 https:// 的 answer URL，http:// 请清空指纹"
			}
		}
		if cfg.certFP != "" {
			hexOnly := strings.ReplaceAll(cfg.certFP, ":", "")
			valid := len(hexOnly) == 64
			for _, r := range hexOnly {
				if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
					valid = false
				}
			}
			if !valid {
				return "", nil, "证书指纹应为 SHA256 指纹（64 位十六进制，可带冒号分隔）"
			}
		}
	}
	if cfg.fetchMode == "partition" {
		label := cfg.partitionLabelOrDefault()
		if len(label) > 64 || strings.ContainsAny(label, "/\\\"\x00") {
			return "", nil, "分区卷标格式不对（不要含 / 或 \\，长度不超过 64）"
		}
	}
	// http/partition 模式 answer 由服务端/分区提供，界面密码不注入 ISO，
	// 不强制校验；iso 内嵌模式才校验密码。
	if cfg.fetchMode == "iso" {
		if len(cfg.password) < 8 {
			return "", nil, "root 密码至少 8 位"
		}
		if f.Pass2 != cfg.password {
			return "", nil, "两次密码不一致"
		}
	}
	host := strings.TrimSpace(f.Host)
	if host == "" {
		host = "pve"
	}
	if strings.Contains(host, ".") {
		cfg.fqdn = host
	} else {
		cfg.fqdn = host + ".local"
	}
	cfg.static = f.NetMode == 1
	if cfg.static {
		cfg.cidr, cfg.gateway, cfg.dns = strings.TrimSpace(f.CIDR), strings.TrimSpace(f.GW), strings.TrimSpace(f.DNS)
		if cfg.fetchMode == "iso" && (cfg.cidr == "" || cfg.gateway == "" || cfg.dns == "") {
			return "", nil, "静态 IP 需填 IP/掩码、网关、DNS"
		}
	}
	if f.Disk == len(disks)+1 {
		cfg.disk = strings.TrimSpace(f.DiskManual)
		if cfg.disk == "" {
			return "", nil, "请输入手动盘名（如 sda / nvme0n1）"
		}
		cfg.diskDesc = "手动盘名 " + cfg.disk
	} else {
		applyDisk(cfg, disks, f.Disk-1)
	}
	applyNIC(cfg, nics, f.NIC-1)

	var iso isoChoice
	if f.ISOSource == 1 {
		p := strings.Trim(f.LocalPath, "\"' ")
		v, arch, err := validatePVEISO(p)
		if err != nil {
			return "", nil, "ISO 校验失败：" + err.Error()
		}
		if known, ok := checkVersion(v); known && !ok {
			return "", nil, fmt.Sprintf("PVE %s 低于 8.2，不支持官方自动安装，已拦截。请换 8.2 及以上原版 ISO。", v)
		} else if !known {
			warnings = append(warnings, "无法从文件名识别 ISO 版本。官方自动安装需 PVE 8.2 及以上原版镜像，第三方修改镜像可能不兼容。")
		}
		if arch == "" {
			warnings = append(warnings, "无法识别 ISO 架构，按 x86_64 处理；arm64 ISO 请用官方文件名（带 -arm64）。")
			arch = "amd64"
		}
		iso = isoChoice{localPath: p, version: v, isoName: filepath.Base(p), arch: arch}
	} else {
		arch := "amd64"
		if f.Arch == 1 {
			arch = "arm64"
		}
		versions := pveVersionsForArch(arch)
		if f.Version < 0 || f.Version >= len(versions) {
			f.Version = 0
		}
		version := versions[f.Version]
		iso = isoChoice{version: version, isoName: isoNameFor(version, arch), arch: arch}
		if f.Mirror == len(downloadSources) {
			u := strings.TrimSpace(f.CustomURL)
			if u == "" {
				return "", nil, "请输入自定义下载链接"
			}
			if v := versionFromName(u); v != "" {
				if known, ok := checkVersion(v); known && !ok {
					return "", nil, fmt.Sprintf("链接中的 PVE %s 低于 8.2，不支持官方自动安装，已拦截。", v)
				}
			} else {
				warnings = append(warnings, "无法从链接识别版本，官方自动安装需 PVE 8.2 及以上原版镜像。")
			}
			if a := archFromName(u); a != "" {
				iso.arch = a
			}
			if base := filepath.Base(strings.Split(strings.Split(u, "?")[0], "#")[0]); strings.HasSuffix(strings.ToLower(base), ".iso") {
				iso.isoName = base
			} else {
				iso.isoName = isoNameFor(version, iso.arch)
			}
			iso.urls = []string{u}
			iso.custom = true
		} else {
			first := f.Mirror
			if first < 0 || first >= len(downloadSources) {
				first = 0
			}
			for i := range downloadSources {
				iso.urls = append(iso.urls, downloadSources[(first+i)%len(downloadSources)].base+iso.isoName)
			}
		}
	}
	cfg.isoArch = iso.arch
	if iso.arch == "arm64" && !export {
		return "", nil, "当前选的是 arm64 ISO，本机是 x86 机器装不了。请到「高级 → 导出自动安装 ISO」导出后刻 U 盘，到 ARM 机器上安装；或把架构改回 x86_64。"
	}
	if msg := validateFirstBoot(cfg); msg != "" {
		return "", nil, msg
	}
	if cfg.firstBootEnabled() {
		// 官方 [first-boot] 自 PVE 8.3-1 引入，8.2 不认。
		if known, _ := checkVersion(iso.version); known {
			parts := strings.Split(iso.version, ".")
			if len(parts) == 2 && parts[0] == "8" {
				var minor int
				fmt.Sscanf(parts[1], "%d", &minor)
				if minor < 3 {
					return "", nil, fmt.Sprintf("首次开机脚本需 PVE 8.3 及以上（当前 %s），请换新版 ISO 或在「高级」里关闭首次开机脚本", iso.version)
				}
			}
		} else {
			warnings = append(warnings, "首次开机脚本需 PVE 8.3 及以上 ISO，请确认版本。")
		}
		if cfg.fetchMode != "iso" && !cfg.firstBoot().custom {
			warnings = append(warnings, "answer 获取方式不是 ISO 内嵌：首次开机脚本段已写进导出的 answer.toml，但服务端/分区里的 answer 也必须含 [first-boot] 才会生效（脚本/二进制文件已注入 ISO）。")
		}
	}
	uefi, _ := detectUEFI()
	switch f.Boot {
	case 1:
		uefi = true
	case 2:
		uefi = false
	}
	if cfg.fetchMode == "partition" && cfg.partitionLabelOrDefault() != "proxmox-ais" {
		// 官方：自定义分区卷标自 PVE 8.3-1 起支持
		if known, ok := checkVersion(iso.version); known {
			parts := strings.Split(iso.version, ".")
			if ok && len(parts) == 2 && parts[0] == "8" {
				var minor int
				fmt.Sscanf(parts[1], "%d", &minor)
				if minor < 3 {
					return "", nil, fmt.Sprintf("自定义分区卷标需 PVE 8.3 及以上（当前 %s），请换新版 ISO 或用默认卷标 proxmox-ais", iso.version)
				}
			}
		} else {
			warnings = append(warnings, "自定义分区卷标需 PVE 8.3 及以上 ISO，请确认版本。")
		}
	}
	if uefi {
		if out, _ := run("reg", "query", `HKLM\SYSTEM\CurrentControlSet\Control\SecureBoot\State`, "/v", "UEFISecureBootEnabled"); strings.Contains(out, "0x1") {
			warnings = append(warnings, "Secure Boot 已开启，GRUB 无法引导。请进 BIOS 关闭后重试。")
		}
	}
	diskDesc := cfg.diskDesc
	if diskDesc == "" {
		diskDesc = "自动（第一块 SATA/NVMe/SCSI 硬盘）"
	}
	nicDesc := cfg.nicDesc
	if nicDesc == "" {
		nicDesc = "自动（第一块有线网卡）"
	}
	netDesc := "DHCP 自动"
	if cfg.static {
		netDesc = "静态 IP " + cfg.cidr
	}
	verDesc := iso.version
	if verDesc == "" {
		verDesc = "（本地 ISO）"
	}
	verDesc += "（" + archDisplay(iso.arch) + "）"
	if cfg.fetchMode == "iso" {
		summary = fmt.Sprintf("目标硬盘：%s\n该硬盘将被全部清空，Windows 和所有数据都会被删除，且无法恢复！\n\n安装版本：PVE %s\n引导方式：%s\nanswer 获取：%s\n主机名：%s\n网卡：%s\n网络：%s\n\n请确认已备份重要数据。",
			diskDesc, verDesc, map[bool]string{true: "UEFI", false: "BIOS/Legacy"}[uefi], cfg.fetchDesc(), cfg.fqdn, nicDesc, netDesc)
		if strings.TrimSpace(cfg.customAnswer) != "" {
			summary += "\n\n⚠ 本次使用自定义 answer.toml 配置（自定义配置中编辑的版本），不再使用界面选项自动生成的配置。"
		}
	} else {
		summary = fmt.Sprintf("目标硬盘：%s\n该硬盘将被全部清空，Windows 和所有数据都会被删除，且无法恢复！\n\n安装版本：PVE %s\n引导方式：%s\nanswer 获取：%s\n\n主机名/密码/网络等由获取到的 answer.toml 决定，界面里填的不会注入 ISO。请确保服务端/分区里的 answer 选定的目标硬盘与上面一致。\n\n请确认已备份重要数据。",
			diskDesc, verDesc, map[bool]string{true: "UEFI", false: "BIOS/Legacy"}[uefi], cfg.fetchDesc())
		if cfg.fetchMode == "http" {
			summary += "\n\n安装环境靠 DHCP 联网拉取 answer，请确保网线/DHCP 正常，服务端已启动。"
		} else {
			summary += fmt.Sprintf("\n\n请先把 answer.toml 放到卷标为 %s 的分区根目录，重启时该分区要能被机器读到。", cfg.partitionLabelOrDefault())
		}
	}
	if d := cfg.firstBootDesc(); d != "" {
		summary += "\n\n" + d + "（需 PVE 8.3+）。"
	}
	pendingCfg, pendingUEFI, pendingISO = cfg, uefi, iso
	return summary, warnings, ""
}

func doInstall(onDone func(bool)) {
	cfg, uefi, iso := pendingCfg, pendingUEFI, pendingISO
	guiLog("========== 开始制作 ==========")
	guiLog("目标硬盘: " + cfg.diskDesc)
	guiLog("answer 获取方式: " + cfg.fetchDesc())
	if d := cfg.firstBootDesc(); d != "" {
		guiLog(d)
	}
	for _, line := range strings.Split(cfg.answerTOML(), "\n") {
		if strings.HasPrefix(line, "filter") || strings.HasPrefix(line, "disk-list") {
			guiLog("  " + line)
		}
	}
	go func() {
		ok := true
		defer func() {
			if r := recover(); r != nil {
				ok = false
				if fe, is := r.(fatalError); is {
					guiLog("[错误] " + fe.msg)
				} else {
					guiLog(fmt.Sprintf("[错误] %v", r))
				}
			}
			onDone(ok)
			if win != nil {
				win.Invalidate()
			}
		}()
		runInstall(cfg, uefi, iso)
	}()
}

// currentConfig 按当前界面选项宽松生成 config（不校验密码/ISO），
// 供高级配置编辑器实时显示自动生成的 answer.toml。
func currentConfig(f formData) *config {
	cfg := &config{password: f.Pass, answerURL: strings.TrimSpace(f.AnswerURL),
		certFP: strings.TrimSpace(f.CertFP), partitionLabel: strings.TrimSpace(f.PartitionLabel)}
	switch f.FetchMode {
	case 1:
		cfg.fetchMode = "http"
	case 2:
		cfg.fetchMode = "partition"
	default:
		cfg.fetchMode = "iso"
	}
	host := strings.TrimSpace(f.Host)
	if host == "" {
		host = "pve"
	}
	if strings.Contains(host, ".") {
		cfg.fqdn = host
	} else {
		cfg.fqdn = host + ".local"
	}
	cfg.static = f.NetMode == 1
	if cfg.static {
		cfg.cidr, cfg.gateway, cfg.dns = strings.TrimSpace(f.CIDR), strings.TrimSpace(f.GW), strings.TrimSpace(f.DNS)
	}
	if f.Disk == len(disks)+1 {
		cfg.disk = strings.TrimSpace(f.DiskManual)
		cfg.diskDesc = "手动盘名 " + cfg.disk
	} else {
		applyDisk(cfg, disks, f.Disk-1)
	}
	applyNIC(cfg, nics, f.NIC-1)
	applyFirstBoot(cfg, f)
	return cfg
}

// validateAnswerTOML 简单校验：必填段/必填键、每行格式、引号配平。
// 只做基本检查，不代替官方 validate-answer。
func validateAnswerTOML(txt string) string {
	if strings.TrimSpace(txt) == "" {
		return "配置为空"
	}
	sections := map[string]bool{}
	keys := map[string]bool{}
	section := ""
	for i, raw := range strings.Split(txt, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") || len(line) < 3 {
				return fmt.Sprintf("第 %d 行段标题格式错误：%s", i+1, line)
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			if section == "" {
				return fmt.Sprintf("第 %d 行段名为空", i+1)
			}
			sections[section] = true
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			return fmt.Sprintf("第 %d 行格式错误（应为 key = value）：%s", i+1, line)
		}
		if section == "" {
			return fmt.Sprintf("第 %d 行在任何 [段] 之前", i+1)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if key == "" || val == "" {
			return fmt.Sprintf("第 %d 行键或值为空", i+1)
		}
		if strings.Count(strings.ReplaceAll(val, `\"`, ""), `"`)%2 != 0 {
			return fmt.Sprintf("第 %d 行引号不配平", i+1)
		}
		if strings.HasPrefix(val, "[") && !strings.HasSuffix(val, "]") {
			return fmt.Sprintf("第 %d 行数组未闭合（多行数组请写成一行）", i+1)
		}
		keys[section+"."+key] = true
	}
	for _, sec := range []string{"global", "network", "disk-setup"} {
		if !sections[sec] {
			return "缺少必填段 [" + sec + "]"
		}
	}
	if !keys["global.root-password"] && !keys["global.root-password-hashed"] {
		return "缺少 global.root-password（或 root-password-hashed）"
	}
	if !keys["global.fqdn"] && !keys["global.fqdn.source"] {
		return "缺少 global.fqdn"
	}
	if !keys["network.source"] {
		return "缺少 network.source"
	}
	if !keys["disk-setup.filesystem"] {
		return "缺少 disk-setup.filesystem"
	}
	hasDisk := false
	for k := range keys {
		if k == "disk-setup.disk-list" || strings.HasPrefix(k, "disk-setup.filter.") {
			hasDisk = true
		}
	}
	if !hasDisk {
		return "缺少 disk-setup 的 disk-list 或 filter.* 选盘设置"
	}
	if sections["first-boot"] {
		kv, _ := parseFirstBootSection(txt)
		switch kv["source"] {
		case "from-iso":
		case "from-url":
			if kv["url"] == "" {
				return "[first-boot] source = \"from-url\" 时必须填 url"
			}
		default:
			return "[first-boot] source 只能是 \"from-iso\" 或 \"from-url\"（官方没有 from-dhcp）"
		}
		if o := kv["ordering"]; o != "" && o != "before-network" && o != "network-online" && o != "fully-up" {
			return "[first-boot] ordering 只能是 before-network / network-online / fully-up"
		}
	}
	return ""
}

type openFileName struct {
	lStructSize                    uint32
	hwndOwner, hInstance           uintptr
	lpstrFilter, lpstrCustomFilter *uint16
	nMaxCustFilter, nFilterIndex   uint32
	lpstrFile                      *uint16
	nMaxFile                       uint32
	lpstrFileTitle                 *uint16
	nMaxFileTitle                  uint32
	lpstrInitialDir, lpstrTitle    *uint16
	flags                          uint32
	nFileOffset, nFileExtension    uint16
	lpstrDefExt                    *uint16
	lCustData                      uintptr
	lpfnHook, lpTemplateName       uintptr
}

func browseISO() string {
	buf := make([]uint16, 1024)
	ofn := openFileName{lStructSize: uint32(unsafe.Sizeof(openFileName{})),
		lpstrFilter: u16("ISO 镜像\x00*.iso\x00所有文件\x00*.*\x00"), lpstrFile: &buf[0], nMaxFile: 1024,
		lpstrTitle: u16("选择 PVE ISO（需 8.2 及以上原版镜像）"), flags: 0x00001000 | 0x00000800}
	r, _, _ := comdlg32.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&ofn)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// browseFirstBootFile 选择首次开机脚本/二进制文件，owner 设主窗口
// 使系统文件对话框对主窗口模态。
func (u *ui) browseFirstBootFile() string {
	buf := make([]uint16, 1024)
	ofn := openFileName{lStructSize: uint32(unsafe.Sizeof(openFileName{})),
		hwndOwner:   u.hwnd,
		lpstrFilter: u16("脚本/二进制\x00*.sh;*.bash;*.elf;*.bin\x00所有文件\x00*.*\x00"),
		lpstrFile:   &buf[0], nMaxFile: 1024,
		lpstrTitle: u16("选择首次开机脚本或 Linux 二进制（最大 1 MiB）"),
		flags:      0x00001000 | 0x00000800} // OFN_FILEMUSTEXIST | OFN_PATHMUSTEXIST
	r, _, _ := comdlg32.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&ofn)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func saveFile(defaultName, filter, title, defExt string) string {
	buf := make([]uint16, 1024)
	copy(buf, syscall.StringToUTF16(defaultName))
	ofn := openFileName{lStructSize: uint32(unsafe.Sizeof(openFileName{})),
		lpstrFilter: u16(filter), lpstrFile: &buf[0], nMaxFile: 1024,
		lpstrTitle: u16(title), lpstrDefExt: u16(defExt),
		flags: 0x00000002 | 0x00000800} // OFN_OVERWRITEPROMPT | OFN_PATHMUSTEXIST
	r, _, _ := comdlg32.NewProc("GetSaveFileNameW").Call(uintptr(unsafe.Pointer(&ofn)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func saveISO(defaultName string) string {
	return saveFile(defaultName, "ISO 镜像\x00*.iso\x00所有文件\x00*.*\x00", "导出自动安装 ISO", "iso")
}

// ---- 字体：运行时加载系统字体，零嵌入大字体 ----
// 内存教训（2026-12-31 实测占 500MB）：旧版把 9 个系统字体文件全部
// ReadFile + ParseCollection 全 face 解析。go-text 的 NewFont 会把每个
// face 的全部表（glyf/cmap/hmtx…）解析成 Go 结构常驻内存，一个 CJK
// 字体集合全解析实测 204MB 堆，只解析第一个 face 只要约 19MB。
// 现在：按优先级只加载第一个可用的字体、只解析集合的第一个 face、
// 直接用文件句柄读（不整文件进内存），且关掉 Gio 默认的系统字体扫描
// （NoSystemFonts，否则 fontscan 还会再扫一遍全部系统字体）。
type singleFace struct{ f *gtfont.Font }

func (s singleFace) Face() *gtfont.Face { return gtfont.NewFace(s.f) }

var fontFiles []*os.File // 保持字体文件句柄存活（解析后表已常驻，句柄本身不占内存）

// loadFirstFace 只解析字体文件/集合的第一个 face。
func loadFirstFace(path string) (font.FontFace, bool) {
	f, err := os.Open(path)
	if err != nil {
		return font.FontFace{}, false
	}
	loaders, err := gtot.NewLoaders(f)
	if err != nil || len(loaders) == 0 {
		f.Close()
		return font.FontFace{}, false
	}
	ft, err := gtfont.NewFont(loaders[0])
	if err != nil {
		f.Close()
		return font.FontFace{}, false
	}
	fontFiles = append(fontFiles, f)
	return font.FontFace{
		Face: singleFace{f: ft},
		Font: opentype.DescriptionToFont(ft.Describe()),
	}, true
}

func loadTheme() *material.Theme {
	var faces []font.FontFace
	fontDir := filepath.Join(os.Getenv("WINDIR"), "Fonts")
	if os.Getenv("WINDIR") == "" {
		fontDir = `C:\Windows\Fonts`
	}
	// 只取第一个能用的中文字体：界面只用常规字重，一个足够；
	// 其余仅作该字体缺失时的兜底，不再全部加载。
	for _, name := range []string{"msyh.ttc", "simhei.ttf", "deng.ttf", "simsun.ttc", "msjh.ttc", "segoeui.ttf", "arial.ttf", "tahoma.ttf"} {
		if face, ok := loadFirstFace(filepath.Join(fontDir, name)); ok {
			faces = append(faces, face)
			break
		}
	}
	// 再补一个小体积西文字体兜底符号字形（⚠ ↗ ✓ ▾ 等），成本仅几 MB。
	for _, name := range []string{"seguisym.ttf", "segoeui.ttf"} {
		if face, ok := loadFirstFace(filepath.Join(fontDir, name)); ok {
			faces = append(faces, face)
			break
		}
	}
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
	th.Palette.Bg = colBg
	th.Palette.Fg = colText
	th.Palette.ContrastBg = colOrange
	th.Palette.ContrastFg = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	return th
}

// ---- 下拉组件（浮层 overlay，不挤压布局） ----
type dropdown struct {
	click    widget.Clickable
	backdrop widget.Clickable
	opts     []widget.Clickable
	list     layout.List
	open     bool
	sel      int
	items    []string
}

var allDropdowns []*dropdown

func dd(th *material.Theme, d *dropdown) layout.Widget {
	found := false
	for _, x := range allDropdowns {
		if x == d {
			found = true
		}
	}
	if !found {
		allDropdowns = append(allDropdowns, d)
	}
	return func(gtx layout.Context) layout.Dimensions { return d.layout(gtx, th) }
}

func (d *dropdown) layout(gtx layout.Context, th *material.Theme) layout.Dimensions {
	// 先处理浮层事件（选项/点击外部），避免与触发框同帧重复触发
	handled := false
	if d.open {
		for i := range d.opts {
			if d.opts[i].Clicked(gtx) {
				d.sel = i
				d.open = false
				handled = true
			}
		}
		if d.backdrop.Clicked(gtx) {
			d.open = false
			handled = true
		}
	}
	if d.click.Clicked(gtx) && !handled {
		d.open = !d.open
		if d.open {
			for _, x := range allDropdowns {
				if x != d {
					x.open = false
				}
			}
		}
	}

	width := gtx.Constraints.Max.X
	// 触发框：固定高度，与输入框对齐
	gtx.Constraints.Min.Y = gtx.Dp(28)
	dims := d.click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		border := colBorder
		if d.open || d.click.Hovered() {
			border = colOrange
		}
		return box(gtx, colCard, border, func(gtx layout.Context) layout.Dimensions {
			return centerV(28, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							l := material.Label(th, 13, d.items[d.sel])
							l.Color = colText
							l.MaxLines = 1
							l.LineHeight = 13
							l.LineHeightScale = 1
							return l.Layout(gtx)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							// 矢量三角箭头（字体 ▾ 11sp 太小，2026-12-31 用户反馈）：
							// 占位 16x10dp，三角 9x5.5dp 居中（12x7 太大，用户反馈取中间值），尺寸恒定、悬停不变形，
							// 仅颜色加深；展开时翻转朝上。
							w, h := gtx.Dp(16), gtx.Dp(10)
							tw, th2 := gtx.Dp(9), gtx.Dp(5.5)
							x0, y0 := (w-tw)/2, (h-th2)/2
							col := colMuted
							if d.open || d.click.Hovered() {
								col = colText
							}
							var path clip.Path
							path.Begin(gtx.Ops)
							if d.open {
								path.MoveTo(f32Pt(x0, y0+th2))
								path.LineTo(f32Pt(x0+tw, y0+th2))
								path.LineTo(f32Pt(x0+tw/2, y0))
							} else {
								path.MoveTo(f32Pt(x0, y0))
								path.LineTo(f32Pt(x0+tw, y0))
								path.LineTo(f32Pt(x0+tw/2, y0+th2))
							}
							path.Close()
							paint.FillShape(gtx.Ops, col, clip.Outline{Path: path.End()}.Op())
							return layout.Dimensions{Size: image.Pt(w, h)}
						}),
					)
				})
			})(gtx)
		})
	})

	if d.open {
		// 浮层：Defer 到帧末绘制，覆盖在所有内容之上，不占布局空间
		macro := op.Record(gtx.Ops)
		// 点击外部关闭的透明遮罩（覆盖全窗）
		func() {
			defer op.Offset(image.Pt(-3000, -3000)).Push(gtx.Ops).Pop()
			bg := gtx
			bg.Constraints.Min = image.Pt(6000, 6000)
			bg.Constraints.Max = image.Pt(6000, 6000)
			d.backdrop.Layout(bg, func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(6000, 6000)}
			})
		}()
		// 选项浮层：与触发框同宽，紧贴其下方
		func() {
			defer op.Offset(image.Pt(0, dims.Size.Y+gtx.Dp(4))).Push(gtx.Ops).Pop()
			pg := gtx
			pg.Constraints.Min.X = width
			pg.Constraints.Max.X = width
			rowH := gtx.Dp(34)
			maxH := rowH*8 + gtx.Dp(8)
			if h := rowH*len(d.items) + gtx.Dp(8); h < maxH {
				maxH = h
			}
			pg.Constraints.Min.Y = maxH
			pg.Constraints.Max.Y = maxH
			// 阴影
			func() {
				defer op.Offset(image.Pt(0, gtx.Dp(3))).Push(pg.Ops).Pop()
				r := clip.RRect{Rect: image.Rectangle{Max: image.Pt(width, maxH)}, NE: 8, NW: 8, SE: 8, SW: 8}
				paint.FillShape(pg.Ops, color.NRGBA{R: 0x23, G: 0x27, B: 0x2E, A: 0x33}, r.Op(pg.Ops))
			}()
			box(pg, colCard, colBorder, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Pt(width, maxH)
				gtx.Constraints.Max = image.Pt(width, maxH)
				return layout.Inset{Top: 4, Bottom: 4, Left: 4, Right: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					d.list.Axis = layout.Vertical
					return d.list.Layout(gtx, len(d.items), func(gtx layout.Context, i int) layout.Dimensions {
						gtx.Constraints.Min.Y = rowH
						gtx.Constraints.Max.Y = rowH
						return d.opts[i].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							bg := colCard
							fg := colText
							if i == d.sel {
								bg = color.NRGBA{R: 0xFD, G: 0xEF, B: 0xE2, A: 0xFF}
								fg = colOrange
							} else if d.opts[i].Hovered() {
								bg = color.NRGBA{R: 0xF3, G: 0xF4, B: 0xF6, A: 0xFF}
							}
							return box(gtx, bg, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
								return centerV(34, func(gtx layout.Context) layout.Dimensions {
									return layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
											layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
												l := material.Label(th, 13, d.items[i])
												l.Color = fg
												l.MaxLines = 1
												l.LineHeight = 13
												l.LineHeightScale = 1
												return l.Layout(gtx)
											}),
											layout.Rigid(func(gtx layout.Context) layout.Dimensions {
												if i != d.sel {
													return layout.Dimensions{}
												}
												l := material.Label(th, 13, "✓")
												l.Color = colOrange
												l.LineHeight = 13
												l.LineHeightScale = 1
												return l.Layout(gtx)
											}),
										)
									})
								})(gtx)
							})
						})
					})
				})
			})
		}()
		op.Defer(gtx.Ops, macro.Stop())
	}
	return dims
}

// box 圆角背景+边框
func box(gtx layout.Context, bg, border color.NRGBA, w layout.Widget) layout.Dimensions {
	macro := op.Record(gtx.Ops)
	dims := w(gtx)
	call := macro.Stop()
	r := clip.RRect{Rect: image.Rectangle{Max: dims.Size}, NE: 6, NW: 6, SE: 6, SW: 6}
	paint.FillShape(gtx.Ops, bg, r.Op(gtx.Ops))
	if border.A > 0 {
		paint.FillShape(gtx.Ops, border, clip.Stroke{Path: r.Path(gtx.Ops), Width: 1}.Op())
	}
	call.Add(gtx.Ops)
	return dims
}

// centerV 在固定高度容器内垂直居中子控件：实测子控件高度后偏移，
// 不靠 padding 猜。配合单行文字 LineHeight=字号，字形视觉居中
// （微软雅黑默认行高盒子比字形高且字形贴顶，只靠 Flex Middle 会偏上）。
func centerV(height unit.Dp, w layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		h := gtx.Dp(height)
		macro := op.Record(gtx.Ops)
		cg := gtx
		cg.Constraints.Min.Y = 0
		if cg.Constraints.Max.Y > h {
			cg.Constraints.Max.Y = h
		}
		dims := w(cg)
		call := macro.Stop()
		y := (h - dims.Size.Y) / 2
		if y < 0 {
			y = 0
		}
		defer op.Offset(image.Pt(0, y)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(dims.Size.X, h), Baseline: dims.Baseline + y}
	}
}

// label 单行标签：行高=字号，字形在行高盒子里居中。
func label(th *material.Theme, size unit.Sp, txt string, col color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := material.Label(th, size, txt)
		l.Color = col
		l.LineHeight = size
		l.LineHeightScale = 1
		return l.Layout(gtx)
	}
}

// labelMulti 多行标签（弹窗正文）：行高 1.45 倍保证可读。
func labelMulti(th *material.Theme, size unit.Sp, txt string, col color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := material.Label(th, size, txt)
		l.Color = col
		l.LineHeightScale = 1.45
		return l.Layout(gtx)
	}
}

// flexSpacer 弹性空白：必须把分配到的宽度作为实际尺寸返回，
// 否则 Gio Flex 会按 0 宽排后续控件，按钮就会紧挨在一起。
func flexSpacer(gtx layout.Context) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 0)}
}

// linkLabel 链接样式文字：蓝色、下划线、hover 变橙、手型光标。
func linkLabel(th *material.Theme, click *widget.Clickable, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			col := colLink
			if click.Hovered() {
				col = colOrange
			}
			dims := label(th, 12, txt, col)(gtx)
			lineH := gtx.Dp(1)
			if lineH < 1 {
				lineH = 1
			}
			y := dims.Size.Y - lineH
			paint.FillShape(gtx.Ops, col, clip.Rect{
				Min: image.Pt(0, y),
				Max: image.Pt(dims.Size.X, y+lineH),
			}.Op())
			return dims
		})
	}
}

// btn 自定义按钮：固定高度 + 文字实测垂直居中（material.Button 无行高设置，
// 雅黑下文字偏上）。禁用时灰化，hover 时背景微调。
func btn(th *material.Theme, click *widget.Clickable, txt string, bg, fg color.NRGBA, height, padX unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			b, f := bg, fg
			if !gtx.Enabled() {
				b = color.NRGBA{R: (bg.R + 0xEE) / 2, G: (bg.G + 0xF0) / 2, B: (bg.B + 0xF3) / 2, A: 0xFF}
				f = colMuted
			} else if click.Hovered() {
				b = color.NRGBA{R: uint8(float32(bg.R) * 0.92), G: uint8(float32(bg.G) * 0.92), B: uint8(float32(bg.B) * 0.92), A: 0xFF}
			}
			border := color.NRGBA{}
			if bg == colCard {
				border = colBorder
			}
			return box(gtx, b, border, centerV(height, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: padX, Right: padX}.Layout(gtx, label(th, 13, txt, f))
			}))
		})
	}
}

func field(th *material.Theme, name string, w layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(label(th, 12, name, colMuted)),
			layout.Rigid(layout.Spacer{Height: 4}.Layout),
			layout.Rigid(w),
		)
	}
}

func editorField(th *material.Theme, ed *widget.Editor, hint string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.Y = gtx.Dp(28)
		return box(gtx, colCard, colBorder, func(gtx layout.Context) layout.Dimensions {
			return centerV(28, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					e := material.Editor(th, ed, hint)
					e.Color = colText
					e.HintColor = colMuted
					e.TextSize = 13
					e.LineHeight = 13
					e.LineHeightScale = 1
					return e.Layout(gtx)
				})
			})(gtx)
		})
	}
}

func card(th *material.Theme, title string, body layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return box(gtx, colCard, color.NRGBA{R: 0xDF, G: 0xE3, B: 0xE9, A: 0xFF}, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 14, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								sz := image.Pt(gtx.Dp(3), gtx.Dp(14))
								paint.FillShape(gtx.Ops, colOrange, clip.Rect{Max: sz}.Op())
								return layout.Dimensions{Size: sz}
							}),
							layout.Rigid(layout.Spacer{Width: 8}.Layout),
							layout.Rigid(label(th, 13, title, colText)),
						)
					}),
					layout.Rigid(layout.Spacer{Height: 10}.Layout),
					layout.Rigid(body),
				)
			})
		})
	}
}

func twoCol(a, b layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if gtx.Constraints.Max.X < gtx.Dp(560) {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(a), layout.Rigid(layout.Spacer{Height: 10}.Layout), layout.Rigid(b))
		}
		return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
			layout.Flexed(1, a), layout.Rigid(layout.Spacer{Width: 16}.Layout), layout.Flexed(1, b))
	}
}

func rows(ws ...layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		var ch []layout.FlexChild
		for i, w := range ws {
			if i > 0 {
				ch = append(ch, layout.Rigid(layout.Spacer{Height: 10}.Layout))
			}
			ch = append(ch, layout.Rigid(w))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, ch...)
	}
}

// ---- 主界面 ----
type ui struct {
	th *material.Theme

	boot, netMode, disk, nic, isoSource, version, mirror dropdown
	arch                                                 dropdown
	versionArch                                          int // version 下拉当前对应的架构下标
	host, pass, pass2, cidr, gw, dns                     widget.Editor
	diskManual, customURL, localPath                     widget.Editor

	startBtn, rebootBtn, browseBtn widget.Clickable
	customBtn                      widget.Clickable
	advBtn, advExport, advClose    widget.Clickable
	advExportAnswer                widget.Clickable
	advAutopveLink                 widget.Clickable
	fetchMode                      dropdown
	answerURL, certFP              widget.Editor
	partitionLabel                 widget.Editor
	firstBootMode, firstBootTiming dropdown
	firstBootScript, firstBootURL  widget.Editor
	firstBootFileBtn               widget.Clickable
	firstBootClearBtn              widget.Clickable
	firstBootFileData              []byte // 已选 ELF 二进制（与 ISO 同架构）
	firstBootFileName              string // 已选文件名（脚本/二进制）
	firstBootFileInfo              string // 已选文件说明/警告
	firstBootLoadedScript          string // 选文件读入编辑框时的脚本快照，改动后文件名失效
	modalBackdrop                  widget.Clickable
	advPanelOpen                   bool
	advPanelErr                    string
	advPanelList                   layout.List
	exporting                      bool
	advSave, advCancel, advReset   widget.Clickable
	advDocLink                     widget.Clickable
	advEditor                      widget.Editor
	advOpen                        bool
	advErr                         string
	customAnswer                   string
	minBtn, maxBtn, closeBtn       widget.Clickable
	hwnd                           uintptr
	winHover                       int // 标题栏按钮 hover 下标，-1 无
	winBtnRects                    [3]image.Rectangle
	winMu                          sync.Mutex
	hoverPollStarted               bool
	projectLink, updateLink        widget.Clickable
	checkUpdateBtn                 widget.Clickable
	updateTag, updateURL           string // 有新版时非空
	updateMsg                      string // 底部栏右侧状态文字
	updateChecking                 bool
	maximized                      bool
	modalOK, modalCancel           widget.Clickable

	admin   bool
	running bool
	doneOK  bool
	modal   *modalState
	page    layout.List
	logList layout.List
	logSeen int
	iconOp  paint.ImageOp
}

type modalState struct {
	title, body, okText string
	danger              bool
	onOK                func()
}

func newDropdown(items []string) dropdown {
	return dropdown{items: items, opts: make([]widget.Clickable, len(items))}
}

func main() {
	// 工具型程序内存优先：GC 更勤一点，堆不翻倍膨胀；
	// 不设 GOMEMLIMIT，避免制作 ISO 时大缓冲被限流拖慢。
	debug.SetGCPercent(50)
	logFn = guiLog
	disks, _ = enumDisks()
	nics, _ = enumNICs()

	uefi, known := detectUEFI()
	det := "BIOS/Legacy"
	if uefi {
		det = "UEFI"
	}
	if !known {
		det += "（未检测到）"
	}
	diskItems := []string{"自动（第一块 SATA/NVMe/SCSI 硬盘）"}
	for _, d := range disks {
		diskItems = append(diskItems, fmt.Sprintf("磁盘%d %s %.0fGB %s 序列号:%s", d.Number,
			strings.TrimSpace(d.FriendlyName), float64(d.Size)/1e9, d.BusType, strings.TrimSpace(d.SerialNumber)))
	}
	diskItems = append(diskItems, "手动输入 Linux 盘名")
	nicItems := []string{"自动（第一块有线网卡）"}
	for _, n := range nics {
		nicItems = append(nicItems, fmt.Sprintf("%s %s MAC:%s 状态:%s %s", n.Name, n.InterfaceDescription, n.MacAddress, n.Status, n.LinkSpeed))
	}
	srcItems := []string{}
	for _, s := range downloadSources {
		srcItems = append(srcItems, s.name)
	}
	srcItems = append(srcItems, "自定义下载链接")
	verItems := []string{}
	for _, v := range pveVersions {
		verItems = append(verItems, "PVE "+v)
	}

	u := &ui{th: loadTheme(), admin: isAdmin(), winHover: -1}
	debug.FreeOSMemory() // 字体解析的临时分配立即还给系统，工作集不虚高
	u.boot = newDropdown([]string{"自动检测：" + det, "强制 UEFI", "强制 BIOS/Legacy"})
	u.netMode = newDropdown([]string{"DHCP 自动", "静态 IP"})
	u.disk = newDropdown(diskItems)
	u.nic = newDropdown(nicItems)
	u.isoSource = newDropdown([]string{"在线下载", "本地 ISO 文件"})
	u.arch = newDropdown([]string{"x86_64（本机安装/导出）", "arm64（仅导出 ISO）"})
	u.version = newDropdown(verItems)
	u.mirror = newDropdown(srcItems)
	u.fetchMode = newDropdown([]string{"ISO 内嵌（默认）", "HTTP 网络获取", "独立分区"})
	u.firstBootMode = newDropdown([]string{"不启用", "粘贴/选择文件（注入 ISO）", "脚本 URL（from-url）"})
	u.firstBootTiming = newDropdown([]string{"完全启动后 fully-up（默认）", "网络通后 network-online", "网络起来前 before-network"})
	for _, ed := range []*widget.Editor{&u.host, &u.pass, &u.pass2, &u.cidr, &u.gw, &u.dns, &u.diskManual, &u.customURL, &u.localPath, &u.answerURL, &u.certFP, &u.partitionLabel, &u.firstBootURL} {
		ed.SingleLine = true
	}
	u.pass.Mask = '*'
	u.pass2.Mask = '*'
	u.host.SetText("pve")
	u.gw.SetText("192.168.1.1")
	u.dns.SetText("223.5.5.5")
	u.partitionLabel.SetText("proxmox-ais")
	u.advPanelList.Axis = layout.Vertical
	u.page.Axis = layout.Vertical
	u.logList.Axis = layout.Vertical
	// 不用 ScrollToEnd：Gio 对 ScrollToEnd 列表永远底部对齐
	// （layout() 里 space>0 就偏移），日志少时贴框底。
	if img, _, err := image.Decode(bytes.NewReader(iconPNG)); err == nil {
		u.iconOp = paint.NewImageOp(img)
	}

	if !u.admin {
		guiLog("[错误] 请右键以管理员身份运行本工具")
		u.modal = &modalState{title: "需要管理员权限", body: "请右键以管理员身份运行本工具。", okText: "知道了"}
	} else {
		guiLog("警告：会清空目标硬盘全部数据，包括 Windows！请先备份。")
		guiLog("官方自动安装需 PVE 8.2 及以上原版 ISO，低版本会被拦截。")
		if ram := totalRAMGB(); ram > 0 && ram < 4 {
			guiLog(fmt.Sprintf("[警告] 物理内存仅 %.1fGB，建议至少 4GB", ram))
		}
	}

	go u.checkUpdate(false) // 启动后台查新版，失败静默
	winW, winH, minW, minH := initialWindowSize()
	go func() {
		win = new(app.Window)
		win.Option(app.Title("Proxmox VE 一键安装工具"),
			app.Decorated(false),
			app.Size(unit.Dp(winW), unit.Dp(winH)),
			app.MinSize(unit.Dp(minW), unit.Dp(minH)))
		var ops op.Ops
		for {
			switch e := win.Event().(type) {
			case app.Win32ViewEvent:
				setWindowIcon(e.HWND)
				fitWindowToWorkArea(e.HWND)
				u.startHoverPoll(e.HWND)
			case app.DestroyEvent:
				os.Exit(0)
			case app.ConfigEvent:
				u.maximized = e.Config.Mode == app.Maximized
			case app.FrameEvent:
				gtx := app.NewContext(&ops, e)
				u.layout(gtx)
				e.Frame(gtx.Ops)
			}
		}
	}()
	app.Main()
}

func (u *ui) collect() formData {
	return formData{
		Boot: u.boot.sel, NetMode: u.netMode.sel, Disk: u.disk.sel, NIC: u.nic.sel,
		ISOSource: u.isoSource.sel, Version: u.version.sel, Mirror: u.mirror.sel, Arch: u.arch.sel,
		Host: u.host.Text(), Pass: u.pass.Text(), Pass2: u.pass2.Text(),
		CIDR: u.cidr.Text(), GW: u.gw.Text(), DNS: u.dns.Text(),
		DiskManual: u.diskManual.Text(), CustomURL: u.customURL.Text(), LocalPath: u.localPath.Text(),
		FetchMode: u.fetchMode.sel, AnswerURL: u.answerURL.Text(), CertFP: u.certFP.Text(),
		PartitionLabel: u.partitionLabel.Text(),
		FirstBootMode:  u.firstBootMode.sel, FirstBootOrdering: u.firstBootTiming.sel,
		FirstBootScript: u.firstBootScript.Text(), FirstBootURL: u.firstBootURL.Text(),
		FirstBootFile: u.firstBootFileData, FirstBootFileName: u.firstBootFileNameForCollect(),
		CustomAnswer: u.customAnswer,
	}
}

// firstBootFileNameForCollect 脚本文件读入后若编辑框被改过，文件名不再代表内容。
func (u *ui) firstBootFileNameForCollect() string {
	if len(u.firstBootFileData) == 0 && u.firstBootLoadedScript != "" &&
		u.firstBootScript.Text() != u.firstBootLoadedScript {
		return ""
	}
	return u.firstBootFileName
}

// modalOpen 任一弹窗打开即真模态：主界面不可点、不可聚焦、下拉不穿透。
func (u *ui) modalOpen() bool { return u.modal != nil || u.advOpen || u.advPanelOpen }

func drainClicks(gtx layout.Context, clicks ...*widget.Clickable) {
	for _, c := range clicks {
		for c.Clicked(gtx) {
		}
	}
}

func drainDropdown(gtx layout.Context, d *dropdown) {
	d.open = false
	drainClicks(gtx, &d.click, &d.backdrop)
	for i := range d.opts {
		drainClicks(gtx, &d.opts[i])
	}
}

// blockMainInput 弹窗打开时排空主界面点击（防关弹窗后 stale click
// 延迟触发）、关闭主界面下拉、清掉主界面编辑框焦点（防键盘穿透）。
// 标题栏三按钮（最小化/最大化/关闭）弹窗时全部保留可点，
// 弹窗每帧按窗口尺寸居中自适应，最大化/还原后不错位。
func (u *ui) blockMainInput(gtx layout.Context) {
	drainClicks(gtx, &u.browseBtn, &u.startBtn, &u.rebootBtn, &u.customBtn, &u.advBtn,
		&u.projectLink, &u.updateLink, &u.checkUpdateBtn)
	for _, d := range []*dropdown{&u.boot, &u.netMode, &u.disk, &u.nic, &u.isoSource, &u.arch, &u.version, &u.mirror} {
		drainDropdown(gtx, d)
	}
	for _, ed := range []*widget.Editor{&u.host, &u.pass, &u.pass2, &u.cidr, &u.gw, &u.dns,
		&u.diskManual, &u.customURL, &u.localPath} {
		if gtx.Focused(ed) {
			gtx.Execute(key.FocusCmd{Tag: nil})
		}
	}
	// 确认弹窗盖在高级/自定义之上时，高级层同样不可点不可聚焦。
	if u.modal != nil && (u.advOpen || u.advPanelOpen) {
		drainClicks(gtx, &u.advSave, &u.advCancel, &u.advReset, &u.advDocLink,
			&u.advExport, &u.advExportAnswer, &u.advClose, &u.advAutopveLink,
			&u.firstBootFileBtn, &u.firstBootClearBtn)
		for _, d := range []*dropdown{&u.fetchMode, &u.firstBootMode, &u.firstBootTiming} {
			drainDropdown(gtx, d)
		}
		for _, ed := range []*widget.Editor{&u.advEditor, &u.answerURL, &u.certFP,
			&u.partitionLabel, &u.firstBootScript, &u.firstBootURL} {
			if gtx.Focused(ed) {
				gtx.Execute(key.FocusCmd{Tag: nil})
			}
		}
	}
}

// modalBackdropView 全窗遮罩：最前面的指针区域，挡住主界面点击/滚动
// 穿透（只画半透明色不注册区域时，点击会落到主界面控件上）。
func (u *ui) modalBackdropView(gtx layout.Context) {
	paint.Fill(gtx.Ops, colBackdrop)
	sz := gtx.Constraints.Max
	bg := gtx
	bg.Constraints.Min = sz
	bg.Constraints.Max = sz
	u.modalBackdrop.Layout(bg, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: sz}
	})
}

// currentISOArch 当前界面所选 ISO 的架构：在线下载看架构下拉
// （自定义链接带 -arm64 时以链接为准）；本地 ISO 先看文件名，
// 再实际识别文件，识别不了按 x86_64。首次开机二进制校验跟随它。
func (u *ui) currentISOArch() string {
	if u.isoSource.sel == 1 {
		p := strings.Trim(u.localPath.Text(), "\"' ")
		if a := archFromName(p); a != "" {
			return a
		}
		if p != "" {
			if _, a, err := validatePVEISO(p); err == nil && a != "" {
				return a
			}
		}
		return "amd64"
	}
	if u.mirror.sel == len(downloadSources) {
		if a := archFromName(u.customURL.Text()); a != "" {
			return a
		}
	}
	if u.arch.sel == 1 {
		return "arm64"
	}
	return "amd64"
}

func (u *ui) layout(gtx layout.Context) layout.Dimensions {
	th := u.th
	// 事件：弹窗打开时先排空主界面输入，真模态。
	if u.modalOpen() {
		u.blockMainInput(gtx)
	}
	if !u.modalOpen() && u.browseBtn.Clicked(gtx) {
		go func() {
			if p := browseISO(); p != "" {
				u.localPath.SetText(p)
				win.Invalidate()
			}
		}()
	}
	if u.customBtn.Clicked(gtx) && !u.running && u.modal == nil && !u.advOpen && !u.advPanelOpen {
		if strings.TrimSpace(u.customAnswer) != "" {
			u.advEditor.SetText(u.customAnswer)
		} else {
			u.advEditor.SetText(currentConfig(u.collect()).answerTOML())
		}
		u.advErr = ""
		u.advOpen = true
	}
	if u.advOpen && u.modal == nil {
		if u.advDocLink.Clicked(gtx) {
			if err := openURL("https://pve.proxmox.com/wiki/Automated_Installation"); err != nil {
				u.advErr = "打开官方文档失败：" + err.Error()
			}
		} else if u.advCancel.Clicked(gtx) {
			u.advOpen = false
		} else if u.advReset.Clicked(gtx) {
			u.advEditor.SetText(currentConfig(u.collect()).answerTOML())
			u.advErr = "已恢复默认（自动生成），保存后生效；也可直接取消关闭。"
		} else if u.advSave.Clicked(gtx) {
			txt := u.advEditor.Text()
			if errMsg := validateAnswerTOML(txt); errMsg != "" {
				u.advErr = "校验失败：" + errMsg
			} else if strings.TrimSpace(txt) == strings.TrimSpace(currentConfig(u.collect()).answerTOML()) {
				u.customAnswer = ""
				u.advOpen = false
				guiLog("高级配置与自动生成一致，使用自动生成配置。")
			} else {
				if !strings.HasSuffix(txt, "\n") {
					txt += "\n"
				}
				u.customAnswer = txt
				u.advOpen = false
				guiLog("已保存自定义 answer.toml，开始制作时将使用自定义配置。")
			}
		}
	}
	if u.advBtn.Clicked(gtx) && !u.running && u.modal == nil && !u.advOpen && !u.advPanelOpen {
		u.advPanelOpen = true
	}
	if u.advPanelOpen && u.modal == nil {
		if u.firstBootClearBtn.Clicked(gtx) {
			u.firstBootFileData, u.firstBootFileName, u.firstBootFileInfo = nil, "", ""
			u.firstBootLoadedScript = ""
			u.advPanelErr = ""
		} else if u.firstBootFileBtn.Clicked(gtx) && !u.running {
			go func() {
				path := u.browseFirstBootFile()
				if path == "" {
					return
				}
				data, err := os.ReadFile(path)
				if err != nil {
					u.advPanelErr = "读取文件失败：" + err.Error()
					win.Invalidate()
					return
				}
				kind, script, errMsg, warn := classifyFirstBootFile(data, u.currentISOArch())
				if errMsg != "" {
					u.advPanelErr = "文件不合规：" + errMsg
					win.Invalidate()
					return
				}
				u.advPanelErr = ""
				u.firstBootFileName = filepath.Base(path)
				if kind == "binary" {
					u.firstBootFileData = data
					u.firstBootLoadedScript = ""
					u.firstBootFileInfo = fmt.Sprintf("已选二进制 %s（%s ELF，%.0f KiB），注入后首次开机自动运行。", u.firstBootFileName, archDisplay(u.currentISOArch()), float64(len(data))/1024)
					if warn != "" {
						u.firstBootFileInfo += "⚠ " + warn + "。"
					}
				} else {
					u.firstBootFileData = nil
					u.firstBootScript.SetText(script)
					u.firstBootLoadedScript = script
					u.firstBootFileInfo = fmt.Sprintf("已读入脚本 %s（%.0f KiB），可在下面编辑。", u.firstBootFileName, float64(len(data))/1024)
				}
				guiLog("首次开机文件已选择: " + u.firstBootFileName)
				win.Invalidate()
			}()
		} else if u.advAutopveLink.Clicked(gtx) {
			if err := openURL("https://github.com/natankeddem/autopve"); err != nil {
				u.advPanelErr = "打开 autopve 链接失败：" + err.Error()
			}
		} else if u.advClose.Clicked(gtx) {
			u.advPanelOpen = false
		} else if u.advExportAnswer.Clicked(gtx) && !u.running {
			// 导出当前 answer.toml：自定义版优先，否则按界面选项生成。
			// 方便放到独立分区，或上传/粘贴到 autopve 等服务端。
			f := u.collect()
			txt := strings.TrimSpace(f.CustomAnswer)
			if txt == "" {
				if len(f.Pass) < 8 {
					u.advPanelErr = "导出 answer.toml 前请先在主界面填至少 8 位 root 密码（或在自定义配置里保存完整配置）。"
					txt = ""
				} else if f.Pass2 != f.Pass {
					u.advPanelErr = "两次密码不一致，改好再导出 answer.toml。"
					txt = ""
				} else {
					txt = currentConfig(f).answerTOML()
				}
			}
			if txt != "" {
				ecfg := currentConfig(f)
				ecfg.isoArch = u.currentISOArch()
				if msg := validateFirstBoot(ecfg); msg != "" && strings.TrimSpace(f.CustomAnswer) == "" {
					u.advPanelErr = msg
					txt = ""
				} else if errMsg := validateAnswerTOML(txt); errMsg != "" {
					u.advPanelErr = "answer.toml 校验失败：" + errMsg
				} else {
					u.advPanelErr = ""
					if !strings.HasSuffix(txt, "\n") {
						txt += "\n"
					}
					go func() {
						dst := saveFile("answer.toml", "TOML 配置\x00*.toml\x00所有文件\x00*.*\x00", "导出 answer.toml", "toml")
						if dst == "" {
							return
						}
						if err := os.WriteFile(dst, []byte(txt), 0644); err != nil {
							guiLog("[错误] 导出 answer.toml 失败: " + err.Error())
						} else {
							guiLog("已导出 answer.toml: " + dst + "（含 root 密码明文，注意保管）")
						}
						win.Invalidate()
					}()
				}
			}
		} else if u.advExport.Clicked(gtx) && !u.running {
			_, warnings, errMsg := prepareFor(u.collect(), true)
			if errMsg != "" {
				u.advPanelOpen = false
				u.modal = &modalState{title: "提示", body: errMsg, okText: "知道了"}
			} else {
				for _, w := range warnings {
					guiLog("[警告] " + w)
				}
				cfg, iso := pendingCfg, pendingISO
				defName := strings.TrimSuffix(iso.isoName, ".iso") + "-auto.iso"
				u.advPanelOpen = false
				go func() {
					dst := saveISO(defName)
					if dst == "" {
						return
					}
					u.running = true
					u.exporting = true
					win.Invalidate()
					guiLog("========== 导出自动安装 ISO ==========")
					guiLog("answer 获取方式: " + cfg.fetchDesc())
					if d := cfg.firstBootDesc(); d != "" {
						guiLog(d)
					}
					if cfg.fetchModeOrDefault() == "iso" && strings.TrimSpace(cfg.customAnswer) != "" {
						guiLog("使用自定义 answer.toml 配置。")
					}
					ok := true
					func() {
						defer func() {
							if r := recover(); r != nil {
								ok = false
								if fe, is := r.(fatalError); is {
									guiLog("[错误] " + fe.msg)
								} else {
									guiLog(fmt.Sprintf("[错误] %v", r))
								}
							}
						}()
						exportAutoISO(cfg, iso, dst)
					}()
					u.running = false
					u.exporting = false
					if ok {
						guiLog("导出完成。")
					} else {
						guiLog("导出失败，看上面错误信息。")
					}
					win.Invalidate()
				}()
			}
		}
	}
	if u.startBtn.Clicked(gtx) && u.admin && !u.running && u.modal == nil && !u.advOpen && !u.advPanelOpen {
		summary, warnings, errMsg := prepareFor(u.collect(), false)
		if errMsg != "" {
			u.modal = &modalState{title: "提示", body: errMsg, okText: "知道了"}
		} else {
			body := summary
			if len(warnings) > 0 {
				body = "⚠ " + strings.Join(warnings, "\n\n") + "\n\n" + summary
			}
			u.modal = &modalState{title: "确认清空目标硬盘", body: body, okText: "确定清空并制作", danger: true,
				onOK: func() {
					u.running = true
					u.doneOK = false
					doInstall(func(ok bool) {
						u.running = false
						u.doneOK = ok
						if ok {
							guiLog("制作完成，可以重启了。")
						} else {
							guiLog("制作失败，看上面错误信息。")
						}
					})
				}}
		}
	}
	if u.rebootBtn.Clicked(gtx) && u.doneOK && !u.running && !u.modalOpen() {
		u.modal = &modalState{title: "立即重启", body: "重启后将临时进入 PVE 自动安装，目标硬盘会被清空。确定重启？",
			okText: "确定重启", danger: true, onOK: func() { run("shutdown", "/r", "/t", "5") }}
	}
	if u.modal != nil {
		if u.modalCancel.Clicked(gtx) {
			u.modal = nil
		} else if u.modalOK.Clicked(gtx) {
			cb := u.modal.onOK
			u.modal = nil
			if cb != nil {
				cb()
			}
		}
	}

	paint.Fill(gtx.Ops, colBg)

	static := u.netMode.sel == 1
	manual := u.disk.sel == len(disks)+1
	local := u.isoSource.sel == 1
	custom := !local && u.mirror.sel == len(downloadSources)

	netBody := rows(twoCol(
		field(th, "网络方式", dd(th, &u.netMode)),
		field(th, "网卡", dd(th, &u.nic)),
	))
	if static {
		netBody = rows(twoCol(
			field(th, "网络方式", dd(th, &u.netMode)),
			field(th, "网卡", dd(th, &u.nic)),
		), twoCol(
			field(th, "IP / 掩码", editorField(th, &u.cidr, "192.168.1.10/24")),
			field(th, "网关", editorField(th, &u.gw, "")),
		), field(th, "DNS", editorField(th, &u.dns, "")))
	}
	diskBody := field(th, "目标硬盘（将被清空）", dd(th, &u.disk))
	if manual {
		diskBody = rows(diskBody, field(th, "手动盘名", editorField(th, &u.diskManual, "如 sda / nvme0n1 / vda，整盘清空")))
	}
	// 架构切换时版本下拉跟着换（arm64 只有 9.2/9.3），行数不变不撑高窗口。
	if u.versionArch != u.arch.sel {
		u.versionArch = u.arch.sel
		arch := "amd64"
		if u.arch.sel == 1 {
			arch = "arm64"
		}
		items := []string{}
		for _, v := range pveVersionsForArch(arch) {
			items = append(items, "PVE "+v)
		}
		sel := u.version.sel
		u.version = newDropdown(items)
		if sel < len(items) {
			u.version.sel = sel
		}
	}
	isoRows := []layout.Widget{
		twoCol(field(th, "来源", dd(th, &u.isoSource)),
			func(gtx layout.Context) layout.Dimensions {
				if local {
					return layout.Dimensions{}
				}
				return field(th, "架构", dd(th, &u.arch))(gtx)
			}),
	}
	if !local {
		isoRows = append(isoRows, twoCol(
			field(th, "PVE 版本（官方自动安装需 8.2+）", dd(th, &u.version)),
			field(th, "下载源", dd(th, &u.mirror))))
	}
	if custom {
		isoRows = append(isoRows, field(th, "自定义下载链接", editorField(th, &u.customURL, "https://.../proxmox-ve_9.2-1.iso")))
	}
	if local {
		isoRows = append(isoRows, field(th, "本地 ISO（8.2 及以上原版镜像）", func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, editorField(th, &u.localPath, "选择或粘贴 ISO 路径")),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Rigid(btn(th, &u.browseBtn, "浏览…", colCard, colText, 28, 14)),
			)
		}))
	}

	sections := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 14, Left: 16, Right: 16}.Layout(gtx, card(th, "基本设置", rows(
				twoCol(field(th, "引导方式", dd(th, &u.boot)), field(th, "主机名", editorField(th, &u.host, "pve"))),
				twoCol(field(th, "root 密码（至少 8 位）", editorField(th, &u.pass, "")),
					field(th, "确认密码", editorField(th, &u.pass2, ""))),
			)))
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Left: 16, Right: 16}.Layout(gtx, card(th, "网络", netBody))
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Left: 16, Right: 16}.Layout(gtx, card(th, "硬件", diskBody))
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Left: 16, Right: 16}.Layout(gtx, card(th, "ISO 来源", rows(isoRows...)))
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 14, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				startTxt := "开始制作"
				if u.running {
					startTxt = "制作中…"
				}
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if !u.admin || u.running {
							gtx = gtx.Disabled()
						}
						return btn(th, &u.startBtn, startTxt, colOrange,
							color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, 36, 28)(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if !u.doneOK || u.running {
							gtx = gtx.Disabled()
						}
						return btn(th, &u.rebootBtn, "立即重启", colCard, colText, 36, 18)(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if u.running {
							gtx = gtx.Disabled()
						}
						txt := "自定义配置"
						if strings.TrimSpace(u.customAnswer) != "" {
							txt = "自定义配置（已自定义）"
						}
						return btn(th, &u.customBtn, txt, colCard, colText, 36, 14)(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if u.running {
							gtx = gtx.Disabled()
						}
						return btn(th, &u.advBtn, "高级", colCard, colText, 36, 14)(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(layout.Spacer{Width: 12}.Layout),
					layout.Flexed(1, label(th, 12, "⚠ 重启将清空目标硬盘，包括 Windows", colRed)),
				)
			})
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 4, Left: 16, Right: 16}.Layout(gtx, card(th, "日志", u.logView))
		},
	}

	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(u.titleBar),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return u.page.Layout(gtx, len(sections), func(gtx layout.Context, i int) layout.Dimensions {
				return sections[i](gtx)
			})
		}),
		layout.Rigid(u.bottomBar),
	)

	if u.modal != nil {
		u.modalView(gtx)
	}
	if u.advOpen {
		u.advView(gtx)
	}
	if u.advPanelOpen {
		u.advPanelView(gtx)
	}
	if u.modalOpen() {
		// 遮罩全屏变灰；标题栏三按钮只叠透明点击区恢复点击，不单独重绘。
		u.winBtnsOverlay(gtx)
	}
	return dims
}

// checkUpdate 查 GitHub 最新版。manual=false 为启动自动检查，
// 失败/无新版静默；manual=true 时底部栏显示结果。
func (u *ui) checkUpdate(manual bool) {
	if u.updateChecking {
		return
	}
	u.updateChecking = true
	if manual {
		u.updateMsg = "正在检查更新…"
		if win != nil {
			win.Invalidate()
		}
	}
	tag, url, err := checkLatestVersion()
	u.updateChecking = false
	switch {
	case err != nil:
		if manual {
			u.updateMsg = "检查更新失败，请检查网络"
		}
	case isNewerVersion(tag, version):
		u.updateTag, u.updateURL = tag, url
		u.updateMsg = ""
		guiLog(fmt.Sprintf("发现新版本 %s（当前 %s），点窗口底部链接下载。", tag, displayVersion()))
	default:
		u.updateTag, u.updateURL = "", ""
		if manual {
			u.updateMsg = "已是最新版 " + displayVersion()
		}
	}
	if win != nil {
		win.Invalidate()
	}
}

// bottomBar 窗口最底部栏：左版本号+项目链接，右更新提示/检查更新。
func (u *ui) bottomBar(gtx layout.Context) layout.Dimensions {
	th := u.th
	if !u.modalOpen() && u.projectLink.Clicked(gtx) {
		openURL(projectURL)
	}
	if !u.modalOpen() && u.updateLink.Clicked(gtx) && u.updateURL != "" {
		openURL(u.updateURL)
	}
	if !u.modalOpen() && u.checkUpdateBtn.Clicked(gtx) {
		go u.checkUpdate(true)
	}
	h := gtx.Dp(36)
	w := gtx.Constraints.Max.X
	gtx.Constraints.Min.Y = h
	gtx.Constraints.Max.Y = h
	paint.FillShape(gtx.Ops, colCard, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: image.Pt(w, gtx.Dp(1))}.Op())
	return layout.Inset{Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(centerV(36, label(th, 12, displayVersion(), colMuted))),
			layout.Rigid(layout.Spacer{Width: 12}.Layout),
			layout.Rigid(centerV(36, linkLabel(th, &u.projectLink, "GitHub 项目 ↗"))),
			layout.Flexed(1, flexSpacer),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if u.updateTag != "" {
					return centerV(36, linkLabel(th, &u.updateLink,
						"发现新版本 "+u.updateTag+"，点此下载 ↗"))(gtx)
				}
				if u.updateMsg != "" {
					return centerV(36, label(th, 12, u.updateMsg, colMuted))(gtx)
				}
				return layout.Dimensions{}
			}),
			layout.Rigid(layout.Spacer{Width: 12}.Layout),
			layout.Rigid(centerV(36, linkLabel(th, &u.checkUpdateBtn, "检查更新"))),
		)
	})
}

// titleBar 无边框自绘标题栏：左图标+标题（拖动区），右最小化/最大化/关闭。
// 拖动靠 system.ActionMove 区域（Windows 下命中 HTCAPTION，双击标题栏
// 系统自动最大化/还原，边缘缩放由 Gio hitTest 处理）。
func (u *ui) titleBar(gtx layout.Context) layout.Dimensions {
	th := u.th
	if u.minBtn.Clicked(gtx) {
		win.Perform(system.ActionMinimize)
	}
	if u.maxBtn.Clicked(gtx) {
		if u.maximized {
			win.Perform(system.ActionUnmaximize)
		} else {
			win.Perform(system.ActionMaximize)
		}
	}
	if u.closeBtn.Clicked(gtx) {
		win.Perform(system.ActionClose)
	}
	h := gtx.Dp(60)
	btnW := gtx.Dp(46)
	w := gtx.Constraints.Max.X
	gtx.Constraints.Min.Y = h
	gtx.Constraints.Max.Y = h
	// 背景 + 橙线
	paint.FillShape(gtx.Ops, colDark, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, colOrange, clip.Rect{Min: image.Pt(0, h-gtx.Dp(3)), Max: image.Pt(w, h)}.Op())
	// 记录三个按钮的客户区像素矩形，供 hover 轮询比对光标位置。
	u.winMu.Lock()
	for i := 0; i < 3; i++ {
		x := w - btnW*(3-i)
		u.winBtnRects[i] = image.Rect(x, 0, x+btnW, h)
	}
	u.winMu.Unlock()
	// 拖动区：标题栏除右侧三个按钮外的区域
	func() {
		defer clip.Rect{Max: image.Pt(w-btnW*3, h)}.Push(gtx.Ops).Pop()
		system.ActionInputOp(system.ActionMove).Add(gtx.Ops)
	}()
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(centerV(60, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Dp(40)
				gtx.Constraints.Min = image.Pt(sz, sz)
				gtx.Constraints.Max = image.Pt(sz, sz)
				img := widget.Image{Src: u.iconOp, Fit: widget.Contain}
				return img.Layout(gtx)
			})
		})),
		layout.Rigid(layout.Spacer{Width: 10}.Layout),
		layout.Flexed(1, centerV(60, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(label(th, 16, "Proxmox VE 一键安装", color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})),
				layout.Rigid(layout.Spacer{Height: 3}.Layout),
				layout.Rigid(label(th, 12, "重启后自动安装 · 目标硬盘将被清空，请先备份",
					color.NRGBA{R: 0xB9, G: 0xBF, B: 0xC9, A: 0xFF})),
			)
		})),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.minBtn, 0, "min", false) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.maxBtn, 1, "max", false) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.closeBtn, 2, "close", false) }),
	)
}

// dimOverBackdrop 颜色被弹窗遮罩压暗后的等效不透明色（遮罩色按 alpha
// 复合到原色上），弹窗时三按钮图标用它保持变灰可见。
func dimOverBackdrop(c color.NRGBA) color.NRGBA {
	a := float32(colBackdrop.A) / 255
	mix := func(top, under uint8) uint8 {
		return uint8(float32(top)*a + float32(under)*(1-a) + 0.5)
	}
	return color.NRGBA{R: mix(colBackdrop.R, c.R), G: mix(colBackdrop.G, c.G), B: mix(colBackdrop.B, c.B), A: 0xFF}
}

// winBtnsOverlay 弹窗打开时在遮罩之上恢复右上角三按钮的点击：
// 遮罩全屏变灰（包括标题栏整条和下面的橙线），不单独重绘三按钮
// 的底色/橙线，只叠透明点击区 + 变灰图标，hover 时才亮。
// 最小化/最大化/关闭全部保留可点，弹窗居中跟随窗口大小自适应。
// 位置与标题栏原位一致，hover 轮询矩形不变。
func (u *ui) winBtnsOverlay(gtx layout.Context) {
	h, btnW := gtx.Dp(60), gtx.Dp(46)
	w := gtx.Constraints.Max.X
	defer op.Offset(image.Pt(w-btnW*3, 0)).Push(gtx.Ops).Pop()
	gtx.Constraints.Min = image.Pt(btnW*3, h)
	gtx.Constraints.Max = image.Pt(btnW*3, h)
	layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.minBtn, 0, "min", true) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.maxBtn, 1, "max", true) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.closeBtn, 2, "close", true) }),
	)
}

// winBtn 标题栏窗口按钮：46x60（高度跟随标题栏），hover 高亮，关闭 hover 红底，线条图标。
// hover 以光标轮询结果为准（见 startHoverPoll），不用 btn.Hovered()，
// 否则鼠标滑进拖动区/窗口外后高亮不恢复。
func (u *ui) winBtn(gtx layout.Context, btn *widget.Clickable, idx int, kind string, dimmed bool) layout.Dimensions {
	sz := image.Pt(gtx.Dp(46), gtx.Dp(60))
	gtx.Constraints.Min = sz
	gtx.Constraints.Max = sz
	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		u.winMu.Lock()
		hovered := u.winHover == idx
		u.winMu.Unlock()
		if hovered {
			bg := color.NRGBA{R: 0x3A, G: 0x40, B: 0x4B, A: 0xFF}
			if kind == "close" {
				bg = color.NRGBA{R: 0xE8, G: 0x11, B: 0x23, A: 0xFF}
			}
			if btn.Pressed() {
				bg = color.NRGBA{R: 0x2B, G: 0x30, B: 0x39, A: 0xFF}
				if kind == "close" {
					bg = color.NRGBA{R: 0xC4, G: 0x2B, B: 0x1C, A: 0xFF}
				}
			}
			// hover/按下底色只到标题栏底部橙线（3dp）上方，不盖橙线。
			paint.FillShape(gtx.Ops, bg, clip.Rect{Max: image.Pt(sz.X, sz.Y-gtx.Dp(3))}.Op())
		}
		fg := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		if dimmed && !hovered {
			fg = dimOverBackdrop(fg) // 弹窗时图标随遮罩变灰，hover 恢复白色
		}
		cx, cy := sz.X/2, (sz.Y-gtx.Dp(3))/2
		d := gtx.Dp(5) // 图标半边长
		line := func(x1, y1, x2, y2 int) {
			var p clip.Path
			p.Begin(gtx.Ops)
			p.MoveTo(f32Pt(x1, y1))
			p.LineTo(f32Pt(x2, y2))
			paint.FillShape(gtx.Ops, fg, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(1)) + 0.5}.Op())
		}
		switch kind {
		case "min":
			line(cx-d, cy, cx+d, cy)
		case "max":
			if u.maximized {
				// 还原：两个错位方框
				line(cx-d+3, cy-d, cx+d, cy-d)
				line(cx+d, cy-d, cx+d, cy+d-3)
				line(cx-d, cy-d+3, cx+d-3, cy-d+3)
				line(cx-d, cy-d+3, cx-d, cy+d)
				line(cx-d, cy+d, cx+d-3, cy+d)
				line(cx+d-3, cy-d+3, cx+d-3, cy+d)
			} else {
				line(cx-d, cy-d, cx+d, cy-d)
				line(cx+d, cy-d, cx+d, cy+d)
				line(cx+d, cy+d, cx-d, cy+d)
				line(cx-d, cy+d, cx-d, cy-d)
			}
		case "close":
			line(cx-d, cy-d, cx+d, cy+d)
			line(cx+d, cy-d, cx-d, cy+d)
		}
		return layout.Dimensions{Size: sz}
	})
}

func (u *ui) logView(gtx layout.Context) layout.Dimensions {
	th := u.th
	logMu.Lock()
	lines := append([]string(nil), logLines...)
	logMu.Unlock()
	h := gtx.Dp(150)
	// 日志顶部对齐：普通 List 从 Position.First/Offset 往下排，
	// 日志少时第一行就在框最上面。内容超过框高且之前在底部时，
	// 新日志到来自动滚到最新一行；用户手动上翻不被打断。
	if len(lines) != u.logSeen {
		wasAtEnd := !u.logList.Position.BeforeEnd
		delta := len(lines) - u.logSeen
		u.logSeen = len(lines)
		innerH := h - gtx.Dp(16)
		lineH := gtx.Dp(16)
		if lineH < 1 {
			lineH = 1
		}
		estH := len(lines) * lineH
		if prev := u.logList.Position.Length + delta*lineH; prev > estH {
			estH = prev
		}
		switch {
		case estH <= innerH:
			u.logList.Position.First = 0
			u.logList.Position.Offset = 0
		case wasAtEnd:
			// 滚到底：第一可见行 = 总高超出框高的部分对应的行
			first := (estH - innerH) / lineH
			if first > len(lines)-1 {
				first = len(lines) - 1
			}
			if first < 0 {
				first = 0
			}
			u.logList.Position.First = first
			u.logList.Position.Offset = (estH - innerH) % lineH
		}
	}
	return box(gtx, colLogBg, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.Y = h
		gtx.Constraints.Max.Y = h
		return layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return u.logList.Layout(gtx, len(lines), func(gtx layout.Context, i int) layout.Dimensions {
				l := material.Label(th, 12, lines[i])
				l.Color = colLogFg
				l.LineHeight = 16
				l.LineHeightScale = 1
				return l.Layout(gtx)
			})
		})
	})
}

// modalCenter 弹窗在标题栏下方区域居中：顶部留出标题栏 60dp + 12dp
// 间隔，弹窗顶边和右上角 × 不会钻到标题栏三按钮重绘层底下被盖住
// （全窗居中时高弹窗顶边约在 24dp 处，× 只露半个）；底部/左右各留
// 12dp。弹窗内算 maxW/maxH 时 gtx.Constraints 已是扣除边距后的可用区。
func modalCenter(gtx layout.Context, w layout.Widget) layout.Dimensions {
	return layout.Inset{Top: 72, Bottom: 12, Left: 12, Right: 12}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, w)
		})
}

func (u *ui) modalView(gtx layout.Context) {
	th := u.th
	m := u.modal
	u.modalBackdropView(gtx)
	modalCenter(gtx, func(gtx layout.Context) layout.Dimensions {
		maxW := gtx.Dp(520)
		if gtx.Constraints.Max.X < maxW {
			maxW = gtx.Constraints.Max.X
		}
		gtx.Constraints.Min.X = maxW
		gtx.Constraints.Max.X = maxW
		return box(gtx, colCard, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 20, Bottom: 20, Left: 22, Right: 22}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(label(th, 15, m.title, colText)),
					layout.Rigid(layout.Spacer{Height: 12}.Layout),
					layout.Rigid(labelMulti(th, 13, m.body, colText)),
					layout.Rigid(layout.Spacer{Height: 18}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} }),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if m.onOK == nil {
									return layout.Dimensions{}
								}
								return btn(th, &u.modalCancel, "取消", colCard, colText, 36, 18)(gtx)
							}),
							layout.Rigid(layout.Spacer{Width: 10}.Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								bg := colOrange
								if m.danger {
									bg = colRed
								}
								return btn(th, &u.modalOK, m.okText, bg,
									color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, 36, 18)(gtx)
							}),
						)
					}),
				)
			})
		})
	})
}

// advView 自定义配置编辑弹窗：显示当前 answer.toml 全文，可编辑。
func (u *ui) advView(gtx layout.Context) {
	th := u.th
	u.modalBackdropView(gtx)
	modalCenter(gtx, func(gtx layout.Context) layout.Dimensions {
		maxW := gtx.Dp(680)
		if gtx.Constraints.Max.X < maxW {
			maxW = gtx.Constraints.Max.X
		}
		maxH := gtx.Dp(620)
		if gtx.Constraints.Max.Y < maxH {
			maxH = gtx.Constraints.Max.Y
		}
		gtx.Constraints.Min.X = maxW
		gtx.Constraints.Max.X = maxW
		gtx.Constraints.Min.Y = maxH
		gtx.Constraints.Max.Y = maxH
		return box(gtx, colCard, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 16, Bottom: 16, Left: 20, Right: 20}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(label(th, 15, "自定义配置（answer.toml）", colText)),
					layout.Rigid(layout.Spacer{Height: 8}.Layout),
					layout.Rigid(labelMulti(th, 12, "下面是按当前界面选项实时生成的无人值守配置，可直接编辑（如文件系统、时区、SSH 公钥、ZFS/LVM 参数）。保存后开始制作将使用编辑版，不再用自动生成版；「恢复默认」回到自动生成。", colMuted)),
					layout.Rigid(layout.Spacer{Height: 6}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(label(th, 12, "官方文档：", colMuted)),
							layout.Rigid(linkLabel(th, &u.advDocLink, "Proxmox Automated Installation（answer.toml 格式说明）↗")),
						)
					}),
					layout.Rigid(layout.Spacer{Height: 6}.Layout),
					layout.Rigid(label(th, 12, "⚠ root 密码在下面是明文显示，注意不要让旁人看到或截图外发。", colRed)),
					layout.Rigid(layout.Spacer{Height: 10}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return box(gtx, color.NRGBA{R: 0xF7, G: 0xF8, B: 0xFA, A: 0xFF}, colBorder, func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								e := material.Editor(th, &u.advEditor, "")
								e.Color = colText
								e.TextSize = 12
								e.LineHeight = 17
								e.LineHeightScale = 1
								return e.Layout(gtx)
							})
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if u.advErr == "" {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 8}.Layout(gtx, labelMulti(th, 12, u.advErr, colRed))
					}),
					layout.Rigid(layout.Spacer{Height: 12}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(btn(th, &u.advReset, "恢复默认", colCard, colText, 36, 16)),
							layout.Flexed(1, flexSpacer),
							layout.Rigid(btn(th, &u.advCancel, "取消", colCard, colText, 36, 18)),
							layout.Rigid(layout.Spacer{Width: 10}.Layout),
							layout.Rigid(btn(th, &u.advSave, "保存自定义配置", colOrange,
								color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, 36, 18)),
						)
					}),
				)
			})
		})
	})
}

// advPanelView 高级功能面板：answer 获取方式（ISO 内嵌/HTTP/独立分区）、
// 导出自动安装 ISO、导出 answer.toml。
func (u *ui) advPanelView(gtx layout.Context) {
	th := u.th
	u.modalBackdropView(gtx)
	modalCenter(gtx, func(gtx layout.Context) layout.Dimensions {
		maxW := gtx.Dp(680) // 与自定义配置弹窗宽度一致
		if gtx.Constraints.Max.X < maxW {
			maxW = gtx.Constraints.Max.X
		}
		// 高度随内容收紧：只设上限不设下限，内容少时弹窗跟着变矮，
		// 不留大片空白；内容多时到上限内部滚动。窗口最大化/还原时
		// 每帧按新尺寸居中，不错位。上限即 modalCenter 扣除标题栏
		// 等边距后的可用高，顶边最低也在标题栏下方 12dp。
		maxH := gtx.Dp(880)
		if gtx.Constraints.Max.Y < maxH {
			maxH = gtx.Constraints.Max.Y
		}
		gtx.Constraints.Min.X = maxW
		gtx.Constraints.Max.X = maxW
		gtx.Constraints.Min.Y = 0
		gtx.Constraints.Max.Y = maxH
		return box(gtx, colCard, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 16, Bottom: 16, Left: 20, Right: 20}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				// 获取方式条件字段
				fetchRows := []layout.Widget{
					field(th, "answer 获取方式（官方三种）", dd(th, &u.fetchMode)),
				}
				switch u.fetchMode.sel {
				case 1: // HTTP
					fetchRows = append(fetchRows,
						field(th, "answer URL（留空 = DHCP option 250 / DNS TXT 提供）",
							editorField(th, &u.answerURL, "http://192.168.1.10:8080/answer")),
						field(th, "证书指纹（可选，仅 https，SHA256）",
							editorField(th, &u.certFP, "AA:BB:…（自签名证书时填）")),
						labelMulti(th, 12, "重启/启动后安装器靠 DHCP 联网，向该 URL 发送 POST 请求获取 answer.toml（不跟随重定向，URL 须指向最终地址）。服务端可用 autopve：GUI 配置，answer 托管在 http://host:8080/answer。", colMuted),
						func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(label(th, 12, "服务端示例：", colMuted)),
								layout.Rigid(linkLabel(th, &u.advAutopveLink, "natankeddem/autopve ↗")),
							)
						},
					)
				case 2: // 独立分区
					fetchRows = append(fetchRows,
						field(th, "分区卷标", editorField(th, &u.partitionLabel, "proxmox-ais")),
						labelMulti(th, 12, "把 answer.toml 放到该卷标分区的根目录（可用下面「导出 answer.toml」生成），重启/启动时安装器自动读取。自定义卷标需 PVE 8.3 及以上 ISO。", colMuted),
					)
				default: // ISO 内嵌
					fetchRows = append(fetchRows,
						labelMulti(th, 12, "answer.toml 直接注入 ISO，本机安装和导出 ISO 都用界面选项（或自定义配置）生成的那份。", colMuted),
					)
				}
				// 首次开机脚本条件字段
				fbRows := []layout.Widget{
					twoCol(field(th, "方式（官方 [first-boot]，需 PVE 8.3+）", dd(th, &u.firstBootMode)),
						field(th, "执行时机", dd(th, &u.firstBootTiming))),
				}
				switch u.firstBootMode.sel {
				case 1: // 粘贴/选择文件
					fbRows = append(fbRows,
						// 「选择文件」与「脚本内容」标签同一行右侧，紧贴编辑框，
						// 不再单独一行靠左、与编辑框隔大间隔。
						func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
										layout.Flexed(1, label(th, 12, "脚本内容（最大 1 MiB）", colMuted)),
										layout.Rigid(func(gtx layout.Context) layout.Dimensions {
											if u.firstBootFileName == "" {
												return layout.Dimensions{}
											}
											return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
												layout.Rigid(btn(th, &u.firstBootClearBtn, "清除文件", colCard, colText, 26, 10)),
												layout.Rigid(layout.Spacer{Width: 8}.Layout),
											)
										}),
										layout.Rigid(btn(th, &u.firstBootFileBtn, "选择脚本/二进制文件…", colCard, colText, 26, 12)),
									)
								}),
								layout.Rigid(layout.Spacer{Height: 4}.Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									if len(u.firstBootFileData) > 0 {
										gtx = gtx.Disabled() // 已选二进制，编辑框不生效
									}
									gtx.Constraints.Min.Y = gtx.Dp(120)
									gtx.Constraints.Max.Y = gtx.Dp(120)
									return box(gtx, color.NRGBA{R: 0xF7, G: 0xF8, B: 0xFA, A: 0xFF}, colBorder, func(gtx layout.Context) layout.Dimensions {
										return layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
											e := material.Editor(th, &u.firstBootScript, "#!/bin/sh\n# 首次开机执行，如换源、装软件、改配置")
											e.Color = colText
											e.HintColor = colMuted
											e.TextSize = 12
											e.LineHeight = 17
											e.LineHeightScale = 1
											return e.Layout(gtx)
										})
									})
								}),
							)
						},
					)
					if u.firstBootFileInfo != "" {
						fbRows = append(fbRows, labelMulti(th, 12, u.firstBootFileInfo, colMuted))
					}
					fbRows = append(fbRows,
						labelMulti(th, 12, "装完首次开机自动执行一次。支持粘贴、选 .sh 或二进制文件（≤1 MiB，二进制须与 ISO 同架构）。", colMuted),
					)
				case 2: // URL
					fbRows = append(fbRows,
						field(th, "脚本 URL（首次开机时下载执行，最大 1 MiB）",
							editorField(th, &u.firstBootURL, "http://192.168.1.10:8080/first-boot.sh")),
						labelMulti(th, 12, "装完首次开机下载执行一次（脚本或与 ISO 同架构的二进制，≤1 MiB）。", colMuted),
					)
				default:
					fbRows = append(fbRows,
						labelMulti(th, 12, "不启用。", colMuted),
					)
				}
				// 标题行固定在弹窗顶部，不随内容滚动：左「高级」，右 × 关闭。
				titleRow := func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, label(th, 15, "高级", colText)),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							sz := image.Pt(gtx.Dp(28), gtx.Dp(28))
							gtx.Constraints.Min = sz
							gtx.Constraints.Max = sz
							return u.advClose.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								pointer.CursorPointer.Add(gtx.Ops)
								fg := colMuted
								if u.advClose.Hovered() {
									bg := color.NRGBA{R: 0xF0, G: 0xF2, B: 0xF5, A: 0xFF}
									if u.advClose.Pressed() {
										bg = color.NRGBA{R: 0xE2, G: 0xE6, B: 0xEC, A: 0xFF}
									}
									r := clip.RRect{Rect: image.Rectangle{Max: sz}, NE: 6, NW: 6, SE: 6, SW: 6}
									paint.FillShape(gtx.Ops, bg, r.Op(gtx.Ops))
									fg = colText
								}
								cx, cy, d := sz.X/2, sz.Y/2, gtx.Dp(5)
								for _, seg := range [][4]int{{cx - d, cy - d, cx + d, cy + d}, {cx + d, cy - d, cx - d, cy + d}} {
									var path clip.Path
									path.Begin(gtx.Ops)
									path.MoveTo(f32Pt(seg[0], seg[1]))
									path.LineTo(f32Pt(seg[2], seg[3]))
									paint.FillShape(gtx.Ops, fg, clip.Stroke{Path: path.End(), Width: float32(gtx.Dp(1)) + 0.5}.Op())
								}
								return layout.Dimensions{Size: sz}
							})
						}),
					)
				}
				sections := []layout.Widget{
					card(th, "answer 获取方式", rows(fetchRows...)),
					card(th, "首次开机脚本", rows(fbRows...)),
					card(th, "导出", rows(
						labelMulti(th, 12, "导出自动安装 ISO：按上面的获取方式生成 ISO 保存到自选位置，不改引导、不重启。刻 U 盘启动后 10 秒自动进入无人值守安装。ISO 来源同主界面（本地/在线下载）。", colMuted),
						func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									if u.running {
										gtx = gtx.Disabled()
									}
									txt := "导出自动安装 ISO…"
									if u.exporting {
										txt = "导出中…"
									}
									return btn(th, &u.advExport, txt, colOrange,
										color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, 36, 18)(gtx)
								}),
								layout.Rigid(layout.Spacer{Width: 10}.Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									if u.running {
										gtx = gtx.Disabled()
									}
									return btn(th, &u.advExportAnswer, "导出 answer.toml…", colCard, colText, 36, 16)(gtx)
								}),
							)
						},
						labelMulti(th, 12, "导出 answer.toml 方便放到独立分区，或上传到 autopve 等服务端。文件含 root 密码明文，注意保管。", colMuted),
					)),
				}
				if u.advPanelErr != "" {
					sections = append(sections, labelMulti(th, 12, u.advPanelErr, colRed))
				}
				// 标题行在滚动列表之外固定，内容滚动时「高级」和 × 始终可见。
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(titleRow),
					layout.Rigid(layout.Spacer{Height: 12}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return u.advPanelList.Layout(gtx, len(sections), func(gtx layout.Context, i int) layout.Dimensions {
							w := sections[i]
							if i > 0 {
								return layout.Inset{Top: 12}.Layout(gtx, w)
							}
							return w(gtx)
						})
					}),
				)
			})
		})
	})
}
