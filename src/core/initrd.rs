//! 小 initrd：原 initrd + 追加 cpio（/init.orig、/pve-target.conf、
//! /init 脚本覆盖）。不用 rdinit 内核参数（会被带进已安装系统）。
use std::fs::File;
use std::io::{Read, Write};
use std::path::Path;

pub const PVE_INIT_SCRIPT: &str = include_str!("../../assets/pve-init.sh");

fn write_pad(w: &mut dyn Write, written: u64, align: u64) -> std::io::Result<u64> {
    let pad = (align - written % align) % align;
    if pad > 0 {
        w.write_all(&vec![0u8; pad as usize])?;
    }
    Ok(pad)
}

fn write_newc_header(w: &mut dyn Write, name: &str, mode: u32, size: u64) -> std::io::Result<u64> {
    let name_size = name.len() + 1;
    let hdr = format!(
        "070701{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}{:08x}",
        0, mode, 0, 0, 1, 0, size, 0, 0, 0, 0, name_size, 0
    );
    w.write_all(hdr.as_bytes())?;
    w.write_all(name.as_bytes())?;
    w.write_all(b"\0")?;
    let written = (hdr.len() + name_size) as u64;
    Ok(written + write_pad(w, written, 4)?)
}

fn append_cpio_file(out: &mut dyn Write, name: &str, content: &[u8]) -> std::io::Result<u64> {
    let mut written = write_newc_header(out, name, 0o100755, content.len() as u64)?;
    out.write_all(content)?;
    written += content.len() as u64;
    written += write_pad(out, written, 4)?;
    Ok(written)
}

/// 从原 initrd（zstd/gzip newc cpio）提取 /init。
pub fn extract_orig_init(initrd_path: &Path) -> Result<Vec<u8>, String> {
    let mut f = File::open(initrd_path).map_err(|e| e.to_string())?;
    let mut magic = [0u8; 4];
    f.read_exact(&mut magic).map_err(|e| e.to_string())?;
    // 回到开头交给解压器
    use std::io::{Seek, SeekFrom};
    f.seek(SeekFrom::Start(0)).map_err(|e| e.to_string())?;
    let mut r: Box<dyn Read> = if magic == [0x28, 0xb5, 0x2f, 0xfd] {
        Box::new(
            ruzstd::decoding::StreamingDecoder::new(f)
                .map_err(|e| format!("zstd 解压失败: {e}"))?,
        )
    } else if magic[0] == 0x1f && magic[1] == 0x8b {
        Box::new(flate2::read::GzDecoder::new(f))
    } else {
        return Err(format!("不支持的 initrd 压缩格式 magic={magic:02x?}（仅 zstd/gzip）"));
    };
    loop {
        let mut hdr = [0u8; 110];
        r.read_exact(&mut hdr).map_err(|e| format!("initrd cpio 解析失败: {e}"))?;
        if &hdr[..6] != b"070701" && &hdr[..6] != b"070702" {
            return Err(format!("initrd 不是 newc cpio（magic {}）", String::from_utf8_lossy(&hdr[..6])));
        }
        let field = |off: usize| -> u64 {
            u64::from_str_radix(&String::from_utf8_lossy(&hdr[off..off + 8]), 16).unwrap_or(0)
        };
        let (size, name_size) = (field(54), field(94));
        let mut name_buf = vec![0u8; name_size as usize];
        r.read_exact(&mut name_buf).map_err(|e| e.to_string())?;
        let name = String::from_utf8_lossy(&name_buf).trim_end_matches('\0').to_string();
        let pad = (4 - (110 + name_size) % 4) % 4;
        if pad > 0 {
            std::io::copy(&mut r.by_ref().take(pad), &mut std::io::sink()).map_err(|e| e.to_string())?;
        }
        if name == "TRAILER!!!" {
            break;
        }
        if name == "init" || name == "./init" {
            let mut content = vec![0u8; size as usize];
            r.read_exact(&mut content).map_err(|e| e.to_string())?;
            if content.is_empty() {
                return Err("原版 /init 为空（硬链接？），无法替换".into());
            }
            return Ok(content);
        }
        let skip = size + (4 - size % 4) % 4;
        std::io::copy(&mut r.by_ref().take(skip), &mut std::io::sink()).map_err(|e| e.to_string())?;
    }
    Err("initrd 里没找到 /init".into())
}

pub fn make_small_initrd(
    initrd_path: &Path,
    dst_path: &Path,
    target_conf: &str,
    log: super::LogFn,
) -> Result<(), String> {
    let orig_init = extract_orig_init(initrd_path).map_err(|e| format!("提取原版 /init 失败: {e}"))?;
    let mut out = File::create(dst_path).map_err(|e| e.to_string())?;
    let mut initrd = File::open(initrd_path).map_err(|e| e.to_string())?;
    let orig_size = std::io::copy(&mut initrd, &mut out).map_err(|e| e.to_string())?;
    write_pad(&mut out, orig_size, 512).map_err(|e| e.to_string())?;
    let mut written = 0u64;
    for (name, content) in [
        ("init.orig", orig_init.as_slice()),
        ("pve-target.conf", target_conf.as_bytes()),
        ("init", PVE_INIT_SCRIPT.as_bytes()),
    ] {
        written += append_cpio_file(&mut out, name, content).map_err(|e| e.to_string())?;
    }
    written += write_newc_header(&mut out, "TRAILER!!!", 0, 0).map_err(|e| e.to_string())?;
    write_pad(&mut out, written, 512).map_err(|e| e.to_string())?;
    out.flush().map_err(|e| e.to_string())?;
    if let Ok(fi) = std::fs::metadata(dst_path) {
        log(format!(
            "已生成小 initrd：initrd-small.img（{:.0} MB，无 rdinit 参数）",
            fi.len() as f64 / 1e6
        ));
    }
    Ok(())
}

/// 解压内嵌 zstd 资源（GRUB）。
pub fn zstd_decompress(data: &[u8]) -> Result<Vec<u8>, String> {
    let mut dec = ruzstd::decoding::StreamingDecoder::new(data)
        .map_err(|e| format!("解压内嵌资源失败: {e}"))?;
    let mut out = Vec::new();
    dec.read_to_end(&mut out).map_err(|e| format!("解压内嵌资源失败: {e}"))?;
    Ok(out)
}

pub const GRUB_EFI_ZST: &[u8] = include_bytes!("../../assets/grubx64.efi.zst");
pub const G2LDR_ZST: &[u8] = include_bytes!("../../assets/g2ldr.zst");
pub const GRUB_BIOS_MODS_TAR_ZST: &[u8] = include_bytes!("../../assets/grub-bios-mods.tar.zst");

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn embedded_grub_decompresses() {
        let efi = zstd_decompress(GRUB_EFI_ZST).unwrap();
        assert_eq!(&efi[..2], b"MZ"); // EFI 是 PE
        assert!(zstd_decompress(G2LDR_ZST).unwrap().len() < 64 * 1024);
        assert!(zstd_decompress(GRUB_BIOS_MODS_TAR_ZST).unwrap().len() > 100_000);
    }
}
