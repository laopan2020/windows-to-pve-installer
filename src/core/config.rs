use super::version::arch_display;
use std::collections::{BTreeMap, HashMap};

#[derive(Default, Clone)]
pub struct Config {
    pub password: String,
    pub fqdn: String,
    pub static_ip: bool,
    pub cidr: String,
    pub gateway: String,
    pub dns: String,
    pub disk: String,          // 手动盘名 sda/nvme0n1，空=不用 disk-list
    pub disk_serial: String,   // 选中物理盘序列号，空=自动
    pub disk_inferred: String, // 该总线唯一一块时推断的 Linux 盘名，优先于序列号 filter
    pub disk_desc: String,
    pub disk_model: String,
    pub disk_bus: String,
    pub disk_size: u64,
    pub nic_mac: String, // 小写无分隔符，空=自动第一块有线网卡
    pub nic_desc: String,
    pub custom_answer: String, // 非空优先于自动生成
    pub fetch_mode: String,    // iso（默认）/ http / partition
    pub answer_url: String,    // http 模式，空=DHCP option 250 / DNS TXT
    pub cert_fp: String,
    pub partition_label: String, // 空=proxmox-ais
    pub first_boot_mode: String, // 空=不启用 / iso / url
    pub first_boot_script: String,
    pub first_boot_file: Vec<u8>, // Linux ELF 二进制，非空优先于脚本
    pub first_boot_file_name: String,
    pub first_boot_url: String,
    pub first_boot_ordering: String, // fully-up（默认）/ network-online / before-network
    pub iso_arch: String,            // amd64/arm64，二进制校验跟随
}

#[derive(Default, Clone)]
pub struct WinDisk {
    pub number: i32,
    pub friendly_name: String,
    pub size: u64,
    pub bus_type: String,
    pub serial_number: String,
}

#[derive(Default, Clone)]
pub struct WinNic {
    pub name: String,
    pub description: String,
    pub mac_address: String,
    pub status: String,
    pub link_speed: String,
}

// ---- 首次开机脚本（官方 [first-boot]，PVE 8.3-1 起；无 from-dhcp；
// from-iso 文件固定名 proxmox-first-boot；脚本须 shebang，二进制须
// 与 ISO 同架构、建议静态链接、最大 1 MiB）----
pub const FIRST_BOOT_MAX_SIZE: usize = 1024 * 1024;

#[derive(Default)]
pub struct FirstBootCfg {
    pub mode: String, // iso / url，空=不启用
    pub url: String,
    pub ordering: String,
    pub custom: bool,
}

pub fn parse_first_boot_section(txt: &str) -> (HashMap<String, String>, bool) {
    let mut kv = HashMap::new();
    let mut section = "";
    let mut found = false;
    for raw in txt.lines() {
        let line = raw.trim();
        if line.starts_with('[') && line.ends_with(']') {
            section = line[1..line.len() - 1].trim();
            if section == "first-boot" {
                found = true;
            }
            continue;
        }
        if section != "first-boot" {
            continue;
        }
        if let Some(eq) = line.find('=') {
            if eq > 0 {
                kv.insert(
                    line[..eq].trim().to_string(),
                    line[eq + 1..].trim().trim_matches(['"', '\'']).to_string(),
                );
            }
        }
    }
    (kv, found)
}

pub fn normalize_ordering(v: &str) -> String {
    match v.trim().to_lowercase().as_str() {
        "before-network" | "network-online" => v.trim().to_lowercase(),
        _ => "fully-up".into(),
    }
}

fn toml_str(s: &str) -> String {
    // 等价 Go %q 对普通字符串的转义（够 answer.toml 用）
    let mut out = String::from("\"");
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04X}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

impl Config {
    /// 生效的首次开机配置：自定义 answer 已含 [first-boot] 时以自定义为准。
    pub fn first_boot(&self) -> FirstBootCfg {
        if !self.custom_answer.trim().is_empty() {
            let (kv, found) = parse_first_boot_section(&self.custom_answer);
            if found {
                let mut fb = FirstBootCfg {
                    ordering: normalize_ordering(kv.get("ordering").map(|s| s.as_str()).unwrap_or("")),
                    custom: true,
                    url: kv.get("url").cloned().unwrap_or_default(),
                    mode: String::new(),
                };
                fb.mode = match kv.get("source").map(|s| s.as_str()) {
                    Some("from-iso") => "iso".into(),
                    Some("from-url") => "url".into(),
                    _ => String::new(),
                };
                return fb;
            }
        }
        let mut fb = FirstBootCfg {
            ordering: normalize_ordering(&self.first_boot_ordering),
            url: self.first_boot_url.trim().to_string(),
            ..Default::default()
        };
        let m = self.first_boot_mode.trim().to_lowercase();
        if m == "iso" || m == "url" {
            fb.mode = m;
        }
        fb
    }

    pub fn first_boot_enabled(&self) -> bool {
        !self.first_boot().mode.is_empty()
    }

    fn first_boot_section_toml(&self) -> String {
        let fb = self.first_boot();
        if fb.mode.is_empty() || fb.custom {
            return String::new();
        }
        let mut b = String::from("\n[first-boot]\n");
        if fb.mode == "iso" {
            b.push_str("source = \"from-iso\"\n");
        } else {
            b.push_str("source = \"from-url\"\n");
            b.push_str(&format!("url = {}\n", toml_str(&fb.url)));
        }
        b.push_str(&format!("ordering = {}\n", toml_str(&fb.ordering)));
        b
    }

    pub fn normalized_first_boot_script(&self) -> String {
        let s = self.first_boot_script.replace("\r\n", "\n").replace('\r', "\n");
        let s = s.trim_matches([' ', '\t', '\n']);
        if s.is_empty() {
            return String::new();
        }
        let s = if s.starts_with("#!") {
            s.to_string()
        } else {
            format!("#!/bin/sh\n{s}")
        };
        format!("{s}\n")
    }

    pub fn first_boot_payload(&self) -> Vec<u8> {
        if !self.first_boot_file.is_empty() {
            return self.first_boot_file.clone();
        }
        self.normalized_first_boot_script().into_bytes()
    }

    pub fn first_boot_desc(&self) -> String {
        let fb = self.first_boot();
        if fb.mode.is_empty() {
            return String::new();
        }
        let ordering = match fb.ordering.as_str() {
            "network-online" => "网络通后（network-online）",
            "before-network" => "网络起来前（before-network）",
            _ => "完全启动后（fully-up）",
        };
        if fb.mode == "iso" {
            if !self.first_boot_file.is_empty() {
                let name = if self.first_boot_file_name.is_empty() {
                    "二进制文件"
                } else {
                    &self.first_boot_file_name
                };
                let mut desc = format!(
                    "首次开机二进制：{}（{} ELF，{:.0} KiB）注入 ISO，{}执行",
                    name,
                    arch_display(&self.iso_arch),
                    self.first_boot_file.len() as f64 / 1024.0,
                    ordering
                );
                if validate_first_boot_elf(&self.first_boot_file, &self.iso_arch).1 {
                    desc.push_str("（动态链接，官方建议静态链接，可能因缺库失败）");
                }
                return desc;
            }
            if !self.first_boot_file_name.is_empty() {
                return format!("首次开机脚本：{} 注入 ISO，{}执行", self.first_boot_file_name, ordering);
            }
            return format!("首次开机脚本：粘贴脚本注入 ISO，{ordering}执行");
        }
        format!("首次开机脚本：从 {} 下载，{}执行", fb.url, ordering)
    }

    pub fn fetch_mode_or_default(&self) -> &'static str {
        match self.fetch_mode.trim().to_lowercase().as_str() {
            "http" => "http",
            "partition" => "partition",
            _ => "iso",
        }
    }

    pub fn partition_label_or_default(&self) -> String {
        let v = self.partition_label.trim();
        if v.is_empty() { "proxmox-ais".into() } else { v.into() }
    }

    /// 官方 prepare-iso 写入的 auto-installer-mode.toml（下划线字段名）。
    pub fn auto_installer_mode_toml(&self) -> String {
        let mut b = format!(
            "mode = {}\npartition_label = {}\n\n[http]\n",
            toml_str(self.fetch_mode_or_default()),
            toml_str(&self.partition_label_or_default())
        );
        if self.fetch_mode_or_default() == "http" {
            if !self.answer_url.trim().is_empty() {
                b.push_str(&format!("url = {}\n", toml_str(self.answer_url.trim())));
            }
            if !self.cert_fp.trim().is_empty() {
                b.push_str(&format!("cert_fingerprint = {}\n", toml_str(self.cert_fp.trim())));
            }
        }
        b
    }

    /// 注入 ISO 根目录的文件（ISO9660 名 -> 内容）。
    pub fn iso_inject_files(&self) -> BTreeMap<String, Vec<u8>> {
        let mut files = BTreeMap::new();
        files.insert("AUTO_INS.TOM;1".into(), self.auto_installer_mode_toml().into_bytes());
        if self.fetch_mode_or_default() == "iso" {
            files.insert("ANSWER.TOML;1".into(), self.answer_toml().into_bytes());
        }
        if self.first_boot().mode == "iso" {
            let payload = self.first_boot_payload();
            if !payload.is_empty() {
                files.insert("PROXMOX_FB;1".into(), payload);
            }
        }
        files
    }

    pub fn fetch_desc(&self) -> String {
        match self.fetch_mode_or_default() {
            "http" if !self.answer_url.trim().is_empty() => {
                format!("HTTP 网络获取（{}）", self.answer_url.trim())
            }
            "http" => "HTTP 网络获取（URL 由 DHCP option 250 / DNS TXT 提供）".into(),
            "partition" => format!(
                "独立分区（卷标 {} 根目录 answer.toml）",
                self.partition_label_or_default()
            ),
            _ => "ISO 内嵌 answer.toml".into(),
        }
    }

    pub fn answer_toml(&self) -> String {
        if !self.custom_answer.trim().is_empty() {
            if parse_first_boot_section(&self.custom_answer).1 {
                return self.custom_answer.clone();
            }
            let sec = self.first_boot_section_toml();
            if !sec.is_empty() {
                let mut base = self.custom_answer.clone();
                if !base.ends_with('\n') {
                    base.push('\n');
                }
                return base + &sec;
            }
            return self.custom_answer.clone();
        }
        let mut b = String::from("[global]\nkeyboard = \"en-us\"\ncountry = \"cn\"\n");
        b.push_str(&format!("fqdn = {}\n", toml_str(&self.fqdn)));
        b.push_str("mailto = \"root@localhost\"\ntimezone = \"Asia/Shanghai\"\n");
        b.push_str(&format!("root-password = {}\n", toml_str(&self.password)));
        b.push_str("reboot-on-error = false\n\n[network]\n");
        if self.static_ip {
            b.push_str("source = \"from-answer\"\n");
            b.push_str(&format!("cidr = {}\n", toml_str(&self.cidr)));
            b.push_str(&format!("gateway = {}\n", toml_str(&self.gateway)));
            b.push_str(&format!("dns = {}\n", toml_str(&self.dns)));
            // 静态 IP 必填 filter（缺失安装器报 no filter defined，真机实测）；
            // DHCP 不允许写 filter。MAC 双键 any + INTERFACE=e* 兜底。
            if !self.nic_mac.is_empty() {
                b.push_str(&format!("filter.ID_NET_NAME_MAC = \"*{}\"\n", self.nic_mac));
            }
            b.push_str("filter.INTERFACE = \"e*\"\n");
        } else {
            b.push_str("source = \"from-dhcp\"\n");
        }
        b.push_str("\n[disk-setup]\nfilesystem = \"ext4\"\n");
        if !self.disk_inferred.is_empty() {
            b.push_str(&format!("disk-list = [{}]\n", toml_str(&self.disk_inferred)));
        } else if !self.disk_serial.is_empty() {
            b.push_str(&format!("filter.ID_SERIAL = \"*{}*\"\n", self.disk_serial));
            b.push_str(&format!("filter.ID_SERIAL_SHORT = \"*{}*\"\n", self.disk_serial));
            b.push_str("filter-match = \"any\"\n");
        } else if !self.disk.is_empty() {
            b.push_str(&format!("disk-list = [{}]\n", toml_str(&self.disk)));
        } else {
            b.push_str("filter.ID_TYPE = \"disk\"\nfilter-match = \"any\"\n");
        }
        b.push_str(&self.first_boot_section_toml());
        b
    }

    /// 写进小 initrd 的 /pve-target.conf（shell 变量，定位目标盘清签名区；
    /// 不走内核参数，会被带进已安装系统）。
    pub fn target_disk_conf(&self) -> String {
        let name = if !self.disk_inferred.is_empty() { &self.disk_inferred } else { &self.disk };
        let clean = |s: &str| -> String {
            s.chars()
                .filter(|c| c.is_ascii_alphanumeric() || "._- ".contains(*c))
                .collect()
        };
        format!(
            "PVE_TARGET_NAME='{}'\nPVE_TARGET_SERIAL='{}'\nPVE_TARGET_MODEL='{}'\nPVE_TARGET_BUS='{}'\nPVE_TARGET_SIZE='{}'\n",
            clean(name),
            clean(&self.disk_serial),
            clean(&self.disk_model),
            clean(&self.disk_bus),
            self.disk_size
        )
    }
}

/// 校验 ELF 与 ISO 同架构。返回 (错误说明, 是否动态链接)。
pub fn validate_first_boot_elf(data: &[u8], arch: &str) -> (String, bool) {
    if data.len() < 64 || &data[..4] != b"\x7fELF" {
        return ("不是 ELF 二进制".into(), false);
    }
    if data[4] != 2 {
        return ("ELF 不是 64 位（首次开机二进制须 64 位 Linux ELF）".into(), false);
    }
    if data[5] != 1 {
        return ("ELF 不是小端序（首次开机二进制须小端序 Linux ELF）".into(), false);
    }
    let typ = u16::from_le_bytes([data[16], data[17]]);
    if typ != 2 && typ != 3 {
        return ("ELF 不是可执行文件（ET_EXEC/ET_DYN）".into(), false);
    }
    let (want_machine, want_name) = if arch == "arm64" { (183u16, "aarch64") } else { (62, "x86_64") };
    let machine = u16::from_le_bytes([data[18], data[19]]);
    if machine != want_machine {
        let got = match machine {
            62 => "x86_64".to_string(),
            183 => "aarch64".to_string(),
            m => format!("e_machine={m}"),
        };
        return (
            format!("ELF 架构是 {got}，但当前 ISO 是 {want_name}，首次开机跑不了；请选 {want_name} Linux ELF 二进制或脚本"),
            false,
        );
    }
    let phoff = u64::from_le_bytes(data[32..40].try_into().unwrap());
    let phentsize = u16::from_le_bytes([data[54], data[55]]) as u64;
    let phnum = u16::from_le_bytes([data[56], data[57]]) as u64;
    let mut dynamic = false;
    if phoff > 0 && phentsize >= 4 && phnum > 0 && phnum < 256 {
        for i in 0..phnum {
            let off = (phoff + i * phentsize) as usize;
            if off + 4 > data.len() {
                break;
            }
            if u32::from_le_bytes(data[off..off + 4].try_into().unwrap()) == 3 {
                dynamic = true; // PT_INTERP
            }
        }
    }
    (String::new(), dynamic)
}

/// 分类用户选的文件。返回 (kind=binary/script, script, err, warn)。
pub fn classify_first_boot_file(data: &[u8], arch: &str) -> (String, String, String, String) {
    if data.is_empty() {
        return (String::new(), String::new(), "文件为空".into(), String::new());
    }
    if data.len() > FIRST_BOOT_MAX_SIZE {
        return (
            String::new(),
            String::new(),
            format!("文件 {:.2} MiB，超过官方上限 1 MiB", data.len() as f64 / 1048576.0),
            String::new(),
        );
    }
    if data.len() >= 4 && &data[..4] == b"\x7fELF" {
        let (msg, dynamic) = validate_first_boot_elf(data, arch);
        if !msg.is_empty() {
            return (String::new(), String::new(), msg, String::new());
        }
        let warn = if dynamic {
            "该二进制是动态链接的，官方建议静态链接，首次开机时依赖库不保证齐全，可能跑不起来".into()
        } else {
            String::new()
        };
        return ("binary".into(), String::new(), String::new(), warn);
    }
    if data.len() >= 2 && &data[..2] == b"MZ" {
        return (
            String::new(),
            String::new(),
            "这是 Windows 程序（PE/exe），PVE 是 Linux，首次开机跑不了；请选与 ISO 同架构的 Linux ELF 二进制或脚本".into(),
            String::new(),
        );
    }
    let text = String::from_utf8_lossy(data);
    let text = text.strip_prefix('\u{feff}').unwrap_or(&text);
    if text.contains('\0') || std::str::from_utf8(data).is_err() {
        return (String::new(), String::new(), "文件不是文本脚本，也不是 Linux ELF 二进制，已拒绝".into(), String::new());
    }
    if text.trim().is_empty() {
        return (String::new(), String::new(), "脚本内容为空".into(), String::new());
    }
    ("script".into(), text.to_string(), String::new(), String::new())
}

/// 通用/占位序列号（全 0 等虚拟盘常见），不参与匹配。
pub fn generic_serial(s: &str) -> bool {
    let t: String = s.to_lowercase().chars().filter(|c| c.is_ascii_alphanumeric()).collect();
    if t.len() < 4 || t.replace('0', "").len() < 3 {
        return true;
    }
    t.chars().all(|c| c == t.chars().next().unwrap())
}

/// 把 GUI 选中的磁盘写入 cfg。idx<0 自动（优先 NVMe 其次 SATA...）。
/// 返回警告（无有效序列号且无法推断盘名时），由 GUI 写日志。
pub fn apply_disk(cfg: &mut Config, disks: &[WinDisk], mut idx: i32) -> Option<String> {
    if idx < 0 {
        for pref in ["NVMe", "SATA", "SCSI", "SAS", "ATA", "RAID", "未知总线"] {
            if let Some(i) = disks.iter().position(|d| d.bus_type.eq_ignore_ascii_case(pref)) {
                idx = i as i32;
                break;
            }
        }
        if idx < 0 && !disks.is_empty() {
            idx = 0;
        }
    }
    if idx < 0 || idx as usize >= disks.len() {
        return None;
    }
    let d = &disks[idx as usize];
    let serial = d.serial_number.trim().replace(' ', "");
    cfg.disk_desc = format!(
        "磁盘{} {} {:.0}GB {}",
        d.number,
        d.friendly_name.trim(),
        d.size as f64 / 1e9,
        d.bus_type
    );
    cfg.disk_serial = serial.clone();
    cfg.disk_model = d.friendly_name.trim().to_string();
    cfg.disk_bus = d.bus_type.clone();
    cfg.disk_size = d.size;
    let same_bus = disks.iter().filter(|o| o.bus_type.eq_ignore_ascii_case(&d.bus_type)).count();
    if same_bus == 1 {
        cfg.disk_inferred = match d.bus_type.to_lowercase().as_str() {
            "nvme" => "nvme0n1".into(),
            "sata" | "scsi" | "sas" | "ata" | "raid" => "sda".into(),
            _ => String::new(),
        };
    }
    if cfg.disk_inferred.is_empty() && (serial.is_empty() || generic_serial(&serial)) {
        cfg.disk_serial.clear();
        return Some("[警告] 该盘无有效序列号且无法推断盘名，将自动匹配第一块整盘；多盘机器请改手动填盘名（PVE virtio=vda，VMware SCSI/SATA=sda）".into());
    }
    None
}

pub fn apply_nic(cfg: &mut Config, nics: &[WinNic], idx: i32) {
    if idx < 0 || idx as usize >= nics.len() {
        return;
    }
    let n = &nics[idx as usize];
    cfg.nic_mac = n.mac_address.replace(['-', ':'], "").to_lowercase();
    cfg.nic_desc = format!("{} {} MAC:{}", n.name, n.description, n.mac_address);
}

/// 自定义 answer.toml 校验（保存时），返回错误说明，空=通过。
pub fn validate_answer_toml(txt: &str) -> String {
    if txt.trim().is_empty() {
        return "配置为空".into();
    }
    let mut sections = std::collections::HashSet::new();
    let mut keys = std::collections::HashSet::new();
    let mut section = String::new();
    for (i, raw) in txt.lines().enumerate() {
        let line = raw.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        if line.starts_with('[') {
            if !line.ends_with(']') || line.len() < 3 {
                return format!("第 {} 行段标题格式错误：{}", i + 1, line);
            }
            section = line[1..line.len() - 1].trim().to_string();
            if section.is_empty() {
                return format!("第 {} 行段名为空", i + 1);
            }
            sections.insert(section.clone());
            continue;
        }
        let Some(eq) = line.find('=') else {
            return format!("第 {} 行格式错误（应为 key = value）：{}", i + 1, line);
        };
        if eq == 0 {
            return format!("第 {} 行格式错误（应为 key = value）：{}", i + 1, line);
        }
        if section.is_empty() {
            return format!("第 {} 行在任何 [段] 之前", i + 1);
        }
        let key = line[..eq].trim();
        let val = line[eq + 1..].trim();
        if key.is_empty() || val.is_empty() {
            return format!("第 {} 行键或值为空", i + 1);
        }
        if val.replace("\\\"", "").matches('"').count() % 2 != 0 {
            return format!("第 {} 行引号不配平", i + 1);
        }
        if val.starts_with('[') && !val.ends_with(']') {
            return format!("第 {} 行数组未闭合（多行数组请写成一行）", i + 1);
        }
        keys.insert(format!("{section}.{key}"));
    }
    for sec in ["global", "network", "disk-setup"] {
        if !sections.contains(sec) {
            return format!("缺少必填段 [{sec}]");
        }
    }
    if !keys.contains("global.root-password") && !keys.contains("global.root-password-hashed") {
        return "缺少 global.root-password（或 root-password-hashed）".into();
    }
    if !keys.contains("global.fqdn") && !keys.contains("global.fqdn.source") {
        return "缺少 global.fqdn".into();
    }
    if !keys.contains("network.source") {
        return "缺少 network.source".into();
    }
    if !keys.contains("disk-setup.filesystem") {
        return "缺少 disk-setup.filesystem".into();
    }
    if !keys.iter().any(|k| k == "disk-setup.disk-list" || k.starts_with("disk-setup.filter.")) {
        return "缺少 disk-setup 的 disk-list 或 filter.* 选盘设置".into();
    }
    if sections.contains("first-boot") {
        let (kv, _) = parse_first_boot_section(txt);
        match kv.get("source").map(|s| s.as_str()) {
            Some("from-iso") => {}
            Some("from-url") => {
                if kv.get("url").map(|s| s.is_empty()).unwrap_or(true) {
                    return "[first-boot] source = \"from-url\" 时必须填 url".into();
                }
            }
            _ => return "[first-boot] source 只能是 \"from-iso\" 或 \"from-url\"（官方没有 from-dhcp）".into(),
        }
        if let Some(o) = kv.get("ordering") {
            if !o.is_empty() && !["before-network", "network-online", "fully-up"].contains(&o.as_str()) {
                return "[first-boot] ordering 只能是 before-network / network-online / fully-up".into();
            }
        }
    }
    String::new()
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn generated_answer_validates() {
        let cfg = Config { password: "testpassword123".into(), fqdn: "pve.local".into(), ..Default::default() };
        assert_eq!(validate_answer_toml(&cfg.answer_toml()), "");
        assert_ne!(validate_answer_toml("[global]\nfqdn = \"pve.local\"\n"), "");
        assert_ne!(validate_answer_toml(&(cfg.answer_toml() + "\nbadline\n")), "");
    }
    #[test]
    fn custom_overrides() {
        let cfg = Config { password: "x".into(), fqdn: "pve.local".into(), custom_answer: "[global]\n".into(), ..Default::default() };
        assert_eq!(cfg.answer_toml(), "[global]\n");
    }
    #[test]
    fn mode_toml() {
        let iso = Config::default();
        assert_eq!(iso.auto_installer_mode_toml(), "mode = \"iso\"\npartition_label = \"proxmox-ais\"\n\n[http]\n");
        assert!(iso.iso_inject_files().contains_key("ANSWER.TOML;1"));
        let http = Config { fetch_mode: "http".into(), answer_url: "http://192.168.1.10:8080/answer".into(), ..Default::default() };
        assert_eq!(
            http.auto_installer_mode_toml(),
            "mode = \"http\"\npartition_label = \"proxmox-ais\"\n\n[http]\nurl = \"http://192.168.1.10:8080/answer\"\n"
        );
        assert!(!http.iso_inject_files().contains_key("ANSWER.TOML;1"));
        let part = Config { fetch_mode: "partition".into(), partition_label: "MYLABEL".into(), ..Default::default() };
        assert_eq!(part.auto_installer_mode_toml(), "mode = \"partition\"\npartition_label = \"MYLABEL\"\n\n[http]\n");
    }
    #[test]
    fn first_boot_script_normalize() {
        let cfg = Config { first_boot_script: "echo hi\r\n".into(), ..Default::default() };
        assert_eq!(cfg.normalized_first_boot_script(), "#!/bin/sh\necho hi\n");
    }
}
