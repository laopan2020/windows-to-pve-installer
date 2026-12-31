use sha2::{Digest, Sha256};
use std::io::{Read, Write};
use std::path::Path;
use std::time::{Duration, Instant};

pub fn download(url: &str, dst: &Path, log: super::LogFn) -> Result<(), String> {
    let agent: ureq::Agent = super::http_agent()
        .timeout_connect(Some(Duration::from_secs(30)))
        .build()
        .into();
    let mut resp = agent.get(url).call().map_err(|e| e.to_string())?;
    if resp.status().as_u16() != 200 {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    let total: u64 = resp
        .headers()
        .get("content-length")
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.parse().ok())
        .unwrap_or(0);
    let mut f = std::fs::File::create(dst).map_err(|e| e.to_string())?;
    let mut reader = resp.body_mut().as_reader();
    let mut buf = vec![0u8; 1 << 20];
    let mut done: u64 = 0;
    let mut last = Instant::now();
    loop {
        let n = reader.read(&mut buf).map_err(|e| e.to_string())?;
        if n == 0 {
            break;
        }
        f.write_all(&buf[..n]).map_err(|e| e.to_string())?;
        done += n as u64;
        if last.elapsed() > Duration::from_secs(1) && total > 0 {
            log(format!(
                "下载中 {:.1}% ({:.0}/{:.0} MB)",
                done as f64 * 100.0 / total as f64,
                done as f64 / 1e6,
                total as f64 / 1e6
            ));
            last = Instant::now();
        }
    }
    log(format!("下载完成 {:.0} MB", done as f64 / 1e6));
    Ok(())
}

pub fn sha256_file(path: &Path) -> Result<String, String> {
    let mut f = std::fs::File::open(path).map_err(|e| e.to_string())?;
    let mut h = Sha256::new();
    let mut buf = vec![0u8; 1 << 20];
    loop {
        let n = f.read(&mut buf).map_err(|e| e.to_string())?;
        if n == 0 { break; }
        h.update(&buf[..n]);
    }
    Ok(h.finalize().iter().map(|b| format!("{b:02x}")).collect())
}

pub const OFFICIAL_SHA256SUMS: &str = "https://download.proxmox.com/iso/SHA256SUMS";

pub fn parse_sha256sums(content: &str, iso_name: &str) -> String {
    for line in content.lines() {
        let fields: Vec<&str> = line.split_whitespace().collect();
        if fields.len() >= 2
            && fields[1].trim_start_matches('*') == iso_name
            && fields[0].len() == 64
        {
            return fields[0].to_lowercase();
        }
    }
    String::new()
}

pub fn official_iso_checksum(iso_name: &str) -> Result<String, String> {
    let agent: ureq::Agent = super::http_agent()
        .timeout_global(Some(Duration::from_secs(30)))
        .build()
        .into();
    let mut resp = agent.get(OFFICIAL_SHA256SUMS).call().map_err(|e| e.to_string())?;
    if resp.status().as_u16() != 200 {
        return Err(format!("HTTP {}", resp.status().as_u16()));
    }
    let body = resp
        .body_mut()
        .with_config()
        .limit(1 << 20)
        .read_to_string()
        .map_err(|e| e.to_string())?;
    let sum = parse_sha256sums(&body, iso_name);
    if sum.is_empty() {
        return Err(format!("官方 SHA256SUMS 里没有 {iso_name}"));
    }
    Ok(sum)
}

/// 返回 (checked, ok)：checked=false 表示没法校验，调用方按通过处理。
pub fn verify_downloaded_iso(
    path: &Path,
    iso_name: &str,
    custom: bool,
    log: super::LogFn,
) -> (bool, bool) {
    if custom {
        log("自定义下载链接无官方校验，跳过 SHA256 校验".into());
        return (false, true);
    }
    let expected = match official_iso_checksum(iso_name) {
        Ok(v) => v,
        Err(e) => {
            log(format!("[警告] 获取官方 SHA256SUMS 失败（{e}），跳过校验"));
            return (false, true);
        }
    };
    let actual = match sha256_file(path) {
        Ok(v) => v,
        Err(e) => {
            log(format!("[警告] 计算 ISO SHA256 失败（{e}），跳过校验"));
            return (false, true);
        }
    };
    if actual.eq_ignore_ascii_case(&expected) {
        log(format!("ISO SHA256 校验通过（官方）: {actual}"));
        (true, true)
    } else {
        log(format!("[错误] ISO SHA256 校验不符！官方 {expected}，实际 {actual}"));
        (true, false)
    }
}

pub fn verify_local_iso(path: &Path, log: super::LogFn) {
    let name = path.file_name().unwrap_or_default().to_string_lossy().to_string();
    if super::version::version_from_name(&name).is_empty() {
        log("本地 ISO 文件名无法识别版本，跳过官方 SHA256 校验".into());
        return;
    }
    let expected = match official_iso_checksum(&name) {
        Ok(v) => v,
        Err(e) => {
            log(format!("[警告] 获取官方 SHA256SUMS 失败（{e}），跳过本地 ISO 校验"));
            return;
        }
    };
    match sha256_file(path) {
        Ok(actual) if actual.eq_ignore_ascii_case(&expected) => {
            log(format!("本地 ISO SHA256 校验通过（官方原版）: {actual}"))
        }
        Ok(actual) => log(format!(
            "[警告] 本地 ISO 与官方 SHA256 不符（官方 {expected}，实际 {actual}），可能是修改版或文件损坏，第三方修改镜像可能不兼容"
        )),
        Err(e) => log(format!("[警告] 计算本地 ISO SHA256 失败（{e}），跳过校验")),
    }
}

pub fn download_iso_verified(
    urls: &[String],
    dst: &Path,
    iso_name: &str,
    custom: bool,
    log: super::LogFn,
) -> Result<(), String> {
    let mut last_err = String::from("没有可用下载源");
    for u in urls {
        log(format!("下载 ISO: {u}"));
        match download(u, dst, log) {
            Ok(()) => {}
            Err(e) => {
                log(format!("失败: {e}"));
                last_err = e;
                continue;
            }
        }
        if !verify_downloaded_iso(dst, iso_name, custom, log).1 {
            let _ = std::fs::remove_file(dst);
            log("校验不符，删除并换源重下".into());
            last_err = "SHA256 校验不符".into();
            continue;
        }
        return Ok(());
    }
    Err(last_err)
}

pub fn ensure_downloaded_iso(
    urls: &[String],
    dst: &Path,
    iso_name: &str,
    custom: bool,
    log: super::LogFn,
) -> Result<(), String> {
    if dst.exists() {
        log(format!("ISO 已存在，校验后使用: {}", dst.display()));
        if verify_downloaded_iso(dst, iso_name, custom, log).1 {
            return Ok(());
        }
        let _ = std::fs::remove_file(dst);
        log("缓存 ISO 校验不符，已删除，重新下载".into());
    }
    download_iso_verified(urls, dst, iso_name, custom, log)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn parse_sums() {
        let content = "abc123  proxmox-ve_9.3-1-arm64.iso\nCC4FC97B9AC3A5712AD5B665195753571923A18E11F5C2EBB113FDC29A50BD36  proxmox-ve_9.3-1.iso\ndeadbeef *proxmox-ve_8.4-1.iso\n";
        assert_eq!(
            parse_sha256sums(content, "proxmox-ve_9.3-1.iso"),
            "cc4fc97b9ac3a5712ad5b665195753571923a18e11f5c2ebb113fdc29a50bd36"
        );
        assert_eq!(parse_sha256sums(content, "proxmox-ve_9.2-1.iso"), "");
    }
}
