use std::path::PathBuf;
use std::process::Command;

fn main() {
    println!("cargo:rerun-if-changed=macos/pock_macos_bridge.m");

    let target_os = std::env::var("CARGO_CFG_TARGET_OS").unwrap_or_default();
    if target_os != "macos" {
        return;
    }

    let out_dir = PathBuf::from(std::env::var("OUT_DIR").expect("OUT_DIR"));
    let obj_path = out_dir.join("pock_macos_bridge.o");
    let lib_path = out_dir.join("libpock_macos_bridge.a");

    let status = Command::new("xcrun")
        .args([
            "clang",
            "-c",
            "-fobjc-arc",
            "-O2",
            "-x",
            "objective-c",
            "macos/pock_macos_bridge.m",
            "-o",
        ])
        .arg(&obj_path)
        .status()
        .expect("failed to run xcrun clang");
    assert!(status.success(), "clang failed to compile macos/pock_macos_bridge.m");

    let status = Command::new("ar")
        .args(["rcs"])
        .arg(&lib_path)
        .arg(&obj_path)
        .status()
        .expect("failed to run ar");
    assert!(status.success(), "ar failed to archive libpock_macos_bridge.a");

    println!("cargo:rustc-link-search=native={}", out_dir.display());
    println!("cargo:rustc-link-lib=static=pock_macos_bridge");
    for fw in [
        "Cocoa",
        "OpenGL",
        "AVKit",
        "AVFoundation",
        "CoreMedia",
        "PDFKit",
        "QuartzCore",
    ] {
        println!("cargo:rustc-link-lib=framework={fw}");
    }
}
