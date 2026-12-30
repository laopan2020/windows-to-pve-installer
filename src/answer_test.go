package main

import "testing"

func TestValidateAnswerTOML(t *testing.T) {
	cfg := &config{password: "testpassword123", fqdn: "pve.local"}
	if msg := validateAnswerTOML(cfg.answerTOML()); msg != "" {
		t.Fatalf("generated answer should validate: %s", msg)
	}
	if msg := validateAnswerTOML("[global]\nfqdn = \"pve.local\"\n"); msg == "" {
		t.Fatal("incomplete answer should fail")
	}
	if msg := validateAnswerTOML(cfg.answerTOML() + "\nbadline\n"); msg == "" {
		t.Fatal("bad line should fail")
	}
}

func TestCustomAnswerOverrides(t *testing.T) {
	cfg := &config{password: "x", fqdn: "pve.local", customAnswer: "[global]\n"}
	if cfg.answerTOML() != "[global]\n" {
		t.Fatal("custom answer should override generated")
	}
}

func TestAutoInstallerModeTOML(t *testing.T) {
	iso := &config{}
	want := "mode = \"iso\"\npartition_label = \"proxmox-ais\"\n\n[http]\n"
	if got := iso.autoInstallerModeTOML(); got != want {
		t.Fatalf("iso mode toml:\n%q\nwant:\n%q", got, want)
	}
	if _, ok := iso.isoInjectFiles()["ANSWER.TOML;1"]; !ok {
		t.Fatal("iso mode should inject answer.toml")
	}
	httpCfg := &config{fetchMode: "http", answerURL: "http://192.168.1.10:8080/answer"}
	want = "mode = \"http\"\npartition_label = \"proxmox-ais\"\n\n[http]\nurl = \"http://192.168.1.10:8080/answer\"\n"
	if got := httpCfg.autoInstallerModeTOML(); got != want {
		t.Fatalf("http mode toml:\n%q\nwant:\n%q", got, want)
	}
	if _, ok := httpCfg.isoInjectFiles()["ANSWER.TOML;1"]; ok {
		t.Fatal("http mode must not inject answer.toml")
	}
	httpsCfg := &config{fetchMode: "http", answerURL: "https://10.0.0.100/answer", certFP: "AA:BB"}
	if got := httpsCfg.autoInstallerModeTOML(); !containsStr(got, "cert_fingerprint = \"AA:BB\"") {
		t.Fatalf("https mode should carry cert_fingerprint: %q", got)
	}
	part := &config{fetchMode: "partition", partitionLabel: "MYLABEL"}
	want = "mode = \"partition\"\npartition_label = \"MYLABEL\"\n\n[http]\n"
	if got := part.autoInstallerModeTOML(); got != want {
		t.Fatalf("partition mode toml:\n%q\nwant:\n%q", got, want)
	}
	if _, ok := part.isoInjectFiles()["ANSWER.TOML;1"]; ok {
		t.Fatal("partition mode must not inject answer.toml")
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
