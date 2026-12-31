// pve-installer: Windows 双击一键把物理机重装成 Proxmox VE（官方 ISO 无人值守安装）
// 原理参考 bin456789/reinstall：改引导，重启进内存安装环境。
// 本工具：下载 PVE ISO -> 提取内核/initrd -> 生成 answer.toml 注入 ISO 副本 ->
// 内嵌 GRUB 放到 ESP 分区（UEFI）或 C:\g2ldr（BIOS）-> bcdedit 一次性引导 -> 重启进 PVE 自动安装。
package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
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
	"unicode/utf8"
	"unsafe"

	"github.com/klauspost/compress/zstd"
)

// 内嵌资源 zstd 压缩存放（减小 exe 体积），运行时解压。

//go:embed grubx64.efi.zst
var grubEFIZst []byte

// BIOS 版 GRUB：lnxboot.img + 小 core（41KB，bootmgr 加载上限 64KB），
// 内嵌配置自动搜索 /pve-install/grub.cfg，动态模块从 grub/i386-pc 加载。
//
//go:embed g2ldr.zst
var g2ldrZst []byte

//go:embed grub-bios-mods.tar.zst
var grubBiosModsTarZst []byte

func zstdDecompress(data []byte) []byte {
	dec, err := zstd.NewReader(bytes.NewReader(data))
	if err != nil {
		fatal("解压内嵌资源失败: %v", err)
	}
	defer dec.Close()
	out, err := io.ReadAll(dec)
	if err != nil {
		fatal("解压内嵌资源失败: %v", err)
	}
	return out
}

const workDir = `C:\pve-install`

// version 由编译时 ldflags -X main.version=v1.1.4 注入，本地编译默认 dev。
var version = "dev"

const projectURL = "https://github.com/laopan2020/windows-to-pve-installer"
const latestReleaseAPI = "https://api.github.com/repos/laopan2020/windows-to-pve-installer/releases/latest"

// displayVersion 返回界面显示的版本号（带 v 前缀，dev 除外）。
func displayVersion() string {
	v := strings.TrimSpace(version)
	if v == "" {
		return "dev"
	}
	if v != "dev" && !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

// parseVersion 解析 v1.2.3 / 1.2.3-4 为数字段，无法解析返回 nil。
func parseVersion(v string) []int {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil || fmt.Sprint(n) != p {
			return nil
		}
		out[i] = n
	}
	return out
}

// isNewerVersion 判断 latest 是否比 current 新；任一无法解析（如 dev）返回 false。
func isNewerVersion(latest, current string) bool {
	a, b := parseVersion(latest), parseVersion(current)
	if a == nil || b == nil {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// checkLatestVersion 查 GitHub Releases 最新版，返回 tag 和下载页 URL。
func checkLatestVersion() (tag, url string, err error) {
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest(http.MethodGet, latestReleaseAPI, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "windows-to-pve-installer/"+displayVersion())
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return "", "", err
	}
	if rel.TagName == "" {
		return "", "", fmt.Errorf("响应无 tag_name")
	}
	if rel.HTMLURL == "" {
		rel.HTMLURL = projectURL + "/releases/latest"
	}
	return rel.TagName, rel.HTMLURL, nil
}

// 可选版本（x86_64：2026-12-30 核实官方 ISO 目录；arm64：官方
// 2026-08 起发布，文件名 proxmox-ve_<版本>-arm64.iso，只有 9.2/9.3）
var pveVersions = []string{"9.3-1", "9.2-1", "9.1-1", "8.4-1"} // 均 >=8.2，官方自动安装门槛
var pveVersionsARM64 = []string{"9.3-1", "9.2-1"}

// pveVersionsForArch 按架构返回在线下载可选版本。
func pveVersionsForArch(arch string) []string {
	if arch == "arm64" {
		return pveVersionsARM64
	}
	return pveVersions
}

// isoNameFor 官方 ISO 文件名：arm64 带 -arm64 后缀。
func isoNameFor(version, arch string) string {
	if arch == "arm64" {
		return "proxmox-ve_" + version + "-arm64.iso"
	}
	return "proxmox-ve_" + version + ".iso"
}

// archDisplay 架构的人读名。
func archDisplay(arch string) string {
	if arch == "arm64" {
		return "arm64"
	}
	return "x86_64"
}

// archFromName 从文件名/链接识别 ISO 架构：含 arm64/aarch64 为
// arm64；官方命名 proxmox-ve_X.Y-Z.iso（无后缀）为 amd64；
// 其它识别不了返回空。
func archFromName(name string) string {
	lower := strings.ToLower(name)
	if strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64") {
		return "arm64"
	}
	if versionFromName(name) != "" {
		return "amd64"
	}
	return ""
}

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
	// 本工具是 GUI 子系统、无控制台：不加 CREATE_NO_WINDOW 时，
	// fltmc/bcdedit 等控制台子进程会先闪现一个控制台窗口（Win11 明显，
	// 启动时 isAdmin() 调 fltmc 就闪）。HideWindow + CREATE_NO_WINDOW 双保险。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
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
	if err := os.WriteFile(`C:\g2ldr`, zstdDecompress(g2ldrZst), 0644); err != nil {
		fatal("写 C:\\g2ldr 失败: %v", err)
	}
	modDir := filepath.Join(workDir, "grub", "i386-pc")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		fatal("创建模块目录失败: %v", err)
	}
	tr := tar.NewReader(bytes.NewReader(zstdDecompress(grubBiosModsTarZst)))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			fatal("解压 GRUB 模块失败: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			fatal("解压 GRUB 模块失败: %v", err)
		}
		if err := os.WriteFile(filepath.Join(modDir, filepath.Base(hdr.Name)), data, 0644); err != nil {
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

const officialSHA256SUMS = "https://download.proxmox.com/iso/SHA256SUMS"

// parseSHA256SUMS 从官方 SHA256SUMS 内容里取指定 ISO 的哈希。
func parseSHA256SUMS(content, isoName string) string {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == isoName && len(fields[0]) == 64 {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// officialISOChecksum 拉官方 SHA256SUMS 取指定 ISO 的预期哈希。
func officialISOChecksum(isoName string) (string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(officialSHA256SUMS)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	sum := parseSHA256SUMS(string(body), isoName)
	if sum == "" {
		return "", fmt.Errorf("官方 SHA256SUMS 里没有 %s", isoName)
	}
	return sum, nil
}

// verifyDownloadedISO 校验下载的 ISO 与官方 SHA256 是否一致。
// 返回 (checked, ok)：checked=false 表示没法校验（自定义链接/拉不到
// 官方校验文件），已打日志说明，调用方按通过处理。
func verifyDownloadedISO(path, isoName string, custom bool) (checked, ok bool) {
	if custom {
		logf("自定义下载链接无官方校验，跳过 SHA256 校验")
		return false, true
	}
	expected, err := officialISOChecksum(isoName)
	if err != nil {
		logf("[警告] 获取官方 SHA256SUMS 失败（%v），跳过校验", err)
		return false, true
	}
	actual, err := sha256File(path)
	if err != nil {
		logf("[警告] 计算 ISO SHA256 失败（%v），跳过校验", err)
		return false, true
	}
	if strings.EqualFold(actual, expected) {
		logf("ISO SHA256 校验通过（官方）: %s", actual)
		return true, true
	}
	logf("[错误] ISO SHA256 校验不符！官方 %s，实际 %s", expected, actual)
	return true, false
}

// verifyLocalISO 本地 ISO 可选校验：文件名能识别为官方 ISO 时比对
// 官方哈希，不符只警告（可能是修改版），不拦截。
func verifyLocalISO(path string) {
	name := filepath.Base(path)
	if versionFromName(name) == "" {
		logf("本地 ISO 文件名无法识别版本，跳过官方 SHA256 校验")
		return
	}
	expected, err := officialISOChecksum(name)
	if err != nil {
		logf("[警告] 获取官方 SHA256SUMS 失败（%v），跳过本地 ISO 校验", err)
		return
	}
	actual, err := sha256File(path)
	if err != nil {
		logf("[警告] 计算本地 ISO SHA256 失败（%v），跳过校验", err)
		return
	}
	if strings.EqualFold(actual, expected) {
		logf("本地 ISO SHA256 校验通过（官方原版）: %s", actual)
	} else {
		logf("[警告] 本地 ISO 与官方 SHA256 不符（官方 %s，实际 %s），可能是修改版或文件损坏，第三方修改镜像可能不兼容", expected, actual)
	}
}

// downloadISOVerified 依次从各下载源下载 ISO 并校验官方 SHA256，
// 校验不符删掉换下一个源重下。全部失败返回 error。
func downloadISOVerified(urls []string, dst, isoName string, custom bool) error {
	var lastErr error
	for _, u := range urls {
		logf("下载 ISO: %s", u)
		if err := download(u, dst); err != nil {
			logf("失败: %v", err)
			lastErr = err
			continue
		}
		if _, ok := verifyDownloadedISO(dst, isoName, custom); !ok {
			os.Remove(dst)
			logf("校验不符，删除并换源重下")
			lastErr = fmt.Errorf("SHA256 校验不符")
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用下载源")
	}
	return lastErr
}

// ensureDownloadedISO 确保 dst 有可用 ISO：已有缓存先校验，不符删掉
// 重下；没有则下载校验。custom 为自定义链接时跳过官方校验。
func ensureDownloadedISO(urls []string, dst, isoName string, custom bool) error {
	if _, err := os.Stat(dst); err == nil {
		logf("ISO 已存在，校验后使用: %s", dst)
		if _, ok := verifyDownloadedISO(dst, isoName, custom); ok {
			return nil
		}
		os.Remove(dst)
		logf("缓存 ISO 校验不符，已删除，重新下载")
	}
	return downloadISOVerified(urls, dst, isoName, custom)
}

type config struct {
	password          string
	fqdn              string
	static            bool
	cidr              string
	gateway           string
	dns               string
	disk              string // sda / nvme0n1 等手动盘名，空=不用 disk-list
	diskSerial        string // 选中的物理磁盘序列号，空=自动匹配
	diskInferred      string // 选中盘是该总线唯一一块时推断的 Linux 盘名（nvme0n1/sda），优先于序列号 filter
	diskDesc          string // 选中磁盘的描述（型号/容量），确认时打印
	diskModel         string // 选中盘型号（写入 pve-target.conf 备查）
	diskBus           string // 选中盘总线类型（同上）
	diskSize          uint64 // 选中盘容量字节（同上，定位时校验防清错盘）
	nicMAC            string // 选中网卡 MAC（小写无分隔符），空=自动第一块有线网卡
	nicDesc           string // 选中网卡的描述，确认时打印
	customAnswer      string // 用户自定义 answer.toml 全文，非空时优先于自动生成
	fetchMode         string // answer 获取方式：iso（默认）/ http / partition
	answerURL         string // http 模式写入 ISO 的 URL，空=DHCP option 250 / DNS TXT
	certFP            string // http 模式 HTTPS 证书 SHA256 指纹，可空
	partitionLabel    string // partition 模式分区卷标，空=proxmox-ais
	firstBootMode     string // 首次开机脚本：空=不启用 / iso=脚本或二进制注入 ISO / url=from-url 下载
	firstBootScript   string // 粘贴/选文件读入的脚本内容（iso 模式注入 ISO 根目录 proxmox-first-boot）
	firstBootFile     []byte // 选择的 Linux ELF 二进制（与 ISO 同架构，非空时优先于脚本注入）
	firstBootFileName string // 选择的文件名（确认弹窗/日志显示）
	firstBootURL      string // url 模式脚本下载地址
	firstBootOrdering string // 执行时机：fully-up（默认）/ network-online / before-network
	isoArch           string // 目标 ISO 架构 amd64/arm64，首次开机二进制校验跟随
}

// ---- 首次开机脚本（官方 [first-boot]，PVE 8.3-1 起引入）----
// 官方格式（2026-12-31 核对 pve.proxmox.com/wiki/Automated_Installation
// 及官方源码常量 FIRST_BOOT_EXEC_NAME）：
//   [first-boot]
//   source = "from-iso" 或 "from-url"（没有 from-dhcp）
//   ordering = "before-network" / "network-online" / "fully-up"（默认）
//   url = "..."（from-url 必填），可选 cert-fingerprint
// from-iso 时可执行文件放 ISO 根目录，文件名固定 proxmox-first-boot
// （官方 prepare-iso --on-first-boot 注入的就是这个名）。官方文档
// （2026-12-31 核对）：可以是带 shebang 的脚本，也可以是编译好的
// 二进制；二进制须与 ISO 同架构（x86_64 ISO 配 x86_64、arm64 ISO 配
// aarch64）、建议静态链接，最大 1 MiB。
// 安装器把文件拷到目标 /var/lib/proxmox-first-boot/ 后 chmod -R 0700，
// 可执行位有保证。装完首次开机由 proxmox-first-boot 包执行。

const firstBootMaxSize = 1024 * 1024

type firstBootCfg struct {
	mode     string // iso / url，空=不启用
	url      string
	ordering string
	custom   bool // 来自自定义 answer.toml 的 [first-boot] 段
}

// parseFirstBootSection 解析 answer.toml 里的 [first-boot] 段，
// 返回键值和是否含该段。只认简单 key = "value" 行。
func parseFirstBootSection(txt string) (map[string]string, bool) {
	kv := map[string]string{}
	section := ""
	found := false
	for _, raw := range strings.Split(txt, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			if section == "first-boot" {
				found = true
			}
			continue
		}
		if section != "first-boot" {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, "\"'")
		kv[key] = val
	}
	return kv, found
}

func normalizeOrdering(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "before-network", "network-online":
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return "fully-up"
	}
}

// firstBoot 生效的首次开机脚本配置：自定义 answer.toml 已含
// [first-boot] 时以自定义为准（界面选项不覆盖、不冲突）；
// 自定义没写时用界面「高级」里的选项。
func (c *config) firstBoot() firstBootCfg {
	if strings.TrimSpace(c.customAnswer) != "" {
		if kv, found := parseFirstBootSection(c.customAnswer); found {
			fb := firstBootCfg{ordering: normalizeOrdering(kv["ordering"]), custom: true, url: kv["url"]}
			switch kv["source"] {
			case "from-iso":
				fb.mode = "iso"
			case "from-url":
				fb.mode = "url"
			}
			return fb
		}
	}
	fb := firstBootCfg{ordering: normalizeOrdering(c.firstBootOrdering), url: strings.TrimSpace(c.firstBootURL)}
	switch strings.ToLower(strings.TrimSpace(c.firstBootMode)) {
	case "iso", "url":
		fb.mode = strings.ToLower(strings.TrimSpace(c.firstBootMode))
	}
	return fb
}

func (c *config) firstBootEnabled() bool { return c.firstBoot().mode != "" }

// firstBootSectionTOML 生成 [first-boot] 段（界面选项版）。
func (c *config) firstBootSectionTOML() string {
	fb := c.firstBoot()
	if fb.mode == "" || fb.custom {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n[first-boot]\n")
	if fb.mode == "iso" {
		b.WriteString("source = \"from-iso\"\n")
	} else {
		b.WriteString("source = \"from-url\"\n")
		fmt.Fprintf(&b, "url = %q\n", fb.url)
	}
	fmt.Fprintf(&b, "ordering = %q\n", fb.ordering)
	return b.String()
}

// normalizedFirstBootScript 规范化粘贴脚本：CRLF 转 LF、去首尾空行、
// 缺 shebang 自动补 #!/bin/sh（官方要求脚本以 shebang 开头）、末尾补换行。
func (c *config) normalizedFirstBootScript() string {
	s := strings.ReplaceAll(c.firstBootScript, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Trim(s, " \t\n")
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "#!") {
		s = "#!/bin/sh\n" + s
	}
	return s + "\n"
}

// validateFirstBootELF 校验二进制是与 ISO 同架构的 Linux ELF
// （arch=arm64 要求 aarch64，其余要求 x86_64），返回错误说明
// （空=通过）和是否动态链接（含 PT_INTERP，官方建议静态链接，
// 动态的首次开机时库不保证齐全，只警告不拦截）。
func validateFirstBootELF(data []byte, arch string) (errMsg string, dynamic bool) {
	if len(data) < 64 || data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F' {
		return "不是 ELF 二进制", false
	}
	if data[4] != 2 {
		return "ELF 不是 64 位（首次开机二进制须 64 位 Linux ELF）", false
	}
	if data[5] != 1 {
		return "ELF 不是小端序（首次开机二进制须小端序 Linux ELF）", false
	}
	typ := binary.LittleEndian.Uint16(data[16:18])
	if typ != 2 && typ != 3 { // ET_EXEC / ET_DYN
		return "ELF 不是可执行文件（ET_EXEC/ET_DYN）", false
	}
	wantMachine, wantName := uint16(62), "x86_64" // EM_X86_64
	if arch == "arm64" {
		wantMachine, wantName = 183, "aarch64" // EM_AARCH64
	}
	if machine := binary.LittleEndian.Uint16(data[18:20]); machine != wantMachine {
		gotName := fmt.Sprintf("e_machine=%d", machine)
		switch machine {
		case 62:
			gotName = "x86_64"
		case 183:
			gotName = "aarch64"
		}
		return fmt.Sprintf("ELF 架构是 %s，但当前 ISO 是 %s，首次开机跑不了；请选 %s Linux ELF 二进制或脚本", gotName, wantName, wantName), false
	}
	phoff := binary.LittleEndian.Uint64(data[32:40])
	phentsize := int(binary.LittleEndian.Uint16(data[54:56]))
	phnum := int(binary.LittleEndian.Uint16(data[56:58]))
	if phoff > 0 && phentsize >= 4 && phnum > 0 && phnum < 256 {
		for i := 0; i < phnum; i++ {
			off := phoff + uint64(i*phentsize)
			if off+4 > uint64(len(data)) {
				break
			}
			if binary.LittleEndian.Uint32(data[off:off+4]) == 3 { // PT_INTERP
				dynamic = true
			}
		}
	}
	return "", dynamic
}

// classifyFirstBootFile 分类用户选择的文件：与 ISO 同架构的 ELF
// 二进制原样注入；文本脚本读入编辑框（脚本不限架构）；Windows exe、
// 架构不符、非文本一律拦截说明。
// kind = "binary" / "script"，errMsg 非空表示拒绝。
func classifyFirstBootFile(data []byte, arch string) (kind, script, errMsg, warn string) {
	if len(data) == 0 {
		return "", "", "文件为空", ""
	}
	if len(data) > firstBootMaxSize {
		return "", "", fmt.Sprintf("文件 %.2f MiB，超过官方上限 1 MiB", float64(len(data))/(1024*1024)), ""
	}
	if len(data) >= 4 && data[0] == 0x7f && data[1] == 'E' && data[2] == 'L' && data[3] == 'F' {
		msg, dynamic := validateFirstBootELF(data, arch)
		if msg != "" {
			return "", "", msg, ""
		}
		if dynamic {
			warn = "该二进制是动态链接的，官方建议静态链接，首次开机时依赖库不保证齐全，可能跑不起来"
		}
		return "binary", "", "", warn
	}
	if len(data) >= 2 && data[0] == 'M' && data[1] == 'Z' {
		return "", "", "这是 Windows 程序（PE/exe），PVE 是 Linux，首次开机跑不了；请选与 ISO 同架构的 Linux ELF 二进制或脚本", ""
	}
	text := strings.TrimPrefix(string(data), "\ufeff") // 去 BOM
	if strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return "", "", "文件不是文本脚本，也不是 Linux ELF 二进制，已拒绝", ""
	}
	if strings.TrimSpace(text) == "" {
		return "", "", "脚本内容为空", ""
	}
	return "script", text, "", ""
}

// firstBootPayload 注入 ISO 的 proxmox-first-boot 内容：选了二进制
// 原样注入，否则注入规范化脚本。
func (c *config) firstBootPayload() []byte {
	if len(c.firstBootFile) > 0 {
		return append([]byte(nil), c.firstBootFile...)
	}
	if script := c.normalizedFirstBootScript(); script != "" {
		return []byte(script)
	}
	return nil
}

// firstBootDesc 人读描述，确认弹窗/日志用；未启用返回空。
func (c *config) firstBootDesc() string {
	fb := c.firstBoot()
	if fb.mode == "" {
		return ""
	}
	ordering := map[string]string{
		"fully-up":       "完全启动后（fully-up）",
		"network-online": "网络通后（network-online）",
		"before-network": "网络起来前（before-network）",
	}[fb.ordering]
	if fb.mode == "iso" {
		if len(c.firstBootFile) > 0 {
			name := c.firstBootFileName
			if name == "" {
				name = "二进制文件"
			}
			desc := fmt.Sprintf("首次开机二进制：%s（%s ELF，%.0f KiB）注入 ISO，%s执行",
				name, archDisplay(c.isoArch), float64(len(c.firstBootFile))/1024, ordering)
			if _, dynamic := validateFirstBootELF(c.firstBootFile, c.isoArch); dynamic {
				desc += "（动态链接，官方建议静态链接，可能因缺库失败）"
			}
			return desc
		}
		if c.firstBootFileName != "" {
			return "首次开机脚本：" + c.firstBootFileName + " 注入 ISO，" + ordering + "执行"
		}
		return "首次开机脚本：粘贴脚本注入 ISO，" + ordering + "执行"
	}
	return "首次开机脚本：从 " + fb.url + " 下载，" + ordering + "执行"
}

// fetchModeOrDefault 返回规范化获取方式，未知/空按 iso。
func (c *config) fetchModeOrDefault() string {
	switch strings.ToLower(strings.TrimSpace(c.fetchMode)) {
	case "http", "partition":
		return strings.ToLower(strings.TrimSpace(c.fetchMode))
	default:
		return "iso"
	}
}

func (c *config) partitionLabelOrDefault() string {
	if v := strings.TrimSpace(c.partitionLabel); v != "" {
		return v
	}
	return "proxmox-ais"
}

// autoInstallerModeTOML 生成官方 prepare-iso 写入 ISO 根目录的
// auto-installer-mode.toml。字段与官方 proxmox-auto-installer
// AutoInstSettings 序列化一致（2026-12-31 核对官方源码/文档）：
// mode / partition_label / [http] url、cert_fingerprint（下划线）。
// http 的 url、cert_fingerprint 为空时官方省略该键，安装器改从
// DHCP option 250/251 或 DNS TXT 记录获取。
func (c *config) autoInstallerModeTOML() string {
	var b strings.Builder
	fmt.Fprintf(&b, "mode = %q\n", c.fetchModeOrDefault())
	fmt.Fprintf(&b, "partition_label = %q\n", c.partitionLabelOrDefault())
	b.WriteString("\n[http]\n")
	if c.fetchModeOrDefault() == "http" {
		if v := strings.TrimSpace(c.answerURL); v != "" {
			fmt.Fprintf(&b, "url = %q\n", v)
		}
		if v := strings.TrimSpace(c.certFP); v != "" {
			fmt.Fprintf(&b, "cert_fingerprint = %q\n", v)
		}
	}
	return b.String()
}

// isoInjectFiles 按获取方式返回要注入 ISO 根目录的文件：
// iso 模式注入 answer.toml + mode；http/partition 只注入 mode，
// answer 分别由服务端/独立分区提供（与官方 prepare-iso 一致）。
func (c *config) isoInjectFiles() map[string][]byte {
	files := map[string][]byte{
		"AUTO_INS.TOM;1": []byte(c.autoInstallerModeTOML()),
	}
	if c.fetchModeOrDefault() == "iso" {
		files["ANSWER.TOML;1"] = []byte(c.answerTOML())
	}
	// 首次开机脚本 from-iso：官方固定文件名 proxmox-first-boot 放 ISO
	// 根目录（ISO9660 名 PROXMOX_FB;1 + Rock Ridge 长名）。http/partition
	// 模式也注入：answer 由服务端/分区提供时写 source="from-iso" 即可用。
	if c.firstBoot().mode == "iso" {
		if payload := c.firstBootPayload(); len(payload) > 0 {
			files["PROXMOX_FB;1"] = payload
		}
	}
	return files
}

// fetchDesc 获取方式的人读描述，确认弹窗/日志用。
func (c *config) fetchDesc() string {
	switch c.fetchModeOrDefault() {
	case "http":
		if v := strings.TrimSpace(c.answerURL); v != "" {
			return "HTTP 网络获取（" + v + "）"
		}
		return "HTTP 网络获取（URL 由 DHCP option 250 / DNS TXT 提供）"
	case "partition":
		return "独立分区（卷标 " + c.partitionLabelOrDefault() + " 根目录 answer.toml）"
	default:
		return "ISO 内嵌 answer.toml"
	}
}

func (c *config) answerTOML() string {
	if strings.TrimSpace(c.customAnswer) != "" {
		// 自定义已含 [first-boot] 以自定义为准；没写但界面启用了
		// 首次开机脚本时，把生成段追加到自定义配置后面。
		if _, found := parseFirstBootSection(c.customAnswer); found {
			return c.customAnswer
		}
		if sec := c.firstBootSectionTOML(); sec != "" {
			base := c.customAnswer
			if !strings.HasSuffix(base, "\n") {
				base += "\n"
			}
			return base + sec
		}
		return c.customAnswer
	}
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
	b.WriteString(c.firstBootSectionTOML())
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

// validatePVEISO 校验本地文件是 PVE ISO：能找到 boot/linux26 和
// boot/initrd.img，版本优先从文件名 proxmox-ve_X.Y-Z[-arm64].iso
// 识别（识别不到返回 "未知版本"）；架构先看文件名，再看内核头
// （arm64 Image 偏移 56 魔数 ARM64，x86 bzImage 偏移 0x202
// "HdrS"），再看 EFI 引导文件名，都识别不了返回空。
func validatePVEISO(path string) (version, arch string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	var kernel *dirEntry
	for _, p := range []string{"/boot/linux26", "/boot/initrd.img"} {
		e, err := findFile(f, p)
		if err != nil {
			e, err = findFile(f, strings.ToUpper(p))
			if err != nil {
				return "", "", fmt.Errorf("不是 PVE ISO：%v", err)
			}
		}
		if p == "/boot/linux26" {
			kernel = e
		}
	}
	version = versionFromName(filepath.Base(path))
	if version == "" {
		version = "未知版本"
	}
	arch = archFromName(filepath.Base(path))
	if arch == "" && kernel != nil && kernel.size > 0 {
		n := int64(kernel.size)
		if n > 1024 {
			n = 1024
		}
		head := make([]byte, n)
		if _, err := f.ReadAt(head, int64(kernel.extent)*sectorSize); err == nil {
			switch {
			case len(head) >= 60 && string(head[56:60]) == "ARM\x64":
				arch = "arm64"
			case len(head) >= 0x206 && string(head[0x202:0x206]) == "HdrS":
				arch = "amd64"
			}
		}
	}
	if arch == "" {
		if _, err := findFile(f, "/efi/boot/bootaa64.efi"); err == nil {
			arch = "arm64"
		} else if _, err := findFile(f, "/efi/boot/bootx64.efi"); err == nil {
			arch = "amd64"
		}
	}
	return version, arch, nil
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
	arch      string // amd64 / arm64，空按 amd64
	custom    bool   // 自定义下载链接，无官方 SHA256 校验
}

// runInstall 制作安装环境：复制/下载 ISO -> 注入 answer.toml -> 小 initrd
// -> GRUB -> bcdedit 临时引导。失败以 fatal panic 抛出，GUI 捕获显示。
func runInstall(cfg *config, uefi bool, iso isoChoice) {
	if iso.arch == "arm64" {
		fatal("arm64 ISO 不能装到当前 x86 机器：请用「高级 → 导出自动安装 ISO」导出后刻 U 盘，到 ARM 机器上安装")
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		fatal("创建目录失败: %v", err)
	}
	isoPath := filepath.Join(workDir, iso.isoName)
	if iso.localPath != "" {
		verifyLocalISO(iso.localPath)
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
	} else if err := ensureDownloadedISO(iso.urls, isoPath, iso.isoName, iso.custom); err != nil {
		fatal("ISO 下载失败（%v），请检查网络，或手动把 %s 放到 %s", err, iso.isoName, workDir)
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
	logf("answer 获取方式: %s", cfg.fetchDesc())
	logf("准备安装文件...")
	if err := prepareISO(isoPath, workDir, cfg, cfg.targetDiskConf()); err != nil {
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
	if err := os.WriteFile(filepath.Join(efiDir, "grubx64.efi"), zstdDecompress(grubEFIZst), 0644); err != nil {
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

// exportAutoISO 按当前配置导出自动安装 ISO：注入 answer.toml +
// auto-installer-mode.toml 到 ISO 副本，保存到用户选的位置。
// 官方 ISO 的 grub.cfg 检测到 auto-installer-mode.toml 后会把
// Automated 菜单项设为默认（10 秒超时），刻 U 盘即可自动安装。
// 不改引导、不重启。失败以 fatal panic 抛出，GUI 捕获显示。
func exportAutoISO(cfg *config, iso isoChoice, dst string) {
	src := iso.localPath
	if src != "" {
		verifyLocalISO(src)
	} else {
		// 在线 ISO：优先用 C:\pve-install 里已下载的缓存，否则下到临时目录；
		// 缓存和新下载都校验官方 SHA256，不符换源重下。
		cached := filepath.Join(workDir, iso.isoName)
		if _, err := os.Stat(cached); err == nil {
			src = cached
		} else {
			src = filepath.Join(os.TempDir(), iso.isoName)
		}
		if err := ensureDownloadedISO(iso.urls, src, iso.isoName, iso.custom); err != nil {
			fatal("ISO 下载失败（%v），请检查网络", err)
		}
	}
	if absSrc, _ := filepath.Abs(src); true {
		if absDst, _ := filepath.Abs(dst); strings.EqualFold(absSrc, absDst) {
			fatal("导出位置不能与源 ISO 相同，请换个文件名")
		}
	}
	if v := versionFromName(filepath.Base(src)); v != "" {
		if known, ok := checkVersion(v); known && !ok {
			fatal("PVE %s 低于 8.2，不支持官方自动安装，已拦截", v)
		}
	}
	if _, arch, err := validatePVEISO(src); err != nil {
		fatal("ISO 校验失败: %v", err)
	} else if arch != "" {
		logf("ISO 架构: %s", archDisplay(arch))
	}
	logf("导出自动安装 ISO 到 %s（复制约 1.8GB，请稍候）...", dst)
	if err := injectFiles(src, dst, cfg.isoInjectFiles()); err != nil {
		fatal("导出 ISO 失败: %v", err)
	}
	if sum, err := sha256File(dst); err == nil {
		logf("导出完成 SHA256: %s", sum)
	}
	logf("已导出: %s", dst)
	logf("answer 获取方式: %s", cfg.fetchDesc())
	if d := cfg.firstBootDesc(); d != "" {
		logf("%s", d)
	}
	switch cfg.fetchModeOrDefault() {
	case "http":
		logf("刻录到 U 盘后从 U 盘启动，10 秒后自动进入无人值守安装，安装器会向 answer 服务端发送 POST 请求获取配置（不跟随重定向，URL 须指向最终地址）。")
	case "partition":
		logf("刻录到 U 盘后从 U 盘启动，10 秒后自动进入无人值守安装；请先把 answer.toml 放到卷标为 %s 的分区根目录。", cfg.partitionLabelOrDefault())
	default:
		logf("刻录到 U 盘（dd/Rufus DD 模式）后从 U 盘启动，10 秒后自动进入无人值守安装，会清空 answer.toml 里选定的目标硬盘。")
	}
}
