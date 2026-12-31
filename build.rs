//! Windows 目标嵌入图标 + manifest（llvm-mingw windres）；其它目标跳过。
use std::path::PathBuf;
use std::process::Command;

fn main() {
    println!("cargo:rerun-if-changed=assets/icon.ico");
    println!("cargo:rerun-if-changed=assets/app.manifest");
    let target = std::env::var("TARGET").unwrap_or_default();
    if !target.contains("windows") || !target.contains("gnu") {
        return;
    }
    let out = PathBuf::from(std::env::var("OUT_DIR").unwrap());
    let manifest_dir = PathBuf::from(std::env::var("CARGO_MANIFEST_DIR").unwrap());
    let icon = manifest_dir.join("assets/icon.ico");
    let manifest = manifest_dir.join("assets/app.manifest");
    let rc = out.join("app.rc");
    let rc_text = format!(
        "1 ICON \"{}\"\n1 24 \"{}\"\n",
        icon.display().to_string().replace('\\', "/"),
        manifest.display().to_string().replace('\\', "/")
    );
    std::fs::write(&rc, rc_text).unwrap();
    let obj = out.join("app_res.o");
    let windres = ["x86_64-w64-mingw32-windres", "llvm-windres"]
        .iter()
        .find(|c| Command::new(c).arg("--version").output().is_ok());
    let Some(windres) = windres else {
        println!("cargo:warning=未找到 windres，跳过图标嵌入");
        return;
    };
    let status = Command::new(windres)
        .arg(&rc)
        .arg("-O")
        .arg("coff")
        .arg("-o")
        .arg(&obj)
        .status()
        .unwrap();
    assert!(status.success(), "windres 编译资源失败");
    println!("cargo:rustc-link-arg={}", obj.display());
}
