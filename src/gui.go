// GUI 层：Gio（纯 Go 即时模式 UI，零运行时依赖，不依赖 WebView2/PowerShell）。
// 中文字体运行时加载系统微软雅黑/黑体（C:\Windows\Fonts），不嵌大字体；
// 系统字体缺失时回退 Gio 内置 Go 字体（中文可能缺字，但界面能开）。
// 安装核心逻辑在 main.go runInstall，本文件只做界面与参数收集。
package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

//go:embed icon.png
var iconPNG []byte

var (
	colBg     = color.NRGBA{R: 0xEE, G: 0xF0, B: 0xF3, A: 0xFF}
	colCard   = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	colDark   = color.NRGBA{R: 0x23, G: 0x27, B: 0x2E, A: 0xFF}
	colOrange = color.NRGBA{R: 0xE5, G: 0x70, B: 0x00, A: 0xFF}
	colText   = color.NRGBA{R: 0x23, G: 0x27, B: 0x2E, A: 0xFF}
	colMuted  = color.NRGBA{R: 0x5A, G: 0x62, B: 0x70, A: 0xFF}
	colBorder = color.NRGBA{R: 0xC9, G: 0xCF, B: 0xD8, A: 0xFF}
	colRed    = color.NRGBA{R: 0xC0, G: 0x39, B: 0x2B, A: 0xFF}
	colLogBg  = color.NRGBA{R: 0x1B, G: 0x1E, B: 0x24, A: 0xFF}
	colLogFg  = color.NRGBA{R: 0xC8, G: 0xD0, B: 0xDC, A: 0xFF}
)

var (
	disks    []winDisk
	nics     []winNIC
	win      *app.Window
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")
)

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
	Host, Pass, Pass2, CIDR, GW, DNS                     string
	DiskManual, CustomURL, LocalPath                     string
}

var pendingCfg *config
var pendingUEFI bool
var pendingISO isoChoice

func prepare(f formData) (summary string, warnings []string, errMsg string) {
	cfg := &config{password: f.Pass}
	if len(cfg.password) < 8 {
		return "", nil, "root 密码至少 8 位"
	}
	if f.Pass2 != cfg.password {
		return "", nil, "两次密码不一致"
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
		if cfg.cidr == "" || cfg.gateway == "" || cfg.dns == "" {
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
		v, err := validatePVEISO(p)
		if err != nil {
			return "", nil, "ISO 校验失败：" + err.Error()
		}
		if known, ok := checkVersion(v); known && !ok {
			return "", nil, fmt.Sprintf("PVE %s 低于 8.2，不支持官方自动安装，已拦截。请换 8.2 及以上原版 ISO。", v)
		} else if !known {
			warnings = append(warnings, "无法从文件名识别 ISO 版本。官方自动安装需 PVE 8.2 及以上原版镜像，第三方修改镜像可能不兼容。")
		}
		iso = isoChoice{localPath: p, version: v, isoName: filepath.Base(p)}
	} else {
		if f.Version < 0 || f.Version >= len(pveVersions) {
			f.Version = 0
		}
		version := pveVersions[f.Version]
		iso = isoChoice{version: version, isoName: "proxmox-ve_" + version + ".iso"}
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
			iso.urls = []string{u}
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
	uefi, _ := detectUEFI()
	switch f.Boot {
	case 1:
		uefi = true
	case 2:
		uefi = false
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
	summary = fmt.Sprintf("目标硬盘：%s\n该硬盘将被全部清空，Windows 和所有数据都会被删除，且无法恢复！\n\n安装版本：PVE %s\n引导方式：%s\n主机名：%s\n网卡：%s\n网络：%s\n\n请确认已备份重要数据。",
		diskDesc, verDesc, map[bool]string{true: "UEFI", false: "BIOS/Legacy"}[uefi], cfg.fqdn, nicDesc, netDesc)
	pendingCfg, pendingUEFI, pendingISO = cfg, uefi, iso
	return summary, warnings, ""
}

func doInstall(onDone func(bool)) {
	cfg, uefi, iso := pendingCfg, pendingUEFI, pendingISO
	guiLog("========== 开始制作 ==========")
	guiLog("目标硬盘: " + cfg.diskDesc)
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

// ---- 字体：运行时加载系统字体，零嵌入大字体 ----
func loadTheme() *material.Theme {
	var faces []font.FontFace
	fontDir := filepath.Join(os.Getenv("WINDIR"), "Fonts")
	if os.Getenv("WINDIR") == "" {
		fontDir = `C:\Windows\Fonts`
	}
	for _, name := range []string{"msyh.ttc", "msyhbd.ttc", "simhei.ttf", "simsun.ttc", "deng.ttf"} {
		data, err := os.ReadFile(filepath.Join(fontDir, name))
		if err != nil {
			continue
		}
		if strings.HasSuffix(name, ".ttc") {
			if ff, err := opentype.ParseCollection(data); err == nil {
				faces = append(faces, ff...)
				continue
			}
		}
		if face, err := opentype.Parse(data); err == nil {
			faces = append(faces, font.FontFace{Face: face})
		}
	}
	faces = append(faces, gofont.Collection()...)
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(faces))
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
							arrow := "▾"
							if d.open {
								arrow = "▴"
							}
							l := material.Label(th, 11, arrow)
							l.Color = colMuted
							l.LineHeight = 11
							l.LineHeightScale = 1
							return l.Layout(gtx)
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
	host, pass, pass2, cidr, gw, dns                     widget.Editor
	diskManual, customURL, localPath                     widget.Editor

	startBtn, rebootBtn, browseBtn widget.Clickable
	minBtn, maxBtn, closeBtn       widget.Clickable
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

	u := &ui{th: loadTheme(), admin: isAdmin()}
	u.boot = newDropdown([]string{"自动检测：" + det, "强制 UEFI", "强制 BIOS/Legacy"})
	u.netMode = newDropdown([]string{"DHCP 自动", "静态 IP"})
	u.disk = newDropdown(diskItems)
	u.nic = newDropdown(nicItems)
	u.isoSource = newDropdown([]string{"在线下载", "本地 ISO 文件"})
	u.version = newDropdown(verItems)
	u.mirror = newDropdown(srcItems)
	for _, ed := range []*widget.Editor{&u.host, &u.pass, &u.pass2, &u.cidr, &u.gw, &u.dns, &u.diskManual, &u.customURL, &u.localPath} {
		ed.SingleLine = true
	}
	u.pass.Mask = '*'
	u.pass2.Mask = '*'
	u.host.SetText("pve")
	u.gw.SetText("192.168.1.1")
	u.dns.SetText("223.5.5.5")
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

	go func() {
		win = new(app.Window)
		win.Option(app.Title("Proxmox VE 一键安装工具"),
			app.Decorated(false),
			app.Size(unit.Dp(760), unit.Dp(840)),
			app.MinSize(unit.Dp(520), unit.Dp(480)))
		var ops op.Ops
		for {
			switch e := win.Event().(type) {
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
		ISOSource: u.isoSource.sel, Version: u.version.sel, Mirror: u.mirror.sel,
		Host: u.host.Text(), Pass: u.pass.Text(), Pass2: u.pass2.Text(),
		CIDR: u.cidr.Text(), GW: u.gw.Text(), DNS: u.dns.Text(),
		DiskManual: u.diskManual.Text(), CustomURL: u.customURL.Text(), LocalPath: u.localPath.Text(),
	}
}

func (u *ui) layout(gtx layout.Context) layout.Dimensions {
	th := u.th
	// 事件
	if u.browseBtn.Clicked(gtx) {
		go func() {
			if p := browseISO(); p != "" {
				u.localPath.SetText(p)
				win.Invalidate()
			}
		}()
	}
	if u.startBtn.Clicked(gtx) && u.admin && !u.running && u.modal == nil {
		summary, warnings, errMsg := prepare(u.collect())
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
	if u.rebootBtn.Clicked(gtx) && u.doneOK && !u.running && u.modal == nil {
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
	isoRows := []layout.Widget{
		twoCol(field(th, "来源", dd(th, &u.isoSource)),
			func(gtx layout.Context) layout.Dimensions {
				if local {
					return layout.Dimensions{}
				}
				return field(th, "PVE 版本（官方自动安装需 8.2+）", dd(th, &u.version))(gtx)
			}),
	}
	if !local {
		isoRows = append(isoRows, field(th, "下载源", dd(th, &u.mirror)))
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
					layout.Rigid(layout.Spacer{Width: 12}.Layout),
					layout.Flexed(1, label(th, 12, "⚠ 重启将清空目标硬盘，包括 Windows", colRed)),
				)
			})
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 18, Left: 16, Right: 16}.Layout(gtx, card(th, "日志", u.logView))
		},
	}

	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(u.titleBar),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return u.page.Layout(gtx, len(sections), func(gtx layout.Context, i int) layout.Dimensions {
				return sections[i](gtx)
			})
		}),
	)

	if u.modal != nil {
		u.modalView(gtx)
	}
	return dims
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
	// 拖动区：标题栏除右侧三个按钮外的区域
	func() {
		defer clip.Rect{Max: image.Pt(w-btnW*3, h)}.Push(gtx.Ops).Pop()
		system.ActionInputOp(system.ActionMove).Add(gtx.Ops)
	}()
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(centerV(60, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Dp(40)
				return box(gtx, colCard, color.NRGBA{}, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = image.Pt(sz, sz)
					gtx.Constraints.Max = image.Pt(sz, sz)
					img := widget.Image{Src: u.iconOp, Fit: widget.Contain}
					return layout.Inset{Top: 2, Bottom: 2, Left: 2, Right: 2}.Layout(gtx, img.Layout)
				})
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
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.minBtn, "min") }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.maxBtn, "max") }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.winBtn(gtx, &u.closeBtn, "close") }),
	)
}

// winBtn 标题栏窗口按钮：46x60（高度跟随标题栏），hover 高亮，关闭 hover 红底，线条图标。
func (u *ui) winBtn(gtx layout.Context, btn *widget.Clickable, kind string) layout.Dimensions {
	sz := image.Pt(gtx.Dp(46), gtx.Dp(60))
	gtx.Constraints.Min = sz
	gtx.Constraints.Max = sz
	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if btn.Hovered() {
			bg := color.NRGBA{R: 0x3A, G: 0x40, B: 0x4B, A: 0xFF}
			if kind == "close" {
				bg = color.NRGBA{R: 0xE8, G: 0x11, B: 0x23, A: 0xFF}
			}
			paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
		}
		fg := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		cx, cy := sz.X/2, sz.Y/2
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

func (u *ui) modalView(gtx layout.Context) {
	th := u.th
	m := u.modal
	paint.Fill(gtx.Ops, color.NRGBA{R: 0x14, G: 0x16, B: 0x1B, A: 0x8C})
	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		maxW := gtx.Dp(520)
		if gtx.Constraints.Max.X < maxW {
			maxW = gtx.Constraints.Max.X - gtx.Dp(24)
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
