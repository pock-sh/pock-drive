//! Pock Drive Native Desktop App (macOS Metal / Linux Vulkan / Windows DX12 GPUI + Integrated Virtual Disk Mount).

fn main() {
    #[cfg(not(target_family = "wasm"))]
    pock_app::updater::cleanup_old_binary();

    let args: Vec<String> = std::env::args().collect();
    for i in 0..args.len() {
        if args[i] == "--version" || args[i] == "-v" {
            println!("pock-desktop {}", pock_app::updater::APP_VERSION);
            return;
        }
        if args[i] == "--server" && i + 1 < args.len() {
            unsafe {
                std::env::set_var("POCK_SERVER_URL", &args[i + 1]);
            }
        }
    }
    #[cfg(not(target_family = "wasm"))]
    pock_app::run_native();
}
