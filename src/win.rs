//! Windows API 层（枚举盘/网卡、管理员/UEFI 检测、隐藏窗口子进程）。
//! 不依赖 PowerShell/wmic。非 Windows 平台为桩，便于 Linux 上跑单测。
use crate::core::{WinDisk, WinNic};

pub fn bus_type_name(t: u32) -> String {
    match t {
        1 => "SCSI".into(),
        2 | 3 => "ATA".into(),
        7 => "USB".into(),
        8 => "RAID".into(),
        9 => "iSCSI".into(),
        10 => "SAS".into(),
        11 => "SATA".into(),
        12 => "SD".into(),
        13 => "MMC".into(),
        17 => "NVMe".into(),
        _ => format!("Bus{t}"),
    }
}

/// 运行子进程并捕获输出。GUI 子系统无控制台，必须 CREATE_NO_WINDOW
/// 隐藏，否则 fltmc/bcdedit 会闪现控制台窗口（Win11 明显）。
pub fn run(name: &str, args: &[&str]) -> Result<String, String> {
    let mut cmd = std::process::Command::new(name);
    cmd.args(args);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x0800_0000); // CREATE_NO_WINDOW
    }
    let out = cmd.output().map_err(|e| e.to_string())?;
    let text = String::from_utf8_lossy(&out.stdout).to_string()
        + &String::from_utf8_lossy(&out.stderr);
    if out.status.success() {
        Ok(text)
    } else {
        Err(text)
    }
}

pub fn is_admin() -> bool {
    run("fltmc", &[]).is_ok()
}

/// 返回 (uefi, known)。首选 GetFirmwareType，bcdedit 兜底。
#[cfg(windows)]
pub fn detect_uefi() -> (bool, bool) {
    use windows::Win32::System::SystemInformation::{GetFirmwareType, FIRMWARE_TYPE};
    let mut fw = FIRMWARE_TYPE(0);
    if unsafe { GetFirmwareType(&mut fw) }.is_ok() {
        match fw.0 {
            1 => return (false, true),
            2 => return (true, true),
            _ => {}
        }
    }
    if let Ok(out) = run("bcdedit", &["/enum", "{bootmgr}"]) {
        if !out.is_empty() {
            return (out.to_lowercase().contains(".efi"), true);
        }
    }
    (false, false)
}

#[cfg(not(windows))]
pub fn detect_uefi() -> (bool, bool) {
    (false, false)
}

#[cfg(windows)]
pub fn enum_disks() -> Result<Vec<WinDisk>, String> {
    use windows::core::PCWSTR;
    use windows::Win32::Foundation::CloseHandle;
    use windows::Win32::Storage::FileSystem::{
        CreateFileW, FILE_CREATION_DISPOSITION, FILE_FLAGS_AND_ATTRIBUTES, FILE_SHARE_MODE,
    };
    use windows::Win32::System::IO::DeviceIoControl;
    const IOCTL_STORAGE_QUERY_PROPERTY: u32 = 0x002D_1400;
    const IOCTL_DISK_GET_LENGTH_INFO: u32 = 0x0007_405C;
    let mut disks = Vec::new();
    let mut last_err = 0u32;
    for n in 0..16 {
        let path: Vec<u16> = format!(r"\\.\PhysicalDrive{n}")
            .encode_utf16()
            .chain([0])
            .collect();
        let mut handle = None;
        for access in [0x8000_0000u32, 0xC000_0000, 0] {
            match unsafe {
                CreateFileW(
                    PCWSTR(path.as_ptr()),
                    access,
                    FILE_SHARE_MODE(7),
                    None,
                    FILE_CREATION_DISPOSITION(3), // OPEN_EXISTING
                    FILE_FLAGS_AND_ATTRIBUTES(0),
                    None,
                )
            } {
                Ok(h) => {
                    handle = Some(h);
                    break;
                }
                Err(e) => last_err = e.code().0 as u32 & 0xFFFF,
            }
        }
        let Some(h) = handle else { continue };
        let mut d = WinDisk { number: n, ..Default::default() };
        let query = [0u8; 12];
        let mut buf = vec![0u8; 4096];
        let mut ret = 0u32;
        let ok = unsafe {
            DeviceIoControl(
                h,
                IOCTL_STORAGE_QUERY_PROPERTY,
                Some(query.as_ptr() as *const _),
                query.len() as u32,
                Some(buf.as_mut_ptr() as *mut _),
                buf.len() as u32,
                Some(&mut ret),
                None,
            )
        }
        .is_ok();
        if ok && ret >= 40 {
            let str_at = |off: u32| -> String {
                if off == 0 || off >= ret {
                    return String::new();
                }
                let start = off as usize;
                let end = buf[start..ret as usize]
                    .iter()
                    .position(|b| *b == 0)
                    .map(|p| start + p)
                    .unwrap_or(ret as usize);
                String::from_utf8_lossy(&buf[start..end]).trim().to_string()
            };
            let vendor = str_at(u32::from_le_bytes(buf[12..16].try_into().unwrap()));
            let product = str_at(u32::from_le_bytes(buf[16..20].try_into().unwrap()));
            d.friendly_name = format!("{vendor} {product}").trim().to_string();
            d.serial_number = str_at(u32::from_le_bytes(buf[24..28].try_into().unwrap()));
            d.bus_type = bus_type_name(u32::from_le_bytes(buf[28..32].try_into().unwrap()));
        }
        let mut length: i64 = 0;
        ret = 0;
        if unsafe {
            DeviceIoControl(
                h,
                IOCTL_DISK_GET_LENGTH_INFO,
                None,
                0,
                Some(&mut length as *mut _ as *mut _),
                8,
                Some(&mut ret),
                None,
            )
        }
        .is_ok()
            && length > 0
        {
            d.size = length as u64;
        }
        unsafe {
            let _ = CloseHandle(h);
        }
        if d.friendly_name.is_empty() {
            d.friendly_name = "未知型号(虚拟盘?)".into();
        }
        if d.bus_type.is_empty() {
            d.bus_type = "未知总线".into();
        }
        disks.push(d);
    }
    if disks.is_empty() {
        return Err(format!("未找到物理磁盘（最后错误码 {last_err}，请确认以管理员运行）"));
    }
    Ok(disks)
}

#[cfg(not(windows))]
pub fn enum_disks() -> Result<Vec<WinDisk>, String> {
    Err("非 Windows 平台".into())
}

#[cfg(windows)]
pub fn enum_nics() -> Result<Vec<WinNic>, String> {
    use windows::Win32::NetworkManagement::IpHelper::{
        GetAdaptersAddresses, GET_ADAPTERS_ADDRESSES_FLAGS, IP_ADAPTER_ADDRESSES_LH,
    };
    let mut size = 15000u32;
    let mut buf: Vec<u8> = Vec::new();
    for _ in 0..3 {
        buf = vec![0u8; size as usize];
        let r = unsafe {
            GetAdaptersAddresses(
                0,
                GET_ADAPTERS_ADDRESSES_FLAGS(0),
                None,
                Some(buf.as_mut_ptr() as *mut IP_ADAPTER_ADDRESSES_LH),
                &mut size,
            )
        };
        if r == 0 {
            break;
        }
        if r != 111 {
            return Err(format!("GetAdaptersAddresses 错误 {r}"));
        }
    }
    // IP_ADAPTER_ADDRESSES x64 偏移同 Go 版（官方结构）
    let mut nics = Vec::new();
    let mut p = buf.as_ptr();
    unsafe {
        let read_u32 = |p: *const u8, off: usize| -> u32 {
            std::ptr::read_unaligned(p.add(off) as *const u32)
        };
        let read_ptr = |p: *const u8, off: usize| -> *const u8 {
            std::ptr::read_unaligned(p.add(off) as *const *const u8)
        };
        let wide = |mut q: *const u16| -> String {
            if q.is_null() {
                return String::new();
            }
            let mut u = Vec::new();
            for _ in 0..512 {
                let c = *q;
                if c == 0 {
                    break;
                }
                u.push(c);
                q = q.add(1);
            }
            String::from_utf16_lossy(&u)
        };
        while !p.is_null() {
            let if_type = read_u32(p, 100);
            if if_type == 6 || if_type == 71 {
                let phys_len = read_u32(p, 88).min(8);
                let mac: Vec<String> = (0..phys_len)
                    .map(|i| format!("{:02X}", *p.add(80 + i as usize)))
                    .collect();
                if mac.len() == 6 {
                    let speed = std::ptr::read_unaligned(p.add(184) as *const u64);
                    let up = read_u32(p, 104) == 1;
                    // Down 时 TransmitLinkSpeed = MAXULONG64（-1），会显示成
                    // 18446744074 Gbps；未知/Down/异常大速率不显示。
                    let speed = if up && speed != u64::MAX && speed <= 10_000_000_000_000 {
                        speed
                    } else {
                        0
                    };
                    nics.push(WinNic {
                        name: wide(read_ptr(p, 72) as *const u16),
                        description: wide(read_ptr(p, 64) as *const u16),
                        mac_address: mac.join("-"),
                        status: if up { "Up".into() } else { "Down".into() },
                        link_speed: if speed >= 1_000_000_000 {
                            format!("{:.0} Gbps", speed as f64 / 1e9)
                        } else if speed > 0 {
                            format!("{:.0} Mbps", speed as f64 / 1e6)
                        } else {
                            String::new()
                        },
                    });
                }
            }
            p = read_ptr(p, 8);
        }
    }
    if nics.is_empty() {
        return Err("未找到网卡".into());
    }
    Ok(nics)
}

#[cfg(not(windows))]
pub fn enum_nics() -> Result<Vec<WinNic>, String> {
    Err("非 Windows 平台".into())
}

#[cfg(windows)]
pub fn total_ram_gb() -> f64 {
    use windows::Win32::System::SystemInformation::{GlobalMemoryStatusEx, MEMORYSTATUSEX};
    let mut st = MEMORYSTATUSEX {
        dwLength: std::mem::size_of::<MEMORYSTATUSEX>() as u32,
        ..Default::default()
    };
    if unsafe { GlobalMemoryStatusEx(&mut st) }.is_ok() {
        st.ullTotalPhys as f64 / 1e9
    } else {
        0.0
    }
}

#[cfg(not(windows))]
pub fn total_ram_gb() -> f64 {
    0.0
}

#[cfg(windows)]
pub fn open_url(url: &str) -> Result<(), String> {
    use windows::core::PCWSTR;
    use windows::Win32::UI::Shell::ShellExecuteW;
    use windows::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;
    let verb: Vec<u16> = "open".encode_utf16().chain([0]).collect();
    let target: Vec<u16> = url.encode_utf16().chain([0]).collect();
    let r = unsafe {
        ShellExecuteW(
            None,
            PCWSTR(verb.as_ptr()),
            PCWSTR(target.as_ptr()),
            PCWSTR::null(),
            PCWSTR::null(),
            SW_SHOWNORMAL,
        )
    };
    if r.0 as isize <= 32 {
        Err(format!("ShellExecute 返回 {}", r.0 as isize))
    } else {
        Ok(())
    }
}

#[cfg(not(windows))]
pub fn open_url(_url: &str) -> Result<(), String> {
    Err("非 Windows 平台".into())
}

/// 主屏工作区（去任务栏），单位 egui 点（物理像素 / 系统 DPI 缩放）。
/// 返回 (x, y, w, h)；非 Windows 返回大屏默认值。
#[cfg(windows)]
pub fn work_area() -> (f32, f32, f32, f32) {
    use windows::Win32::Foundation::RECT;
    use windows::Win32::UI::WindowsAndMessaging::{
        GetSystemMetrics, SystemParametersInfoW, SM_CXSCREEN, SM_CYSCREEN, SPI_GETWORKAREA,
        SYSTEM_PARAMETERS_INFO_UPDATE_FLAGS,
    };
    let mut rect = RECT::default();
    let ok = unsafe {
        SystemParametersInfoW(
            SPI_GETWORKAREA,
            0,
            Some(&mut rect as *mut RECT as *mut core::ffi::c_void),
            SYSTEM_PARAMETERS_INFO_UPDATE_FLAGS(0),
        )
    }
    .is_ok();
    let (x, y, w, h) = if ok && rect.right > rect.left {
        (
            rect.left as f32,
            rect.top as f32,
            (rect.right - rect.left) as f32,
            (rect.bottom - rect.top) as f32,
        )
    } else {
        (
            0.0,
            0.0,
            unsafe { GetSystemMetrics(SM_CXSCREEN) } as f32,
            unsafe { GetSystemMetrics(SM_CYSCREEN) } as f32,
        )
    };
    // 系统 DPI（manifest 为 System DPI aware，坐标是物理像素）
    let dpi = unsafe {
        windows::Win32::UI::HiDpi::GetDpiForSystem()
    } as f32;
    let scale = if dpi > 0.0 { dpi / 96.0 } else { 1.0 };
    (x / scale, y / scale, w / scale, h / scale)
}

#[cfg(not(windows))]
pub fn work_area() -> (f32, f32, f32, f32) {
    (0.0, 0.0, 1920.0, 1040.0)
}
