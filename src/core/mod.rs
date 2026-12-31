//! 核心逻辑（与 GUI 无关，可单测）：从 Go 版 main.go/inject.go/iso.go/
//! smallinitrd.go/cpio.go 直译，行为保持一致，注释保留实测教训。
pub mod config;
pub mod download;
pub mod initrd;
pub mod iso;
pub mod version;

pub use config::*;
pub use iso::{inject_files, prepare_iso, validate_pve_iso};
pub use version::*;

pub const WORK_DIR: &str = r"C:\pve-install";
pub const PROJECT_URL: &str = "https://github.com/laopan2020/windows-to-pve-installer";
pub const LATEST_RELEASE_API: &str =
    "https://api.github.com/repos/laopan2020/windows-to-pve-installer/releases/latest";
/// 版本号：构建时 PVE_VERSION=v1.2.0 cargo build 注入，默认 dev。
pub const VERSION: &str = match option_env!("PVE_VERSION") {
    Some(v) => v,
    None => "dev",
};

pub type LogFn<'a> = &'a mut dyn FnMut(String);

/// ureq Agent：Windows 必须显式指定 native-tls（Schannel），否则默认
/// provider 是 Rustls、feature 没开就报 "provider Rustls requires
/// feature: rustls"（2026-12-31 真机）。Linux 开发机用 rustls。
pub fn http_agent() -> ureq::config::ConfigBuilder<ureq::typestate::AgentScope> {
    let b = ureq::Agent::config_builder();
    #[cfg(windows)]
    let b = b.tls_config(
        ureq::tls::TlsConfig::builder()
            .provider(ureq::tls::TlsProvider::NativeTls)
            .build(),
    );
    b
}
