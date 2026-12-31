#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]
//! windows-to-pve-installer Rust 重构试验版。
//! GUI（gui.rs，egui）只投递 Action，本文件负责接线 core/boot/win。
mod boot;
mod core;
mod gui;
mod win;

use boot::IsoChoice;
use eframe::egui;
use core::*;
use gui::{Action, AnswerFetch, BootMode, FirstBootScript, IsoSource, NetworkMode, ORDERING_VALUES};
use std::path::PathBuf;
use std::sync::mpsc::{channel, Receiver, Sender};

struct Shell {
    app: gui::App,
    disks: Vec<WinDisk>,
    nics: Vec<WinNic>,
    uefi_detected: (bool, bool),
    log_rx: Receiver<String>,
    log_tx: Sender<String>,
    install_job: bool,
}

impl Shell {
    fn new(cc: &eframe::CreationContext<'_>) -> Self {
        let mut app = gui::App::new(cc);
        app.log.clear();
        app.log("警告：会清空目标硬盘全部数据，包括 Windows！请先备份。");
        app.log("官方自动安装需 PVE 8.2 及以上原版 ISO，低版本会被拦截。");
        if !win::is_admin() {
            app.log("[错误] 请右键以管理员身份运行本工具");
        }
        let uefi_detected = win::detect_uefi();
        app.boot_detected_label = if uefi_detected.1 {
            if uefi_detected.0 { "自动检测：UEFI".into() } else { "自动检测：BIOS / Legacy".into() }
        } else { "自动检测".into() };
        if uefi_detected.1 {
            app.log(format!(
                "引导方式自动检测：{}",
                if uefi_detected.0 { "UEFI" } else { "BIOS/Legacy" }
            ));
        }
        let disks = win::enum_disks().unwrap_or_else(|e| {
            app.log(format!("[警告] 枚举硬盘失败: {e}"));
            Vec::new()
        });
        if !disks.is_empty() {
            app.disks = std::iter::once("自动（第一块 SATA/NVMe/SCSI 硬盘）".to_string())
                .chain(disks.iter().map(|d| {
                    format!(
                        "磁盘{} {} {:.0}GB {} {}",
                        d.number,
                        d.friendly_name.trim(),
                        d.size as f64 / 1e9,
                        d.bus_type,
                        d.serial_number.trim()
                    )
                }))
                .collect();
        }
        let nics = win::enum_nics().unwrap_or_else(|e| {
            app.log(format!("[警告] 枚举网卡失败: {e}"));
            Vec::new()
        });
        if !nics.is_empty() {
            app.nics = std::iter::once("自动（第一块有线网卡）".to_string())
                .chain(nics.iter().map(|n| {
                    format!("{} {} MAC:{} {} {}", n.name, n.description, n.mac_address, n.status, n.link_speed).trim_end().to_string()
                }))
                .collect();
        }
        let (log_tx, log_rx) = channel();
        Self { app, disks, nics, uefi_detected, log_rx, log_tx, install_job: false }
    }

    fn build_cfg(&self) -> Result<(Config, IsoChoice, bool), String> {
        let a = &self.app;
        if a.root_password.len() < 8 {
            return Err("root 密码至少 8 位".into());
        }
        if a.root_password != a.root_password_confirm {
            return Err("两次输入的 root 密码不一致".into());
        }
        let hostname = a.hostname.trim();
        if hostname.is_empty() {
            return Err("主机名不能为空".into());
        }
        let fqdn = if hostname.contains('.') {
            hostname.to_string()
        } else {
            format!("{hostname}.local")
        };
        let arch = if a.arch_index == 1 { "arm64" } else { "amd64" };
        let mut cfg = Config {
            password: a.root_password.clone(),
            fqdn,
            static_ip: a.network_mode == NetworkMode::Static,
            cidr: format!("{}/{}", a.static_ip.trim(), a.static_prefix.trim()),
            gateway: a.static_gateway.trim().into(),
            dns: a.static_dns.trim().into(),
            custom_answer: a.saved_answer_toml.clone().unwrap_or_default(),
            fetch_mode: match a.answer_fetch {
                AnswerFetch::EmbeddedIso => "iso".into(),
                AnswerFetch::Http => "http".into(),
                AnswerFetch::Partition => "partition".into(),
            },
            answer_url: a.answer_http_url.trim().into(),
            cert_fp: a.cert_fp.trim().into(),
            partition_label: a.partition_label.trim().into(),
            first_boot_mode: match a.first_boot_script {
                FirstBootScript::None => String::new(),
                FirstBootScript::Embedded => "iso".into(),
                FirstBootScript::Http => "url".into(),
            },
            first_boot_script: a.first_boot_script_text.clone(),
            first_boot_file: a.first_boot_file.clone(),
            first_boot_file_name: a.first_boot_file_name.clone(),
            first_boot_ordering: ORDERING_VALUES[a.first_boot_ordering.min(2)].into(),
            first_boot_url: a.first_boot_script_url.trim().into(),
            iso_arch: arch.into(),
            ..Default::default()
        };
        if a.manual_disk {
            cfg.disk = a.manual_disk_name.trim().into();
        } else if a.selected_disk == 0 {
            apply_disk(&mut cfg, &self.disks, -1);
        } else {
            apply_disk(&mut cfg, &self.disks, a.selected_disk as i32 - 1);
        }
        if a.selected_nic > 0 {
            apply_nic(&mut cfg, &self.nics, a.selected_nic as i32 - 1);
        }
        let versions = pve_versions_for_arch(arch);
        let version = versions[a.pve_version_index.min(versions.len() - 1)];
        let iso = match a.iso_source {
            IsoSource::Local => {
                let p = a.local_iso_path.trim().to_string();
                if p.is_empty() {
                    return Err("请选择本地 ISO 文件".into());
                }
                let (v, detected_arch) = validate_pve_iso(std::path::Path::new(&p))?;
                let (known, ok) = check_version(&v);
                if known && !ok {
                    return Err(format!("PVE {v} 低于 8.2，不支持官方自动安装，已拦截"));
                }
                cfg.iso_arch = if detected_arch.is_empty() { "amd64".into() } else { detected_arch.clone() };
                IsoChoice {
                    iso_name: PathBuf::from(&p)
                        .file_name()
                        .unwrap_or_default()
                        .to_string_lossy()
                        .to_string(),
                    local_path: p,
                    version: v,
                    arch: detected_arch,
                    ..Default::default()
                }
            }
            IsoSource::CustomUrl => {
                let url = a.custom_iso_url.trim().to_string();
                if !url.starts_with("http") {
                    return Err("自定义链接须是 http(s) 地址".into());
                }
                let name = url.rsplit('/').next().unwrap_or("proxmox.iso").to_string();
                IsoChoice {
                    urls: vec![url],
                    iso_name: name,
                    arch: arch.into(),
                    custom: true,
                    ..Default::default()
                }
            }
            IsoSource::Online => {
                let name = iso_name_for(version, arch);
                // 选中源优先，其余源兜底换源
                let mut urls: Vec<String> = Vec::new();
                let order = [a.mirror_index.min(2), 0, 1, 2];
                for i in order {
                    let u = format!("{}{}", DOWNLOAD_SOURCES[i].1, name);
                    if !urls.contains(&u) {
                        urls.push(u);
                    }
                }
                IsoChoice { urls, iso_name: name, version: version.into(), arch: arch.into(), ..Default::default() }
            }
        };
        let uefi = match a.boot_mode {
            BootMode::Uefi => true,
            BootMode::Bios => false,
            BootMode::Auto => self.uefi_detected.0,
        };
        Ok((cfg, iso, uefi))
    }

    /// 按当前表单生成 answer.toml（不校验密码/ISO），供自定义弹窗实时显示。
    fn refresh_generated_answer(&mut self) {
        let a = &self.app;
        let hostname = a.hostname.trim();
        let fqdn = if hostname.contains('.') { hostname.to_string() } else { format!("{}.local", if hostname.is_empty() { "pve" } else { hostname }) };
        let mut cfg = Config {
            password: a.root_password.clone(),
            fqdn,
            static_ip: a.network_mode == NetworkMode::Static,
            cidr: format!("{}/{}", a.static_ip.trim(), a.static_prefix.trim()),
            gateway: a.static_gateway.trim().into(),
            dns: a.static_dns.trim().into(),
            fetch_mode: match a.answer_fetch { AnswerFetch::EmbeddedIso => "iso".into(), AnswerFetch::Http => "http".into(), AnswerFetch::Partition => "partition".into() },
            answer_url: a.answer_http_url.trim().into(),
            cert_fp: a.cert_fp.trim().into(),
            partition_label: a.partition_label.trim().into(),
            first_boot_mode: match a.first_boot_script { FirstBootScript::None => String::new(), FirstBootScript::Embedded => "iso".into(), FirstBootScript::Http => "url".into() },
            first_boot_script: a.first_boot_script_text.clone(),
            first_boot_file: a.first_boot_file.clone(),
            first_boot_file_name: a.first_boot_file_name.clone(),
            first_boot_url: a.first_boot_script_url.trim().into(),
            first_boot_ordering: ORDERING_VALUES[a.first_boot_ordering.min(2)].into(),
            iso_arch: if a.arch_index == 1 { "arm64".into() } else { "amd64".into() },
            ..Default::default()
        };
        if a.manual_disk { cfg.disk = a.manual_disk_name.trim().into(); }
        else if a.selected_disk == 0 { apply_disk(&mut cfg, &self.disks, -1); }
        else { apply_disk(&mut cfg, &self.disks, a.selected_disk as i32 - 1); }
        if a.selected_nic > 0 { apply_nic(&mut cfg, &self.nics, a.selected_nic as i32 - 1); }
        self.app.generated_answer = cfg.answer_toml();
    }

    fn spawn_job<F>(&mut self, ctx: &egui::Context, f: F)
    where
        F: FnOnce(&mut dyn FnMut(String)) -> Result<(), String> + Send + 'static,
    {
        self.app.busy = true;
        let tx = self.log_tx.clone();
        let ctx = ctx.clone();
        std::thread::spawn(move || {
            let tx2 = tx.clone();
            let mut log = move |s: String| {
                let _ = tx2.send(s);
                ctx.request_repaint();
            };
            let ok = match f(&mut log) {
                Ok(()) => true,
                Err(e) => {
                    let _ = tx.send(format!("[错误] {e}"));
                    false
                }
            };
            let _ = tx.send(if ok { "\u{1}DONE_OK".into() } else { "\u{1}DONE".into() });
        });
    }

    fn handle(&mut self, ctx: &egui::Context, action: Action) {
        match action {
            Action::BrowseLocalIso => {
                if let Some(p) = rfd::FileDialog::new()
                    .add_filter("ISO 镜像", &["iso"])
                    .pick_file()
                {
                    self.app.local_iso_path = p.display().to_string();
                    match validate_pve_iso(&p) {
                        Ok((v, arch)) => self
                            .app
                            .log(format!("本地 ISO: {}（版本 {v}，架构 {}）", p.display(), arch_display(&arch))),
                        Err(e) => self.app.log(format!("[错误] {e}")),
                    }
                }
            }
            Action::BrowseFirstBootFile => {
                if let Some(p) = rfd::FileDialog::new().pick_file() {
                    match std::fs::read(&p) {
                        Ok(data) => {
                            let arch = if self.app.arch_index == 1 { "arm64" } else { "amd64" };
                            let (kind, script, err, warn) = classify_first_boot_file(&data, arch);
                            if !err.is_empty() {
                                self.app.log(format!("[错误] {err}"));
                            } else if kind == "binary" {
                                let size_kib = data.len() as f64 / 1024.0;
                                self.app.first_boot_file = data;
                                self.app.first_boot_file_name = p.file_name().unwrap_or_default().to_string_lossy().to_string();
                                self.app.first_boot_warn = warn.clone();
                                self.app.first_boot_file_info = format!(
                                    "已选二进制 {}（{} ELF，{:.0} KiB），注入后首次开机自动运行。{}",
                                    self.app.first_boot_file_name,
                                    arch_display(arch),
                                    size_kib,
                                    if warn.is_empty() { String::new() } else { format!("警告：{warn}。") }
                                );
                                self.app.log(format!("首次开机文件已选择：{}", self.app.first_boot_file_name));
                            } else {
                                let size_kib = data.len() as f64 / 1024.0;
                                self.app.first_boot_file.clear();
                                self.app.first_boot_file_name = p.file_name().unwrap_or_default().to_string_lossy().to_string();
                                self.app.first_boot_script_text = script;
                                self.app.first_boot_warn = warn;
                                self.app.first_boot_file_info = format!(
                                    "已读入脚本 {}（{:.0} KiB），可在下面编辑。",
                                    self.app.first_boot_file_name, size_kib
                                );
                                self.app.log(format!("首次开机文件已选择：{}", self.app.first_boot_file_name));
                            }
                        }
                        Err(e) => self.app.log(format!("[错误] 读取文件失败: {e}")),
                    }
                }
            }
            Action::ExportAnswer => match self.build_cfg() {
                Ok((cfg, _, _)) => {
                    let text = cfg.answer_toml();
                    let err = validate_answer_toml(&text);
                    if !err.is_empty() {
                        self.app.log(format!("[错误] answer.toml 校验失败: {err}"));
                    } else if let Some(dst) = rfd::FileDialog::new()
                        .add_filter("TOML 配置", &["toml"])
                        .set_file_name("answer.toml")
                        .save_file()
                    {
                        match std::fs::write(&dst, &text) {
                            Ok(()) => self.app.log(format!("已导出 {}（含 root 密码明文，注意保管）", dst.display())),
                            Err(e) => self.app.log(format!("[错误] 导出失败: {e}")),
                        }
                    }
                }
                Err(e) => self.app.log(format!("[错误] {e}")),
            },
            Action::CheckUpdate => {
                self.app.update_msg = "正在检查更新…".into();
                self.app.log("正在检查更新...");
                self.spawn_job(ctx, |log| {
                    let (tag, url) = check_latest_version()?;
                    if is_newer_version(&tag, VERSION) {
                        log(format!("发现新版本 {tag}，下载页: {url}"));
                    } else {
                        log(format!("已是最新版本（{}，最新 {tag}）", display_version(VERSION)));
                    }
                    Ok(())
                });
            }
            Action::RebootNow => {
                self.app.log("正在重启...");
                let _ = win::run("shutdown", &["/r", "/t", "0"]);
            }
            Action::StartInstall => match self.build_cfg() {
                Ok((cfg, iso, uefi)) => {
                    self.app.log(format!(
                        "开始制作：{}，{}，{}",
                        iso.iso_name,
                        if uefi { "UEFI" } else { "BIOS" },
                        cfg.fetch_desc()
                    ));
                    self.install_job = true;
                    self.spawn_job(ctx, move |log| boot::run_install(&cfg, uefi, &iso, log));
                }
                Err(e) => self.app.log(format!("[错误] {e}")),
            },
            Action::ExportIso => match self.build_cfg() {
                Ok((cfg, iso, _)) => {
                    let default_name = format!(
                        "{}-auto.iso",
                        iso.iso_name.trim_end_matches(".iso")
                    );
                    if let Some(dst) = rfd::FileDialog::new()
                        .add_filter("ISO 镜像", &["iso"])
                        .set_file_name(&default_name)
                        .save_file()
                    {
                        self.spawn_job(ctx, move |log| boot::export_auto_iso(&cfg, &iso, &dst, log));
                    }
                }
                Err(e) => self.app.log(format!("[错误] {e}")),
            },
        }
    }
}

impl eframe::App for Shell {
    fn logic(&mut self, ctx: &egui::Context, _frame: &mut eframe::Frame) {
        self.refresh_generated_answer();
        while let Ok(msg) = self.log_rx.try_recv() {
            if msg == "\u{1}DONE_OK" || msg == "\u{1}DONE" {
                if msg == "\u{1}DONE_OK" && self.install_job {
                    self.app.prepared = true;
                }
                self.install_job = false;
                self.app.busy = false;
            } else {
                self.app.log(msg);
            }
        }
        if let Some(action) = self.app.pending_action.take() {
            self.handle(ctx, action);
        }
    }

    fn ui(&mut self, ui: &mut egui::Ui, frame: &mut eframe::Frame) {
        self.app.ui(ui, frame);
    }
}

fn main() -> eframe::Result {
    // 窗口自适应工作区：够大完整显示 760x948，小屏贴合工作区（内容滚动）
    let (wa_x, wa_y, wa_w, wa_h) = win::work_area();
    let w = 760.0f32.min(wa_w);
    let h = 948.0f32.min(wa_h);
    let opts = eframe::NativeOptions {
        viewport: egui::ViewportBuilder::default()
            .with_title("Proxmox VE 一键安装")
            .with_inner_size([w, h])
            .with_position([wa_x + (wa_w - w) / 2.0, wa_y + (wa_h - h) / 2.0])
            .with_min_inner_size([640.0f32.min(wa_w), 600.0f32.min(wa_h)])
            .with_resizable(true)
            .with_decorations(false)
            .with_icon(gui::app_icon()),
        ..Default::default()
    };
    eframe::run_native(
        "Proxmox VE 一键安装",
        opts,
        Box::new(|cc| Ok(Box::new(Shell::new(cc)))),
    )
}
