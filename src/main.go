// pve-installer: Windows 双击一键把物理机重装成 Proxmox VE（官方 ISO 无人值守安装）
// 原理参考 bin456789/reinstall：改引导，重启进内存安装环境。
// 本工具：下载 PVE ISO -> 提取内核/initrd -> 生成 answer.toml 注入 ISO 副本 ->
// 内嵌 GRUB 放到 ESP 分区（UEFI）或 C:\g2ldr（BIOS）-> bcdedit 一次性引导 -> 重启进 PVE 自动安装。
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

//go:embed grubx64.efi
var grubEFI []byte

// BIOS 版 GRUB：lnxboot.img + 小 core（41KB，bootmgr 加载上限 64KB），
// 内嵌配置自动搜索 /pve-install/grub.cfg，动态模块从 grub/i386-pc 加载。
//
//go:embed g2ldr
var g2ldr []byte

//go:embed grub-bios-mods.zip
var grubBiosMods []byte

const workDir = `C:\pve-install`

// 可选版本（2026-12-30 核实 download.proxmox.com/iso/ 目录实际存在的 ISO）
var pveVersions = []string{"9.3-1", "9.2-1", "9.1-1", "8.4-1"} // 均 >=8.2，官方自动安装门槛

// 下载源（2026-12-30 核实：官方与清华五个版本全部 200；
// 中科大目录存在但云端请求 403，疑似按地区限制，保留供国内用户尝试；
// 南大镜像缺 9.3-1，未放入）
var downloadSources = []struct{ name, base string }{
	{"官方 download.proxmox.com", "https://download.proxmox.com/iso/"},
	{"清华 mirrors.tuna.tsinghua.edu.cn", "https://mirrors.tuna.tsinghua.edu.cn/proxmox/iso/"},
	{"中科大 mirrors.ustc.edu.cn", "https://mirrors.ustc.edu.cn/proxmox/iso/"},
}

var logFn = func(string) {}

func logf(format string, a ...any) {
	if len(a) > 0 && !strings.Contains(format, "%") {
		parts := []string{format}
		for _, v := range a {
			parts = append(parts, fmt.Sprint(v))
		}
		logFn(strings.Join(parts, " "))
		return
	}
	logFn(fmt.Sprintf(format, a...))
}

type fatalError struct{ msg string }

func fatal(format string, a ...any) { panic(fatalError{fmt.Sprintf(format, a...)}) }

func run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func isAdmin() bool {
	_, err := run("fltmc")
	return err == nil
}

// detectUEFI 检测当前 Windows 是 UEFI 还是 BIOS/Legacy 引导。
// 首选 GetFirmwareType（Win8+ 官方 API：FirmwareTypeBios=1，
// FirmwareTypeUefi=2）；旧的 GetFirmwareEnvironmentVariable 空名调用
// 靠 errno 猜，BIOS 环境也可能返回非 1 错误码被误判 UEFI，
// 最后报挂载 EFI 分区失败（2026-12-30 真机），已弃用。
// API 失败/未知时用 bcdedit 兜底：bootmgr 路径带 .efi 是 UEFI。
// known=false 表示两种方法都没测出来，交给用户手动选。
func detectUEFI() (uefi, known bool) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetFirmwareType")
	var fwType uint32
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&fwType)))
	if r != 0 {
		switch fwType {
		case 1: // FirmwareTypeBios
			return false, true
		case 2: // FirmwareTypeUefi
			return true, true
		}
	}
	if out, err := run("bcdedit", "/enum", "{bootmgr}"); err == nil && out != "" {
		return strings.Contains(strings.ToLower(out), ".efi"), true
	}
	return false, false
}

// cleanupOldEntries 删除旧的 "Install Proxmox VE" 条目，避免多次运行堆积、
// bootsequence 指向已失效的旧条目（2026-12-30 真机：制作完重启直接进 Windows）。
func cleanupOldEntries() {
	out, err := run("bcdedit", "/enum", "all")
	if err != nil {
		return
	}
	guidRe := regexp.MustCompile(`\{[0-9a-fA-F-]{36}\}`)
	var cur string
	for _, line := range strings.Split(out, "\n") {
		if g := guidRe.FindString(line); g != "" && !strings.Contains(line, "Install Proxmox VE") {
			// identifier 行（各语言标签不同，取块内第一个 GUID 为当前条目）
			if cur == "" || strings.Contains(strings.ToLower(line), "identifier") {
				cur = g
			}
		}
		if strings.Contains(line, "Install Proxmox VE") && cur != "" {
			logf("清理旧引导条目: %s", cur)
			run("bcdedit", "/delete", cur)
			cur = ""
		}
		if strings.TrimSpace(line) == "" {
			cur = ""
		}
	}
}

// verifyBootEntry 回读引导管理器，确认新条目在 bootsequence（临时
// 第一启动，一次性）里、且 displayorder 里不是第一位（永久顺序仍是
// Windows，安装失败重启自动回 Windows；条目保留在 displayorder 末尾
// 供手动在 BIOS/bootmgr 菜单选择）。打印给用户看，失败明确报错。
func verifyBootEntry(mgr, id string) {
	out, err := run("bcdedit", "/enum", mgr)
	logf("---- bcdedit /enum %s ----", mgr)
	logf("%s", out)
	lower := strings.ToLower(out)
	if err != nil || strings.Count(lower, strings.ToLower(id)) < 2 {
		fatal("引导条目验证失败：%s 未同时出现在 displayorder（末尾）/bootsequence 中，请把上面输出截图反馈", id)
	}
	// displayorder 行在 bootsequence 行之前输出；该行第一个 GUID
	// 若是新条目说明被置顶成永久第一，违反临时引导逻辑，报错。
	for _, line := range strings.Split(lower, "\n") {
		if strings.Contains(line, "displayorder") {
			if g := regexp.MustCompile(`\{[0-9a-f-]{36}\}`).FindString(line); g == strings.ToLower(id) {
				fatal("引导条目验证失败：%s 在 displayorder 第一位（永久置顶），应只在 bootsequence 临时第一", id)
			}
			break
		}
	}
	logf("引导条目验证通过（bootsequence 临时第一，displayorder 未置顶）: %s", id)
	logf("说明：下次重启临时进安装；若直接进了 Windows（个别固件忽略 bootsequence），")
	logf("重启时进 BIOS 启动菜单手动选 Install Proxmox VE 条目即可，条目已保留。")
}

// installBIOSBoot BIOS/Legacy 路径（参考 reinstall）：
// g2ldr 放 C:\，动态模块放 C:\pve-install\grub\i386-pc\，
// bcdedit bootsector 条目 + bootsequence 一次性引导。
func installBIOSBoot() {
	if err := os.WriteFile(`C:\g2ldr`, g2ldr, 0644); err != nil {
		fatal("写 C:\\g2ldr 失败: %v", err)
	}
	modDir := filepath.Join(workDir, "grub", "i386-pc")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		fatal("创建模块目录失败: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(grubBiosMods), int64(len(grubBiosMods)))
	if err != nil {
		fatal("打开内嵌 GRUB 模块包失败: %v", err)
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			fatal("解压 GRUB 模块失败: %v", err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			fatal("解压 GRUB 模块失败: %v", err)
		}
		if err := os.WriteFile(filepath.Join(modDir, filepath.Base(f.Name)), data, 0644); err != nil {
			fatal("写 GRUB 模块失败: %v", err)
		}
	}
	cleanupOldEntries()
	// 固定 ID，重复运行先删旧条目（同 reinstall 做法）
	id := "{7b3f2a10-9c4d-4e52-a1b8-3d6f0c5e92a7}"
	run("bcdedit", "/delete", id)
	if out, err := run("bcdedit", "/create", id, "/d", "Install Proxmox VE", "/application", "bootsector"); err != nil {
		fatal("bcdedit 创建 bootsector 引导项失败: %s", out)
	}
	if out, err := run("bcdedit", "/set", id, "device", "partition=C:"); err != nil {
		fatal("bcdedit 设置 device 失败: %s", out)
	}
	if out, err := run("bcdedit", "/set", id, "path", `\g2ldr`); err != nil {
		fatal("bcdedit 设置 path 失败: %s", out)
	}
	// 临时第一启动：只设 bootsequence（一次性），displayorder 只加
	// 末尾保留条目供手动选择，永久顺序仍是 Windows——安装失败重启
	// 自动回 Windows。个别固件忽略 bootsequence 直接进 Windows 时，
	// 手动在启动菜单选 Install Proxmox VE（界面/README 有说明）。
	run("bcdedit", "/displayorder", "{current}", "/addfirst")
	if out, err := run("bcdedit", "/displayorder", id, "/addlast"); err != nil {
		fatal("bcdedit 设置 displayorder 失败: %s", out)
	}
	if out, err := run("bcdedit", "/bootsequence", id, "/addfirst"); err != nil {
		fatal("bcdedit 设置 bootsequence 失败: %s", out)
	}
	verifyBootEntry("{bootmgr}", id)
}

func download(url, dst string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	var done int64
	buf := make([]byte, 1<<20)
	last := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if time.Since(last) > time.Second && total > 0 {
				logf("下载中 %.1f%% (%.0f/%.0f MB)", float64(done)*100/float64(total), float64(done)/1e6, float64(total)/1e6)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	logf("下载完成 %.0f MB", float64(done)/1e6)
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type config struct {
	password     string
	fqdn         string
	static       bool
	cidr         string
	gateway      string
	dns          string
	disk         string // sda / nvme0n1 等手动盘名，空=不用 disk-list
	diskSerial   string // 选中的物理磁盘序列号，空=自动匹配
	diskInferred string // 选中盘是该总线唯一一块时推断的 Linux 盘名（nvme0n1/sda），优先于序列号 filter
	diskDesc     string // 选中磁盘的描述（型号/容量），确认时打印
	diskModel    string // 选中盘型号（写入 pve-target.conf 备查）
	diskBus      string // 选中盘总线类型（同上）
	diskSize     uint64 // 选中盘容量字节（同上，定位时校验防清错盘）
	nicMAC       string // 选中网卡 MAC（小写无分隔符），空=自动第一块有线网卡
	nicDesc      string // 选中网卡的描述，确认时打印
}

func (c *config) answerTOML() string {
	var b strings.Builder
	b.WriteString("[global]\n")
	b.WriteString("keyboard = \"en-us\"\n")
	b.WriteString("country = \"cn\"\n")
	fmt.Fprintf(&b, "fqdn = %q\n", c.fqdn)
	b.WriteString("mailto = \"root@localhost\"\n")
	b.WriteString("timezone = \"Asia/Shanghai\"\n")
	fmt.Fprintf(&b, "root-password = %q\n", c.password)
	b.WriteString("reboot-on-error = false\n\n")
	b.WriteString("[network]\n")
	if c.static {
		b.WriteString("source = \"from-answer\"\n")
		fmt.Fprintf(&b, "cidr = %q\n", c.cidr)
		fmt.Fprintf(&b, "gateway = %q\n", c.gateway)
		fmt.Fprintf(&b, "dns = %q\n", c.dns)
	} else {
		b.WriteString("source = \"from-dhcp\"\n")
	}
	// 网卡 filter：from-answer（静态 IP）模式必填，没有时安装器直接报
	// "no filter defined"（2026-12-30 真机实测；DHCP 模式不允许写 filter，
	// 写了 validate-answer 解析失败，所以 QEMU 里 DHCP 没暴露此问题）。
	// 选了网卡按 MAC 匹配（ID_NET_NAME_MAC 的值是 enx<MAC无分隔符>，
	// 故写 "*"+mac）；没选则匹配第一块有线网卡（INTERFACE 以 e 开头：
	// eno/enp/ens/eth，排除无线 wl*）。
	if c.static {
		if c.nicMAC != "" {
			// 双键 any（网卡匹配本身就是任一命中取第一块）：MAC 命中优先；
			// 安装器环境缺 ID_NET_NAME_MAC 时 INTERFACE=e* 兜底第一块有线网卡，
			// 避免 filter did not match any device 整盘失败（2026-12-30 真机）。
			fmt.Fprintf(&b, "filter.ID_NET_NAME_MAC = \"*%s\"\n", c.nicMAC)
			b.WriteString("filter.INTERFACE = \"e*\"\n")
		} else {
			b.WriteString("filter.INTERFACE = \"e*\"\n")
		}
	}
	b.WriteString("\n[disk-setup]\n")
	b.WriteString("filesystem = \"ext4\"\n")
	if c.diskInferred != "" {
		// 选中盘是该总线唯一一块：直接用推断盘名，最可靠。Windows 序列号
		// 与 Linux udev ID_SERIAL 格式常不一致（填充/前缀/大小写），单靠
		// 序列号 filter 真机报过 filter did not match any device。
		fmt.Fprintf(&b, "disk-list = [%q]\n", c.diskInferred)
	} else if c.diskSerial != "" {
		// 同总线多块盘：序列号多键 any。ID_SERIAL 形如 型号_序列号(_1)，
		// ID_SERIAL_SHORT 是纯序列号，两头 * 做包含匹配（glob 只支持首尾 *）。
		fmt.Fprintf(&b, "filter.ID_SERIAL = \"*%s*\"\n", c.diskSerial)
		fmt.Fprintf(&b, "filter.ID_SERIAL_SHORT = \"*%s*\"\n", c.diskSerial)
		b.WriteString("filter-match = \"any\"\n")
	} else if c.disk != "" {
		fmt.Fprintf(&b, "disk-list = [%q]\n", c.disk)
	} else {
		// 枚举失败的兜底：匹配任意整盘。不能用 ID_BUS="[ans]*"（glob
		// 不支持字符类）也不能多盘 disk-list（ext4 校验拒绝）。
		b.WriteString("filter.ID_TYPE = \"disk\"\n")
		b.WriteString("filter-match = \"any\"\n")
	}
	return b.String()
}

// targetDiskConf 生成写进小 initrd 的 /pve-target.conf（shell 变量），
// 供脚本定位目标盘清头部签名区（旧 LVM 标签在约 316MB 偏移处）。
// 不能走内核参数：
// 安装器会把参数带进已安装系统（rdinit 事故）。覆盖所有选盘模式：
// 推断盘名/手动盘名、序列号 filter、自动选择（exe 内已锁定具体盘）。
// 枚举失败且手动留空（真自动）时各字段为空，不影响安装。
func (c *config) targetDiskConf() string {
	name := c.diskInferred
	if name == "" {
		name = c.disk
	}
	clean := func(s string) string {
		// 只保留安全字符，防 shell 注入/引号破坏
		return regexp.MustCompile(`[^A-Za-z0-9._\- ]`).ReplaceAllString(s, "")
	}
	return fmt.Sprintf("PVE_TARGET_NAME='%s'\nPVE_TARGET_SERIAL='%s'\nPVE_TARGET_MODEL='%s'\nPVE_TARGET_BUS='%s'\nPVE_TARGET_SIZE='%d'\n",
		clean(name), clean(c.diskSerial), clean(c.diskModel), clean(c.diskBus), c.diskSize)
}

// validatePVEISO 校验本地文件是 PVE ISO：能找到 boot/linux26 和 boot/initrd.img，
// 版本优先从文件名 proxmox-ve_X.Y-Z.iso 识别，识别不到返回 "未知版本"。
func validatePVEISO(path string) (version string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, p := range []string{"/boot/linux26", "/boot/initrd.img"} {
		if _, err := findFile(f, p); err != nil {
			if _, err2 := findFile(f, strings.ToUpper(p)); err2 != nil {
				return "", fmt.Errorf("不是 PVE ISO：%v", err)
			}
		}
	}
	m := regexp.MustCompile(`proxmox-ve_([0-9]+\.[0-9]+-[0-9]+)`).FindStringSubmatch(filepath.Base(path))
	if m != nil {
		return m[1], nil
	}
	return "未知版本", nil
}

type winDisk struct {
	Number       int
	FriendlyName string
	Size         uint64
	BusType      string
	SerialNumber string
}

type winNIC struct {
	Name                 string
	InterfaceDescription string
	MacAddress           string
	Status               string
	LinkSpeed            string
}

// genericSerial 判断通用/占位序列号（全0、000...01 等虚拟盘常见），
// 这类序列号与 Linux 侧对不上，不参与匹配（2026-12-30 VMware SATA 实测）。
func genericSerial(s string) bool {
	t := strings.ToLower(regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(s, ""))
	if len(t) < 4 {
		return true
	}
	if len(strings.ReplaceAll(t, "0", "")) < 3 {
		return true
	}
	allSame := true
	for i := 1; i < len(t); i++ {
		if t[i] != t[0] {
			allSame = false
		}
	}
	return allSame
}

// applyDisk 把 GUI 选中的磁盘写入 cfg。idx=-1 自动（优先 NVMe，其次
// SATA/SCSI/SAS/ATA/RAID/未知总线第一块），idx>=0 为 disks 下标。
func applyDisk(cfg *config, disks []winDisk, idx int) {
	if idx < 0 {
		for _, pref := range []string{"NVMe", "SATA", "SCSI", "SAS", "ATA", "RAID", "未知总线"} {
			for i, d := range disks {
				if strings.EqualFold(d.BusType, pref) {
					idx = i
					break
				}
			}
			if idx >= 0 {
				break
			}
		}
		if idx < 0 && len(disks) > 0 {
			idx = 0
		}
	}
	if idx < 0 || idx >= len(disks) {
		return
	}
	d := disks[idx]
	serial := strings.ReplaceAll(strings.TrimSpace(d.SerialNumber), " ", "")
	cfg.diskDesc = fmt.Sprintf("磁盘%d %s %.0fGB %s", d.Number, strings.TrimSpace(d.FriendlyName), float64(d.Size)/1e9, d.BusType)
	cfg.diskSerial = serial
	cfg.diskModel = strings.TrimSpace(d.FriendlyName)
	cfg.diskBus = d.BusType
	cfg.diskSize = d.Size
	sameBus := 0
	for _, o := range disks {
		if strings.EqualFold(o.BusType, d.BusType) {
			sameBus++
		}
	}
	if sameBus == 1 {
		switch strings.ToLower(d.BusType) {
		case "nvme":
			cfg.diskInferred = "nvme0n1"
		case "sata", "scsi", "sas", "ata", "raid":
			cfg.diskInferred = "sda"
		}
	}
	if cfg.diskInferred == "" && (serial == "" || genericSerial(serial)) {
		logf("[警告] 该盘无有效序列号且无法推断盘名，将自动匹配第一块整盘；多盘机器请改手动填盘名（PVE virtio=vda，VMware SCSI/SATA=sda）")
		cfg.diskSerial = ""
	}
}

func applyNIC(cfg *config, nics []winNIC, idx int) {
	if idx < 0 || idx >= len(nics) {
		return
	}
	n := nics[idx]
	cfg.nicMAC = strings.ToLower(strings.NewReplacer("-", "", ":", "").Replace(n.MacAddress))
	cfg.nicDesc = fmt.Sprintf("%s %s MAC:%s", n.Name, n.InterfaceDescription, n.MacAddress)
}

// 官方自动安装（answer.toml）自 PVE 8.2 引入（官方管理指南 2.4 节）。
// 低于 8.2 明确拦截；版本识别不了返回 known=false，GUI 提示风险后由用户决定。
func checkVersion(version string) (known, ok bool) {
	m := regexp.MustCompile(`^([0-9]+)\.([0-9]+)`).FindStringSubmatch(version)
	if m == nil {
		return false, false
	}
	var major, minor int
	fmt.Sscanf(m[1], "%d", &major)
	fmt.Sscanf(m[2], "%d", &minor)
	return true, major > 8 || (major == 8 && minor >= 2)
}

func versionFromName(name string) string {
	m := regexp.MustCompile(`proxmox-ve_([0-9]+\.[0-9]+-[0-9]+)`).FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	return m[1]
}

type isoChoice struct {
	localPath string
	urls      []string
	version   string
	isoName   string
}

// runInstall 制作安装环境：复制/下载 ISO -> 注入 answer.toml -> 小 initrd
// -> GRUB -> bcdedit 临时引导。失败以 fatal panic 抛出，GUI 捕获显示。
func runInstall(cfg *config, uefi bool, iso isoChoice) {
	if err := os.MkdirAll(workDir, 0755); err != nil {
		fatal("创建目录失败: %v", err)
	}
	isoPath := filepath.Join(workDir, iso.isoName)
	if iso.localPath != "" {
		if abs, _ := filepath.Abs(iso.localPath); !strings.EqualFold(abs, isoPath) {
			logf("复制本地 ISO 到 %s", isoPath)
			src, err := os.Open(iso.localPath)
			if err != nil {
				fatal("打开本地 ISO 失败: %v", err)
			}
			dst, err := os.Create(isoPath)
			if err != nil {
				src.Close()
				fatal("创建 ISO 副本失败: %v", err)
			}
			_, err = io.Copy(dst, src)
			src.Close()
			dst.Close()
			if err != nil {
				fatal("复制本地 ISO 失败: %v", err)
			}
		}
	} else if _, err := os.Stat(isoPath); err != nil {
		ok := false
		for _, u := range iso.urls {
			logf("下载 ISO: %s", u)
			if err := download(u, isoPath); err == nil {
				ok = true
				break
			} else {
				logf("失败: %v", err)
			}
		}
		if !ok {
			fatal("ISO 下载失败，请检查网络，或手动把 %s 放到 %s", iso.isoName, workDir)
		}
	} else {
		logf("ISO 已存在，跳过下载")
	}
	// 下载/复制后复核版本（防自定义链接下到低版本）
	if v := versionFromName(iso.isoName); v != "" {
		if known, ok := checkVersion(v); known && !ok {
			fatal("PVE %s 低于 8.2，不支持官方自动安装，已拦截", v)
		}
	}
	if sum, err := sha256File(isoPath); err == nil {
		logf("ISO SHA256: %s", sum)
	}
	if ram := totalRAMGB(); ram > 0 && ram < 4 {
		logf("[警告] 物理内存仅 %.1fGB：安装时 ISO 要复制进内存，建议至少 4GB", ram)
	}
	logf("准备安装文件...")
	if err := prepareISO(isoPath, workDir, cfg.answerTOML(), cfg.targetDiskConf()); err != nil {
		fatal("准备 ISO 失败: %v", err)
	}
	// 小 initrd：脚本替换 initrd 内 /init，扫分区找 proxmox.iso 复制进
	// tmpfs 后 exec 原版 /init.orig。禁止自注入内核参数（rdinit 等会被
	// 安装器带进已装系统，2026-12-30 真机实测装完启动失败）。
	grubCfg := `set timeout=10
insmod part_gpt
insmod part_msdos
insmod fat
insmod ntfs
insmod ntfscomp
insmod search
insmod search_fs_file
insmod all_video
menuentry "Install Proxmox VE (auto)" {
    echo "Searching for /pve-install on all disks..."
    search --no-floppy --file --set=root /pve-install/grub.cfg
    echo "root=$root"
    ls ($root)/pve-install/
    linux /pve-install/linux26 ramdisk_size=16777216 rw quiet splash=silent proxmox-start-auto-installer
    initrd /pve-install/initrd-small.img
    echo "Starting installer..."
}
menuentry "Install Proxmox VE (debug, verbose)" {
    search --no-floppy --file --set=root /pve-install/grub.cfg
    linux /pve-install/linux26 ramdisk_size=16777216 rw proxmox-start-auto-installer loglevel=7
    initrd /pve-install/initrd-small.img
}
`
	if err := os.WriteFile(filepath.Join(workDir, "grub.cfg"), []byte(grubCfg), 0644); err != nil {
		fatal("写 grub.cfg 失败: %v", err)
	}
	if !uefi {
		installBIOSBoot()
	} else {
		installUEFIBoot()
	}
	logf("准备完成！重启后将临时进入安装（一次性引导，失败自动回 Windows），约 5-15 分钟，期间不要断电。")
	logf("装完后浏览器访问 https://<机器IP>:8006 ，用户名 root，密码为你设置的密码。")
	logf("若重启直接进了 Windows，进 BIOS 启动菜单手动选 Install Proxmox VE 条目。")
}

// installUEFIBoot UEFI 路径：GRUB EFI 放 ESP，bcdedit 复制 bootmgr 一次性引导。
func installUEFIBoot() {
	esp := mountESP()
	if esp == "" {
		fatal("挂载 EFI 分区失败")
	}
	efiDir := filepath.Join(esp, "EFI", "pve-install")
	if err := os.MkdirAll(efiDir, 0755); err != nil {
		fatal("创建 EFI 目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(efiDir, "grubx64.efi"), grubEFI, 0644); err != nil {
		fatal("写 GRUB EFI 失败: %v", err)
	}

	cleanupOldEntries()
	// bcdedit 引导（参考 reinstall 的做法）
	run("bcdedit", "/set", "{fwbootmgr}", "displayorder", "{bootmgr}", "/addfirst")
	out, err := run("bcdedit", "/copy", "{bootmgr}", "/d", "Install Proxmox VE")
	if err != nil {
		fatal("bcdedit 复制引导项失败: %s", out)
	}
	id := regexp.MustCompile(`\{[0-9a-fA-F-]+\}`).FindString(out)
	if id == "" {
		fatal("解析引导项 ID 失败: %s", out)
	}
	drive := strings.TrimSuffix(esp, `\`)
	if out, err := run("bcdedit", "/set", id, "device", "partition="+drive); err != nil {
		fatal("bcdedit 设置 device 失败: %s", out)
	}
	if out, err := run("bcdedit", "/set", id, "path", `\EFI\pve-install\grubx64.efi`); err != nil {
		fatal("bcdedit 设置 path 失败: %s", out)
	}
	// 临时第一启动：只设 bootsequence（一次性），displayorder 只加
	// 末尾保留条目供手动选择，永久顺序仍是 Windows（上面已把
	// {bootmgr} 设 displayorder 第一）——安装失败重启自动回 Windows。
	// 个别固件忽略 bootsequence 直接进 Windows 时（2026-12-30 真机
	// 出现过），手动进 BIOS 启动菜单选 Install Proxmox VE。
	if out, err := run("bcdedit", "/set", "{fwbootmgr}", "displayorder", id, "/addlast"); err != nil {
		fatal("bcdedit 设置 displayorder 失败: %s", out)
	}
	if out, err := run("bcdedit", "/set", "{fwbootmgr}", "bootsequence", id); err != nil {
		fatal("bcdedit 设置 bootsequence 失败: %s", out)
	}
	verifyBootEntry("{fwbootmgr}", id)
}

// mountESP 找空闲盘符挂载 EFI 系统分区，返回如 "Z:\"
func mountESP() string {
	// 已挂载？
	for c := 'A'; c <= 'Z'; c++ {
		p := fmt.Sprintf(`%c:\EFI\Microsoft\Boot\bootmgfw.efi`, c)
		if _, err := os.Stat(p); err == nil {
			return fmt.Sprintf(`%c:\`, c)
		}
	}
	for c := 'Z'; c >= 'D'; c-- {
		drive := fmt.Sprintf("%c:", c)
		if _, err := os.Stat(drive + `\`); err == nil {
			continue
		}
		if _, err := run("mountvol", drive, "/s"); err == nil {
			if _, err := os.Stat(drive + `\EFI`); err == nil {
				return drive + `\`
			}
		}
	}
	return ""
}
