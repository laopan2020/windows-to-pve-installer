package main

import (
	"strings"
	"testing"
)

func TestFirstBootPasteScript(t *testing.T) {
	cfg := &config{password: "testpassword123", fqdn: "pve.local",
		firstBootMode: "iso", firstBootScript: "echo hi\r\necho bye\r\n", firstBootOrdering: "network-online"}
	ans := cfg.answerTOML()
	if !strings.Contains(ans, "[first-boot]\nsource = \"from-iso\"\nordering = \"network-online\"\n") {
		t.Fatalf("answer missing first-boot section:\n%s", ans)
	}
	if msg := validateAnswerTOML(ans); msg != "" {
		t.Fatalf("generated answer should validate: %s", msg)
	}
	files := cfg.isoInjectFiles()
	script, ok := files["PROXMOX_FB;1"]
	if !ok {
		t.Fatal("script should be injected into ISO")
	}
	if string(script) != "#!/bin/sh\necho hi\necho bye\n" {
		t.Fatalf("script not normalized: %q", script)
	}
}

func TestFirstBootURL(t *testing.T) {
	cfg := &config{password: "testpassword123", fqdn: "pve.local",
		firstBootMode: "url", firstBootURL: "http://192.168.1.10/first-boot.sh"}
	ans := cfg.answerTOML()
	if !strings.Contains(ans, "source = \"from-url\"\nurl = \"http://192.168.1.10/first-boot.sh\"\nordering = \"fully-up\"") {
		t.Fatalf("answer missing from-url section:\n%s", ans)
	}
	if _, ok := cfg.isoInjectFiles()["PROXMOX_FB;1"]; ok {
		t.Fatal("url mode must not inject script file")
	}
}

func TestFirstBootCustomWins(t *testing.T) {
	custom := "[global]\nfqdn = \"pve.local\"\nroot-password = \"x12345678\"\n\n[network]\nsource = \"from-dhcp\"\n\n[disk-setup]\nfilesystem = \"ext4\"\ndisk-list = [\"sda\"]\n\n[first-boot]\nsource = \"from-url\"\nurl = \"https://example.com/fb.sh\"\nordering = \"before-network\"\n"
	cfg := &config{customAnswer: custom, firstBootMode: "iso", firstBootScript: "echo hi"}
	if cfg.answerTOML() != custom {
		t.Fatal("custom [first-boot] should win, answer unchanged")
	}
	if _, ok := cfg.isoInjectFiles()["PROXMOX_FB;1"]; ok {
		t.Fatal("custom from-url must not inject pasted script")
	}
	// 自定义没写 [first-boot]、界面启用时追加生成段
	cfg2 := &config{customAnswer: strings.Split(custom, "[first-boot]")[0],
		firstBootMode: "iso", firstBootScript: "#!/bin/bash\necho hi"}
	if !strings.Contains(cfg2.answerTOML(), "[first-boot]\nsource = \"from-iso\"") {
		t.Fatal("first-boot section should be appended to custom answer")
	}
	if _, ok := cfg2.isoInjectFiles()["PROXMOX_FB;1"]; !ok {
		t.Fatal("script should be injected")
	}
	// 自定义 from-iso + 界面粘贴脚本：注入脚本
	cfg3 := &config{customAnswer: strings.Replace(custom, "from-url", "from-iso", 1),
		firstBootMode: "iso", firstBootScript: "echo hi"}
	if _, ok := cfg3.isoInjectFiles()["PROXMOX_FB;1"]; !ok {
		t.Fatal("custom from-iso with pasted script should inject")
	}
}

func TestFirstBootValidation(t *testing.T) {
	base := "[global]\nfqdn = \"pve.local\"\nroot-password = \"x12345678\"\n[network]\nsource = \"from-dhcp\"\n[disk-setup]\nfilesystem = \"ext4\"\ndisk-list = [\"sda\"]\n"
	if msg := validateAnswerTOML(base + "[first-boot]\nsource = \"from-dhcp\"\n"); msg == "" {
		t.Fatal("from-dhcp should be rejected")
	}
	if msg := validateAnswerTOML(base + "[first-boot]\nsource = \"from-url\"\n"); msg == "" {
		t.Fatal("from-url without url should be rejected")
	}
	if msg := validateAnswerTOML(base + "[first-boot]\nsource = \"from-iso\"\nordering = \"whenever\"\n"); msg == "" {
		t.Fatal("bad ordering should be rejected")
	}
}

// makeELF 造最小 ELF64 头（可带 PT_INTERP 模拟动态链接）。
func makeELF(machine uint16, dynamic bool) []byte {
	data := make([]byte, 64+56)
	copy(data, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	data[16] = 2 // ET_EXEC
	data[18] = byte(machine)
	data[19] = byte(machine >> 8)
	data[32] = 64 // e_phoff
	data[54] = 56 // e_phentsize
	data[56] = 1  // e_phnum
	if dynamic {
		data[64] = 3 // PT_INTERP
	}
	return data
}

func TestFirstBootBinaryFile(t *testing.T) {
	elf := makeELF(62, false)
	kind, _, errMsg, warn := classifyFirstBootFile(elf, "amd64")
	if kind != "binary" || errMsg != "" || warn != "" {
		t.Fatalf("static x86_64 ELF should pass: kind=%s err=%s warn=%s", kind, errMsg, warn)
	}
	cfg := &config{password: "testpassword123", fqdn: "pve.local",
		firstBootMode: "iso", firstBootFile: elf, firstBootFileName: "init-bin"}
	if got := cfg.isoInjectFiles()["PROXMOX_FB;1"]; string(got) != string(elf) {
		t.Fatal("binary must be injected verbatim")
	}
	if msg := validateFirstBoot(cfg); msg != "" {
		t.Fatalf("binary config should validate: %s", msg)
	}
	if d := cfg.firstBootDesc(); !strings.Contains(d, "init-bin") || !strings.Contains(d, "x86_64 ELF") {
		t.Fatalf("desc should mention binary: %s", d)
	}
	// 动态链接只警告
	if _, _, errMsg, warn := classifyFirstBootFile(makeELF(62, true), "amd64"); errMsg != "" || warn == "" {
		t.Fatalf("dynamic ELF should warn not reject: err=%s warn=%s", errMsg, warn)
	}
	// 架构跟随 ISO：x86 ISO 拒 aarch64，arm64 ISO 收 aarch64 拒 x86_64
	if _, _, errMsg, _ := classifyFirstBootFile(makeELF(183, false), "amd64"); errMsg == "" {
		t.Fatal("aarch64 ELF should be rejected for amd64 ISO")
	}
	if kind, _, errMsg, _ := classifyFirstBootFile(makeELF(183, false), "arm64"); kind != "binary" || errMsg != "" {
		t.Fatalf("aarch64 ELF should pass for arm64 ISO: kind=%s err=%s", kind, errMsg)
	}
	if _, _, errMsg, _ := classifyFirstBootFile(makeELF(62, false), "arm64"); errMsg == "" {
		t.Fatal("x86_64 ELF should be rejected for arm64 ISO")
	}
	// 脚本不限架构
	if kind, _, errMsg, _ := classifyFirstBootFile([]byte("#!/bin/sh\necho hi\n"), "arm64"); kind != "script" || errMsg != "" {
		t.Fatalf("script should pass for arm64 ISO: kind=%s err=%s", kind, errMsg)
	}
	// arm64 config 描述与校验
	acfg := &config{password: "testpassword123", fqdn: "pve.local", isoArch: "arm64",
		firstBootMode: "iso", firstBootFile: makeELF(183, false), firstBootFileName: "init-arm"}
	if msg := validateFirstBoot(acfg); msg != "" {
		t.Fatalf("arm64 binary config should validate: %s", msg)
	}
	if d := acfg.firstBootDesc(); !strings.Contains(d, "arm64 ELF") {
		t.Fatalf("desc should mention arm64: %s", d)
	}
	if _, _, errMsg, _ := classifyFirstBootFile([]byte("MZ\x90\x00windows exe"), "amd64"); errMsg == "" {
		t.Fatal("Windows PE should be rejected")
	}
	if _, _, errMsg, _ := classifyFirstBootFile([]byte{0x01, 0x02, 0x00, 0x03}, "amd64"); errMsg == "" {
		t.Fatal("non-text non-ELF should be rejected")
	}
	if _, _, errMsg, _ := classifyFirstBootFile(make([]byte, firstBootMaxSize+1), "amd64"); errMsg == "" {
		t.Fatal("oversize should be rejected")
	}
	// 脚本文件读入（含 BOM）
	kind, script, errMsg, _ := classifyFirstBootFile([]byte("\ufeff#!/bin/sh\necho hi\n"), "amd64")
	if kind != "script" || errMsg != "" || !strings.HasPrefix(script, "#!/bin/sh") {
		t.Fatalf("script file should be read in: kind=%s err=%s script=%q", kind, errMsg, script)
	}
}

func TestArchHelpers(t *testing.T) {
	if got := isoNameFor("9.3-1", "arm64"); got != "proxmox-ve_9.3-1-arm64.iso" {
		t.Fatalf("arm64 iso name: %s", got)
	}
	if got := isoNameFor("9.3-1", "amd64"); got != "proxmox-ve_9.3-1.iso" {
		t.Fatalf("amd64 iso name: %s", got)
	}
	if v := pveVersionsForArch("arm64"); len(v) != 2 || v[0] != "9.3-1" || v[1] != "9.2-1" {
		t.Fatalf("arm64 versions: %v", v)
	}
	cases := map[string]string{
		"proxmox-ve_9.3-1-arm64.iso":             "arm64",
		"https://x/proxmox-ve_9.2-1-arm64.iso":   "arm64",
		"proxmox-ve_9.3-1.iso":                   "amd64",
		"https://x/proxmox-ve_8.4-1.iso?token=1": "amd64",
		"custom.iso":                             "",
		"C:\\isos\\pve-aarch64.iso":              "arm64",
	}
	for name, want := range cases {
		if got := archFromName(name); got != want {
			t.Fatalf("archFromName(%q)=%q want %q", name, got, want)
		}
	}
}
