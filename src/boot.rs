//! 安装流程：ISO 准备 -> GRUB -> bcdedit 一次性引导（Go main.go 后半直译）。
//! 临时第一启动只设 bootsequence，displayorder 末尾保留条目，
//! 永久顺序仍是 Windows，安装失败重启自动回 Windows。
use crate::core::download::*;
use crate::core::initrd::*;
use crate::core::*;
use crate::win;
use std::path::{Path, PathBuf};

#[derive(Default, Clone)]
pub struct IsoChoice {
    pub local_path: String,
    pub urls: Vec<String>,
    pub version: String,
    pub iso_name: String,
    pub arch: String, // amd64 / arm64，空按 amd64
    pub custom: bool,
}

fn find_guid(s: &str) -> Option<String> {
    let bytes = s.as_bytes();
    for i in 0..bytes.len().saturating_sub(37) {
        if bytes[i] == b'{' && bytes[i + 37] == b'}' {
            let inner = &s[i + 1..i + 37];
            if inner.chars().all(|c| c.is_ascii_hexdigit() || c == '-') {
                return Some(s[i..i + 38].to_string());
            }
        }
    }
    None
}

pub fn cleanup_old_entries(log: LogFn) {
    let Ok(out) = win::run("bcdedit", &["/enum", "all"]) else { return };
    let mut cur = String::new();
    for line in out.lines() {
        if let Some(g) = find_guid(line) {
            if !line.contains("Install Proxmox VE")
                && (cur.is_empty() || line.to_lowercase().contains("identifier"))
            {
                cur = g;
            }
        }
        if line.contains("Install Proxmox VE") && !cur.is_empty() {
            log(format!("清理旧引导条目: {cur}"));
            let _ = win::run("bcdedit", &["/delete", &cur]);
            cur.clear();
        }
        if line.trim().is_empty() {
            cur.clear();
        }
    }
}

pub fn verify_boot_entry(mgr: &str, id: &str, log: LogFn) -> Result<(), String> {
    let out = win::run("bcdedit", &["/enum", mgr]).unwrap_or_default();
    log(format!("---- bcdedit /enum {mgr} ----"));
    log(out.clone());
    let lower = out.to_lowercase();
    if lower.matches(&id.to_lowercase()).count() < 2 {
        return Err(format!(
            "引导条目验证失败：{id} 未同时出现在 displayorder（末尾）/bootsequence 中，请把上面输出截图反馈"
        ));
    }
    for line in lower.lines() {
        if line.contains("displayorder") {
            if find_guid(line).as_deref() == Some(id.to_lowercase().as_str()) {
                return Err(format!(
                    "引导条目验证失败：{id} 在 displayorder 第一位（永久置顶），应只在 bootsequence 临时第一"
                ));
            }
            break;
        }
    }
    log(format!("引导条目验证通过（bootsequence 临时第一，displayorder 未置顶）: {id}"));
    log("说明：下次重启临时进安装；若直接进了 Windows（个别固件忽略 bootsequence），".into());
    log("重启时进 BIOS 启动菜单手动选 Install Proxmox VE 条目即可，条目已保留。".into());
    Ok(())
}

fn untar(data: &[u8], dst_dir: &Path) -> Result<(), String> {
    let mut off = 0usize;
    while off + 512 <= data.len() {
        let hdr = &data[off..off + 512];
        if hdr.iter().all(|b| *b == 0) {
            break;
        }
        let name = String::from_utf8_lossy(&hdr[..100])
            .trim_end_matches('\0')
            .to_string();
        let size_str = String::from_utf8_lossy(&hdr[124..136]);
        let size = usize::from_str_radix(size_str.trim_matches([' ', '\0']), 8).unwrap_or(0);
        let typeflag = hdr[156];
        let body = &data[off + 512..(off + 512 + size).min(data.len())];
        if typeflag == b'0' || typeflag == 0 {
            if let Some(base) = Path::new(&name).file_name() {
                std::fs::write(dst_dir.join(base), body).map_err(|e| e.to_string())?;
            }
        }
        off += 512 + size.div_ceil(512) * 512;
    }
    Ok(())
}

pub fn install_bios_boot(log: LogFn) -> Result<(), String> {
    std::fs::write(r"C:\g2ldr", zstd_decompress(G2LDR_ZST)?)
        .map_err(|e| format!(r"写 C:\g2ldr 失败: {e}"))?;
    let mod_dir = Path::new(WORK_DIR).join("grub").join("i386-pc");
    std::fs::create_dir_all(&mod_dir).map_err(|e| format!("创建模块目录失败: {e}"))?;
    untar(&zstd_decompress(GRUB_BIOS_MODS_TAR_ZST)?, &mod_dir)
        .map_err(|e| format!("解压 GRUB 模块失败: {e}"))?;
    cleanup_old_entries(log);
    let id = "{7b3f2a10-9c4d-4e52-a1b8-3d6f0c5e92a7}";
    let _ = win::run("bcdedit", &["/delete", id]);
    win::run("bcdedit", &["/create", id, "/d", "Install Proxmox VE", "/application", "bootsector"])
        .map_err(|o| format!("bcdedit 创建 bootsector 引导项失败: {o}"))?;
    win::run("bcdedit", &["/set", id, "device", "partition=C:"])
        .map_err(|o| format!("bcdedit 设置 device 失败: {o}"))?;
    win::run("bcdedit", &["/set", id, "path", r"\g2ldr"])
        .map_err(|o| format!("bcdedit 设置 path 失败: {o}"))?;
    let _ = win::run("bcdedit", &["/displayorder", "{current}", "/addfirst"]);
    win::run("bcdedit", &["/displayorder", id, "/addlast"])
        .map_err(|o| format!("bcdedit 设置 displayorder 失败: {o}"))?;
    win::run("bcdedit", &["/bootsequence", id, "/addfirst"])
        .map_err(|o| format!("bcdedit 设置 bootsequence 失败: {o}"))?;
    verify_boot_entry("{bootmgr}", id, log)
}

pub fn mount_esp() -> String {
    for c in 'A'..='Z' {
        if Path::new(&format!(r"{c}:\EFI\Microsoft\Boot\bootmgfw.efi")).exists() {
            return format!(r"{c}:\");
        }
    }
    for c in ('D'..='Z').rev() {
        let drive = format!("{c}:");
        if Path::new(&format!(r"{drive}\")).exists() {
            continue;
        }
        if win::run("mountvol", &[&drive, "/s"]).is_ok()
            && Path::new(&format!(r"{drive}\EFI")).exists()
        {
            return format!(r"{drive}\");
        }
    }
    String::new()
}

pub fn install_uefi_boot(log: LogFn) -> Result<(), String> {
    let esp = mount_esp();
    if esp.is_empty() {
        return Err("挂载 EFI 分区失败".into());
    }
    let efi_dir = Path::new(&esp).join("EFI").join("pve-install");
    std::fs::create_dir_all(&efi_dir).map_err(|e| format!("创建 EFI 目录失败: {e}"))?;
    std::fs::write(efi_dir.join("grubx64.efi"), zstd_decompress(GRUB_EFI_ZST)?)
        .map_err(|e| format!("写 GRUB EFI 失败: {e}"))?;
    cleanup_old_entries(log);
    let _ = win::run("bcdedit", &["/set", "{fwbootmgr}", "displayorder", "{bootmgr}", "/addfirst"]);
    let out = win::run("bcdedit", &["/copy", "{bootmgr}", "/d", "Install Proxmox VE"])
        .map_err(|o| format!("bcdedit 复制引导项失败: {o}"))?;
    let id = find_guid(&out).ok_or_else(|| format!("解析引导项 ID 失败: {out}"))?;
    let drive = esp.trim_end_matches('\\');
    win::run("bcdedit", &["/set", &id, "device", &format!("partition={drive}")])
        .map_err(|o| format!("bcdedit 设置 device 失败: {o}"))?;
    win::run("bcdedit", &["/set", &id, "path", r"\EFI\pve-install\grubx64.efi"])
        .map_err(|o| format!("bcdedit 设置 path 失败: {o}"))?;
    win::run("bcdedit", &["/set", "{fwbootmgr}", "displayorder", &id, "/addlast"])
        .map_err(|o| format!("bcdedit 设置 displayorder 失败: {o}"))?;
    win::run("bcdedit", &["/set", "{fwbootmgr}", "bootsequence", &id])
        .map_err(|o| format!("bcdedit 设置 bootsequence 失败: {o}"))?;
    verify_boot_entry("{fwbootmgr}", &id, log)
}

const GRUB_CFG: &str = r#"set timeout=10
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
"#;

pub fn run_install(cfg: &Config, uefi: bool, iso: &IsoChoice, log: LogFn) -> Result<(), String> {
    if iso.arch == "arm64" {
        return Err("arm64 ISO 不能装到当前 x86 机器：请用「高级 → 导出自动安装 ISO」导出后刻 U 盘，到 ARM 机器上安装".into());
    }
    std::fs::create_dir_all(WORK_DIR).map_err(|e| format!("创建目录失败: {e}"))?;
    let iso_path = Path::new(WORK_DIR).join(&iso.iso_name);
    if !iso.local_path.is_empty() {
        verify_local_iso(Path::new(&iso.local_path), log);
        let same = std::fs::canonicalize(&iso.local_path)
            .map(|p| p == iso_path)
            .unwrap_or(false);
        if !same {
            log(format!("复制本地 ISO 到 {}", iso_path.display()));
            std::fs::copy(&iso.local_path, &iso_path)
                .map_err(|e| format!("复制本地 ISO 失败: {e}"))?;
        }
    } else {
        ensure_downloaded_iso(&iso.urls, &iso_path, &iso.iso_name, iso.custom, log).map_err(|e| {
            format!("ISO 下载失败（{e}），请检查网络，或手动把 {} 放到 {WORK_DIR}", iso.iso_name)
        })?;
    }
    let v = version_from_name(&iso.iso_name);
    if !v.is_empty() {
        let (known, ok) = check_version(&v);
        if known && !ok {
            return Err(format!("PVE {v} 低于 8.2，不支持官方自动安装，已拦截"));
        }
    }
    if let Ok(sum) = sha256_file(&iso_path) {
        log(format!("ISO SHA256: {sum}"));
    }
    let ram = win::total_ram_gb();
    if ram > 0.0 && ram < 4.0 {
        log(format!("[警告] 物理内存仅 {ram:.1}GB：安装时 ISO 要复制进内存，建议至少 4GB"));
    }
    log(format!("answer 获取方式: {}", cfg.fetch_desc()));
    log("准备安装文件...".into());
    prepare_iso(&iso_path, Path::new(WORK_DIR), cfg, &cfg.target_disk_conf(), log)
        .map_err(|e| format!("准备 ISO 失败: {e}"))?;
    std::fs::write(Path::new(WORK_DIR).join("grub.cfg"), GRUB_CFG)
        .map_err(|e| format!("写 grub.cfg 失败: {e}"))?;
    if uefi {
        install_uefi_boot(log)?;
    } else {
        install_bios_boot(log)?;
    }
    log("准备完成！重启后将临时进入安装（一次性引导，失败自动回 Windows），约 5-15 分钟，期间不要断电。".into());
    log("装完后浏览器访问 https://<机器IP>:8006 ，用户名 root，密码为你设置的密码。".into());
    log("若重启直接进了 Windows，进 BIOS 启动菜单手动选 Install Proxmox VE 条目。".into());
    Ok(())
}

pub fn export_auto_iso(cfg: &Config, iso: &IsoChoice, dst: &Path, log: LogFn) -> Result<(), String> {
    let src: PathBuf = if !iso.local_path.is_empty() {
        verify_local_iso(Path::new(&iso.local_path), log);
        PathBuf::from(&iso.local_path)
    } else {
        let cached = Path::new(WORK_DIR).join(&iso.iso_name);
        let src = if cached.exists() {
            cached
        } else {
            std::env::temp_dir().join(&iso.iso_name)
        };
        ensure_downloaded_iso(&iso.urls, &src, &iso.iso_name, iso.custom, log)
            .map_err(|e| format!("ISO 下载失败（{e}），请检查网络"))?;
        src
    };
    if src == dst {
        return Err("导出位置不能与源 ISO 相同，请换个文件名".into());
    }
    let base = src.file_name().unwrap_or_default().to_string_lossy().to_string();
    let v = version_from_name(&base);
    if !v.is_empty() {
        let (known, ok) = check_version(&v);
        if known && !ok {
            return Err(format!("PVE {v} 低于 8.2，不支持官方自动安装，已拦截"));
        }
    }
    let (_, arch) = validate_pve_iso(&src).map_err(|e| format!("ISO 校验失败: {e}"))?;
    if !arch.is_empty() {
        log(format!("ISO 架构: {}", arch_display(&arch)));
    }
    log(format!("导出自动安装 ISO 到 {}（复制约 1.8GB，请稍候）...", dst.display()));
    inject_files(&src, dst, &cfg.iso_inject_files()).map_err(|e| format!("导出 ISO 失败: {e}"))?;
    if let Ok(sum) = sha256_file(dst) {
        log(format!("导出完成 SHA256: {sum}"));
    }
    log(format!("已导出: {}", dst.display()));
    log(format!("answer 获取方式: {}", cfg.fetch_desc()));
    let d = cfg.first_boot_desc();
    if !d.is_empty() {
        log(d);
    }
    match cfg.fetch_mode_or_default() {
        "http" => log("刻录到 U 盘后从 U 盘启动，10 秒后自动进入无人值守安装，安装器会向 answer 服务端发送 POST 请求获取配置（不跟随重定向，URL 须指向最终地址）。".into()),
        "partition" => log(format!(
            "刻录到 U 盘后从 U 盘启动，10 秒后自动进入无人值守安装；请先把 answer.toml 放到卷标为 {} 的分区根目录。",
            cfg.partition_label_or_default()
        )),
        _ => log("刻录到 U 盘（dd/Rufus DD 模式）后从 U 盘启动，10 秒后自动进入无人值守安装，会清空 answer.toml 里选定的目标硬盘。".into()),
    }
    Ok(())
}
