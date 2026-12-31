use super::LATEST_RELEASE_API;
use std::time::Duration;

pub fn display_version(v: &str) -> String {
    let v = v.trim();
    if v.is_empty() {
        return "dev".into();
    }
    if v != "dev" && !v.starts_with('v') {
        format!("v{v}")
    } else {
        v.into()
    }
}

fn parse_version(v: &str) -> Option<Vec<i64>> {
    let v = v.trim().trim_start_matches('v');
    let v = v.split(['-', '+']).next()?;
    if v.is_empty() {
        return None;
    }
    v.split('.')
        .map(|p| {
            let n: i64 = p.parse().ok()?;
            if n.to_string() != p {
                None
            } else {
                Some(n)
            }
        })
        .collect()
}

pub fn is_newer_version(latest: &str, current: &str) -> bool {
    let (Some(a), Some(b)) = (parse_version(latest), parse_version(current)) else {
        return false;
    };
    for i in 0..a.len().max(b.len()) {
        let (x, y) = (*a.get(i).unwrap_or(&0), *b.get(i).unwrap_or(&0));
        if x != y {
            return x > y;
        }
    }
    false
}

/// 查 GitHub Releases 最新版，返回 (tag, 下载页 URL)。
pub fn check_latest_version() -> Result<(String, String), String> {
    let agent: ureq::Agent = super::http_agent()
        .timeout_global(Some(Duration::from_secs(8)))
        .user_agent(format!(
            "windows-to-pve-installer/{}",
            display_version(super::VERSION)
        ))
        .build()
        .into();
    let mut resp = agent
        .get(LATEST_RELEASE_API)
        .header("Accept", "application/vnd.github+json")
        .call()
        .map_err(|e| e.to_string())?;
    let rel: serde_json::Value = resp.body_mut().read_json().map_err(|e| e.to_string())?;
    let tag = rel["tag_name"].as_str().unwrap_or("").to_string();
    if tag.is_empty() {
        return Err("响应无 tag_name".into());
    }
    let url = rel["html_url"]
        .as_str()
        .filter(|s| !s.is_empty())
        .unwrap_or("https://github.com/laopan2020/windows-to-pve-installer/releases/latest")
        .to_string();
    Ok((tag, url))
}

// 可选版本（arm64 官方 2026-08 起发布，只有 9.2/9.3）
pub const PVE_VERSIONS: [&str; 4] = ["9.3-1", "9.2-1", "9.1-1", "8.4-1"];
pub const PVE_VERSIONS_ARM64: [&str; 2] = ["9.3-1", "9.2-1"];

pub fn pve_versions_for_arch(arch: &str) -> &'static [&'static str] {
    if arch == "arm64" {
        &PVE_VERSIONS_ARM64
    } else {
        &PVE_VERSIONS
    }
}

pub fn iso_name_for(version: &str, arch: &str) -> String {
    if arch == "arm64" {
        format!("proxmox-ve_{version}-arm64.iso")
    } else {
        format!("proxmox-ve_{version}.iso")
    }
}

pub fn arch_display(arch: &str) -> &'static str {
    if arch == "arm64" {
        "arm64"
    } else {
        "x86_64"
    }
}

/// 从文件名/链接识别 ISO 架构：含 arm64/aarch64 为 arm64；
/// 官方命名 proxmox-ve_X.Y-Z.iso（无后缀）为 amd64；其它返回空。
pub fn arch_from_name(name: &str) -> &'static str {
    let lower = name.to_lowercase();
    if lower.contains("arm64") || lower.contains("aarch64") {
        "arm64"
    } else if !version_from_name(name).is_empty() {
        "amd64"
    } else {
        ""
    }
}

pub const DOWNLOAD_SOURCES: [(&str, &str); 3] = [
    ("官方 download.proxmox.com", "https://download.proxmox.com/iso/"),
    (
        "清华 mirrors.tuna.tsinghua.edu.cn",
        "https://mirrors.tuna.tsinghua.edu.cn/proxmox/iso/",
    ),
    (
        "中科大 mirrors.ustc.edu.cn",
        "https://mirrors.ustc.edu.cn/proxmox/iso/",
    ),
];

/// 官方自动安装自 PVE 8.2 引入。返回 (known, ok)。
pub fn check_version(version: &str) -> (bool, bool) {
    let mut it = version.splitn(2, '.');
    let (Some(maj), Some(rest)) = (it.next(), it.next()) else {
        return (false, false);
    };
    let minor: String = rest.chars().take_while(|c| c.is_ascii_digit()).collect();
    let (Ok(major), Ok(minor)) = (maj.parse::<i64>(), minor.parse::<i64>()) else {
        return (false, false);
    };
    (true, major > 8 || (major == 8 && minor >= 2))
}

pub fn version_from_name(name: &str) -> String {
    // proxmox-ve_9.3-1[-arm64].iso -> 9.3-1（手写解析，不引 regex）
    let Some(i) = name.find("proxmox-ve_") else {
        return String::new();
    };
    let rest = &name[i + "proxmox-ve_".len()..];
    let ver: String = rest
        .chars()
        .take_while(|c| c.is_ascii_digit() || *c == '.' || *c == '-')
        .collect::<String>()
        .trim_end_matches('-')
        .to_string();
    // 形如 9.3-1
    let parts: Vec<&str> = ver.split('-').collect();
    if parts.len() == 2
        && parts[0].split('.').count() == 2
        && parts.iter().all(|p| !p.is_empty())
    {
        ver
    } else {
        String::new()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn newer() {
        for (l, c, want) in [
            ("v1.1.0", "v1.0.0", true),
            ("v1.0.0", "v1.0.0", false),
            ("v1.0.1", "1.0.0", true),
            ("v2.0.0", "v1.9.9", true),
            ("v1.0.0", "v1.1.0", false),
            ("v1.1.0", "dev", false),
            ("", "v1.0.0", false),
        ] {
            assert_eq!(is_newer_version(l, c), want, "{l} {c}");
        }
    }
    #[test]
    fn display() {
        assert_eq!(display_version("dev"), "dev");
        assert_eq!(display_version("1.1.0"), "v1.1.0");
        assert_eq!(display_version("v1.1.0"), "v1.1.0");
    }
    #[test]
    fn names() {
        assert_eq!(version_from_name("proxmox-ve_9.3-1-arm64.iso"), "9.3-1");
        assert_eq!(arch_from_name("proxmox-ve_9.3-1.iso"), "amd64");
        assert_eq!(arch_from_name("x-arm64.iso"), "arm64");
        assert_eq!(check_version("8.1-1"), (true, false));
        assert_eq!(check_version("8.2-1"), (true, true));
        assert_eq!(check_version("未知版本"), (false, false));
    }
}
