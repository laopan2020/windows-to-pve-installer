package main

import "testing"

func TestParseSHA256SUMS(t *testing.T) {
	content := "abc123  proxmox-ve_9.3-1-arm64.iso\n" +
		"CC4FC97B9AC3A5712AD5B665195753571923A18E11F5C2EBB113FDC29A50BD36  proxmox-ve_9.3-1.iso\n" +
		"deadbeef *proxmox-ve_8.4-1.iso\n"
	if got := parseSHA256SUMS(content, "proxmox-ve_9.3-1.iso"); got != "cc4fc97b9ac3a5712ad5b665195753571923a18e11f5c2ebb113fdc29a50bd36" {
		t.Fatalf("parse = %q", got)
	}
	if got := parseSHA256SUMS(content, "proxmox-ve_9.2-1.iso"); got != "" {
		t.Fatalf("missing should be empty, got %q", got)
	}
}

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.1.0", "v1.0.0", true},
		{"v1.0.0", "v1.0.0", false},
		{"v1.0.1", "1.0.0", true},
		{"v2.0.0", "v1.9.9", true},
		{"v1.0.0", "v1.1.0", false},
		{"v1.1.0", "dev", false},
		{"", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := isNewerVersion(c.latest, c.current); got != c.want {
			t.Errorf("isNewerVersion(%q,%q)=%v want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestDisplayVersion(t *testing.T) {
	old := version
	defer func() { version = old }()
	version = "dev"
	if displayVersion() != "dev" {
		t.Fatal(displayVersion())
	}
	version = "1.1.0"
	if displayVersion() != "v1.1.0" {
		t.Fatal(displayVersion())
	}
	version = "v1.1.0"
	if displayVersion() != "v1.1.0" {
		t.Fatal(displayVersion())
	}
}
