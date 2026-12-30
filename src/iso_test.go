package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func containsBytes(b, sub []byte) bool { return bytes.Contains(b, sub) }

func TestPrepareISO(t *testing.T) {
	iso := os.Getenv("PVE_ISO")
	if iso == "" {
		t.Skip("PVE_ISO not set")
	}
	dir := t.TempDir()
	cfg := &config{password: "testpassword123", fqdn: "pve.local"}
	if err := prepareISO(iso, dir, cfg.answerTOML(), cfg.targetDiskConf()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"linux26", "initrd.img", "initrd-merged.img"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Size() == 0 {
			t.Fatalf("%s missing/empty: %v", name, err)
		}
		t.Log(name, fi.Size())
	}
	// 验证合并 initrd 尾部 cpio 归档含 proxmox.iso 条目和 TRAILER
	merged, err := os.ReadFile(filepath.Join(dir, "initrd-merged.img"))
	if err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(filepath.Join(dir, "initrd.img"))
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) <= len(orig) {
		t.Fatalf("合并 initrd 应比原 initrd 大: %d vs %d", len(merged), len(orig))
	}
	archStart := (len(orig) + 511) / 512 * 512
	tail := merged[archStart:]
	if string(tail[:6]) != "070701" {
		t.Fatalf("追加归档不是 newc cpio，头: %q", tail[:16])
	}
	if !containsBytes(tail[:200], []byte("proxmox.iso")) {
		t.Fatal("cpio 归档里找不到 proxmox.iso 条目")
	}
	if !containsBytes(merged[len(merged)-1024:], []byte("TRAILER!!!")) {
		t.Fatal("cpio 归档缺少 TRAILER!!!")
	}
	if (len(merged)-archStart)%512 != 0 {
		t.Fatalf("追加的 cpio 归档未 512 对齐: %d", len(merged)-archStart)
	}
}
