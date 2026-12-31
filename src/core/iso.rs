//! ISO9660 最小解析 + 根目录文件注入（Go iso.go/inject.go 直译）。
use super::config::Config;
use super::version::{arch_from_name, version_from_name};
use std::collections::BTreeMap;
use std::fs::File;
use std::io::{Read, Seek, SeekFrom, Write};
use std::path::Path;

pub const SECTOR_SIZE: u64 = 2048;

#[derive(Clone)]
pub struct DirEntry {
    pub name: String,
    pub extent: u32,
    pub size: u32,
    pub is_dir: bool,
}

fn read_at(f: &mut File, off: u64, size: usize) -> std::io::Result<Vec<u8>> {
    let mut buf = vec![0u8; size];
    f.seek(SeekFrom::Start(off))?;
    f.read_exact(&mut buf)?;
    Ok(buf)
}

fn parse_dir(f: &mut File, lba: u32, size: u32) -> Result<Vec<DirEntry>, String> {
    let data = read_at(f, lba as u64 * SECTOR_SIZE, size as usize).map_err(|e| e.to_string())?;
    let mut entries = Vec::new();
    let mut off = 0usize;
    while off < data.len() {
        let rec_len = data[off] as usize;
        if rec_len == 0 {
            off = (off / SECTOR_SIZE as usize + 1) * SECTOR_SIZE as usize;
            continue;
        }
        let rec = &data[off..off + rec_len];
        let name_len = rec[32] as usize;
        let mut name = String::from_utf8_lossy(&rec[33..33 + name_len]).to_string();
        if let Some(i) = name.find(';') {
            name.truncate(i);
        }
        let name = name.trim_end_matches('.').to_string();
        entries.push(DirEntry {
            name,
            extent: u32::from_le_bytes(rec[2..6].try_into().unwrap()),
            size: u32::from_le_bytes(rec[10..14].try_into().unwrap()),
            is_dir: rec[25] & 2 != 0,
        });
        off += rec_len;
    }
    Ok(entries)
}

pub fn find_file(f: &mut File, path: &str) -> Result<DirEntry, String> {
    let pvd = read_at(f, 16 * SECTOR_SIZE, SECTOR_SIZE as usize).map_err(|e| e.to_string())?;
    if &pvd[1..6] != b"CD001" {
        return Err("不是 ISO9660 镜像".into());
    }
    let root = &pvd[156..190];
    let (mut lba, mut size) = (
        u32::from_le_bytes(root[2..6].try_into().unwrap()),
        u32::from_le_bytes(root[10..14].try_into().unwrap()),
    );
    let parts: Vec<&str> = path.trim_matches('/').split('/').collect();
    let mut cur = None;
    for (i, part) in parts.iter().enumerate() {
        let entries = parse_dir(f, lba, size)?;
        match entries.iter().find(|e| e.name.eq_ignore_ascii_case(part)) {
            Some(e) => {
                cur = Some(e.clone());
                lba = e.extent;
                size = e.size;
            }
            None => {
                return Err(format!(
                    "ISO 内找不到 {path}（在 {} 处中断）",
                    parts[..=i].join("/")
                ))
            }
        }
    }
    cur.ok_or_else(|| "空路径".into())
}

fn extract(f: &mut File, e: &DirEntry, dst: &Path) -> Result<(), String> {
    let mut out = File::create(dst).map_err(|e| e.to_string())?;
    f.seek(SeekFrom::Start(e.extent as u64 * SECTOR_SIZE)).map_err(|e| e.to_string())?;
    std::io::copy(&mut f.take(e.size as u64), &mut out).map_err(|e| e.to_string())?;
    Ok(())
}

/// 把文件作为根目录文件注入 ISO 副本（带 Rock Ridge NM 长文件名）。
/// 注意目录记录不跨扇区、扇区末尾零填充后还有记录，必须找到最后
/// 一条记录末尾再追加（Go 版 2026-12-30 QEMU 实测教训）。
pub fn inject_files(src: &Path, dst: &Path, files: &BTreeMap<String, Vec<u8>>) -> Result<(), String> {
    let mut input = File::open(src).map_err(|e| e.to_string())?;
    let mut out = std::fs::OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(true)
        .open(dst)
        .map_err(|e| e.to_string())?;
    std::io::copy(&mut input, &mut out).map_err(|e| e.to_string())?;
    let size = out.metadata().map_err(|e| e.to_string())?.len();
    let mut pos = size.div_ceil(SECTOR_SIZE) * SECTOR_SIZE;
    out.set_len(pos).map_err(|e| e.to_string())?;

    struct Placed {
        name: String,
        lba: u32,
        size: usize,
    }
    let mut placed = Vec::new();
    for (name, content) in files {
        out.seek(SeekFrom::Start(pos)).map_err(|e| e.to_string())?;
        out.write_all(content).map_err(|e| e.to_string())?;
        placed.push(Placed { name: name.clone(), lba: (pos / SECTOR_SIZE) as u32, size: content.len() });
        pos += (content.len() as u64).div_ceil(SECTOR_SIZE) * SECTOR_SIZE;
    }
    out.set_len(pos).map_err(|e| e.to_string())?;

    let pvd = read_at(&mut out, 16 * SECTOR_SIZE, SECTOR_SIZE as usize).map_err(|e| e.to_string())?;
    let root = &pvd[156..190];
    let root_lba = u32::from_le_bytes(root[2..6].try_into().unwrap());
    let root_size = u32::from_le_bytes(root[10..14].try_into().unwrap());
    let dir_data = read_at(&mut out, root_lba as u64 * SECTOR_SIZE, root_size as usize)
        .map_err(|e| e.to_string())?;
    let mut off = 0usize;
    let mut last_end = 0usize;
    while off < dir_data.len() {
        let l = dir_data[off] as usize;
        if l == 0 {
            off = (off / SECTOR_SIZE as usize + 1) * SECTOR_SIZE as usize;
            continue;
        }
        off += l;
        last_end = off;
    }
    off = last_end;

    let rr_names = [
        ("ANSWER.TOML;1", "answer.toml"),
        ("AUTO_INS.TOM;1", "auto-installer-mode.toml"),
        ("PROXMOX_FB;1", "proxmox-first-boot"),
    ];
    for pf in &placed {
        let rr = rr_names.iter().find(|(k, _)| *k == pf.name).map(|(_, v)| *v).unwrap_or("");
        let nm_len = 5 + rr.len();
        let mut rec_len = 33 + pf.name.len();
        if rec_len % 2 == 1 {
            rec_len += 1;
        }
        rec_len += nm_len;
        if rec_len % 2 == 1 {
            rec_len += 1;
        }
        if off % SECTOR_SIZE as usize + rec_len > SECTOR_SIZE as usize {
            off = (off / SECTOR_SIZE as usize + 1) * SECTOR_SIZE as usize;
        }
        if off + rec_len > dir_data.len() {
            return Err(format!("ISO 根目录无空闲，无法注入 {}", pf.name));
        }
        let mut rec = vec![0u8; rec_len];
        rec[0] = rec_len as u8;
        rec[2..6].copy_from_slice(&pf.lba.to_le_bytes());
        rec[6..10].copy_from_slice(&pf.lba.to_be_bytes());
        rec[10..14].copy_from_slice(&(pf.size as u32).to_le_bytes());
        rec[14..18].copy_from_slice(&(pf.size as u32).to_be_bytes());
        rec[18] = 126;
        rec[19] = 1;
        rec[20] = 1;
        rec[28..30].copy_from_slice(&1u16.to_le_bytes());
        rec[30..32].copy_from_slice(&1u16.to_be_bytes());
        rec[32] = pf.name.len() as u8;
        rec[33..33 + pf.name.len()].copy_from_slice(pf.name.as_bytes());
        let mut su = 33 + pf.name.len();
        if su % 2 == 1 {
            su += 1;
        }
        rec[su] = b'N';
        rec[su + 1] = b'M';
        rec[su + 2] = nm_len as u8;
        rec[su + 3] = 1;
        rec[su + 5..su + 5 + rr.len()].copy_from_slice(rr.as_bytes());
        out.seek(SeekFrom::Start(root_lba as u64 * SECTOR_SIZE + off as u64))
            .map_err(|e| e.to_string())?;
        out.write_all(&rec).map_err(|e| e.to_string())?;
        off += rec_len;
    }
    let vol_sectors = (pos / SECTOR_SIZE) as u32;
    out.seek(SeekFrom::Start(16 * SECTOR_SIZE + 80)).map_err(|e| e.to_string())?;
    out.write_all(&vol_sectors.to_le_bytes()).map_err(|e| e.to_string())?;
    out.seek(SeekFrom::Start(16 * SECTOR_SIZE + 84)).map_err(|e| e.to_string())?;
    out.write_all(&vol_sectors.to_be_bytes()).map_err(|e| e.to_string())?;
    Ok(())
}

/// 提取内核/initrd，生成带注入文件的 proxmox.iso 和小 initrd。
pub fn prepare_iso(
    iso_path: &Path,
    work_dir: &Path,
    cfg: &Config,
    target_conf: &str,
    log: super::LogFn,
) -> Result<(), String> {
    let mut f = File::open(iso_path).map_err(|e| e.to_string())?;
    for (iso, local) in [("/boot/linux26", "linux26"), ("/boot/initrd.img", "initrd.img")] {
        let e = find_file(&mut f, iso)
            .or_else(|_| find_file(&mut f, &iso.to_uppercase()))?;
        extract(&mut f, &e, &work_dir.join(local))?;
        log(format!("已提取 {iso}"));
    }
    let dst = work_dir.join("proxmox.iso");
    inject_files(iso_path, &dst, &cfg.iso_inject_files())?;
    log(format!(
        "已生成 proxmox.iso（{}，留在硬盘，重启后由小 initrd 扫描加载）",
        cfg.fetch_desc()
    ));
    super::initrd::make_small_initrd(
        &work_dir.join("initrd.img"),
        &work_dir.join("initrd-small.img"),
        target_conf,
        log,
    )
    .map_err(|e| format!("生成小 initrd 失败: {e}"))
}

/// 校验本地文件是 PVE ISO，返回 (version, arch)。
pub fn validate_pve_iso(path: &Path) -> Result<(String, String), String> {
    let mut f = File::open(path).map_err(|e| e.to_string())?;
    let mut kernel = None;
    for p in ["/boot/linux26", "/boot/initrd.img"] {
        let e = find_file(&mut f, p)
            .or_else(|_| find_file(&mut f, &p.to_uppercase()))
            .map_err(|e| format!("不是 PVE ISO：{e}"))?;
        if p == "/boot/linux26" {
            kernel = Some(e);
        }
    }
    let base = path.file_name().unwrap_or_default().to_string_lossy().to_string();
    let mut version = version_from_name(&base);
    if version.is_empty() {
        version = "未知版本".into();
    }
    let mut arch = arch_from_name(&base).to_string();
    if arch.is_empty() {
        if let Some(k) = &kernel {
            let n = (k.size as usize).min(1024);
            if let Ok(head) = read_at(&mut f, k.extent as u64 * SECTOR_SIZE, n) {
                if head.len() >= 60 && &head[56..60] == b"ARM\x64" {
                    arch = "arm64".into();
                } else if head.len() >= 0x206 && &head[0x202..0x206] == b"HdrS" {
                    arch = "amd64".into();
                }
            }
        }
    }
    if arch.is_empty() {
        if find_file(&mut f, "/efi/boot/bootaa64.efi").is_ok() {
            arch = "arm64".into();
        } else if find_file(&mut f, "/efi/boot/bootx64.efi").is_ok() {
            arch = "amd64".into();
        }
    }
    Ok((version, arch))
}
