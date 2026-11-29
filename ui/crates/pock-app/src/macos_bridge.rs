//! Native macOS FFI bridge for GPU GLSL shaders (OpenGL 3.2 Core FBO)
//! and embedded Plex-grade Cinema Player / PDFView / NSImageView lightbox portals.

#[cfg(target_os = "macos")]
mod imp {
    use std::ffi::{CStr, CString};
    use std::os::raw::{c_char, c_double, c_float, c_int};
    use std::sync::Arc;

    unsafe extern "C" {
        fn pock_gl_shader_compile(user_glsl: *const c_char, err_buf: *mut c_char, err_cap: c_int) -> c_int;
        fn pock_gl_shader_render(
            w: c_int,
            h: c_int,
            time_sec: c_float,
            ar: c_float,
            ag: c_float,
            ab: c_float,
            br: c_float,
            bg: c_float,
            bb: c_float,
            is_dark: c_int,
            out_rgba: *mut u8,
            out_len: c_int,
        ) -> c_int;
        fn pock_portal_mount_ex(
            kind: *const c_char,
            url: *const c_char,
            token: *const c_char,
            title: *const c_char,
            meta_json: *const c_char,
            left: c_float,
            top: c_float,
            width: c_float,
            height: c_float,
        );
        fn pock_portal_control(cmd: *const c_char, val: c_double);
        fn pock_portal_seek(seconds: c_double);
        fn pock_portal_poll_action() -> c_int;
        fn pock_portal_unmount();
    }

    pub fn shader_compile(src: &str) -> Result<(), String> {
        let Ok(csrc) = CString::new(src) else {
            return Err("Shader source contains NUL byte".into());
        };
        let mut err_buf = vec![0u8; 1024];
        let rc = unsafe {
            pock_gl_shader_compile(
                csrc.as_ptr(),
                err_buf.as_mut_ptr() as *mut c_char,
                err_buf.len() as c_int,
            )
        };
        if rc == 0 {
            Ok(())
        } else {
            let msg = unsafe { CStr::from_ptr(err_buf.as_ptr() as *const c_char) }
                .to_string_lossy()
                .trim()
                .to_string();
            Err(if msg.is_empty() { "GLSL compile error".into() } else { msg })
        }
    }

    pub fn shader_render(
        w: u32,
        h: u32,
        time_sec: f32,
        accent: [f32; 3],
        bg: [f32; 3],
        is_dark: bool,
    ) -> Option<Arc<gpui::RenderImage>> {
        let len = (w as usize).checked_mul(h as usize)?.checked_mul(4)?;
        let mut buf = vec![0u8; len];
        let rc = unsafe {
            pock_gl_shader_render(
                w as c_int,
                h as c_int,
                time_sec,
                accent[0],
                accent[1],
                accent[2],
                bg[0],
                bg[1],
                bg[2],
                if is_dark { 1 } else { 0 },
                buf.as_mut_ptr(),
                len as c_int,
            )
        };
        if rc != 0 {
            return None;
        }
        let img = image::RgbaImage::from_raw(w, h, buf)?;
        Some(Arc::new(gpui::RenderImage::new(smallvec::smallvec![
            image::Frame::new(img)
        ])))
    }

    pub fn portal_mount(
        kind: &str,
        url: &str,
        token: &str,
        title: &str,
        left: f32,
        top: f32,
        width: f32,
        height: f32,
    ) {
        portal_mount_ex(kind, url, token, title, "{}", left, top, width, height);
    }

    pub fn portal_mount_ex(
        kind: &str,
        url: &str,
        token: &str,
        title: &str,
        meta_json: &str,
        left: f32,
        top: f32,
        width: f32,
        height: f32,
    ) {
        let Ok(ck) = CString::new(kind) else { return };
        let Ok(cu) = CString::new(url) else { return };
        let Ok(ct) = CString::new(token) else { return };
        let Ok(ctitle) = CString::new(title) else { return };
        let Ok(cmeta) = CString::new(meta_json) else { return };
        unsafe {
            pock_portal_mount_ex(
                ck.as_ptr(),
                cu.as_ptr(),
                ct.as_ptr(),
                ctitle.as_ptr(),
                cmeta.as_ptr(),
                left,
                top,
                width,
                height,
            );
        }
    }

    pub fn portal_control(cmd: &str, val: f64) {
        if let Ok(cc) = CString::new(cmd) {
            unsafe { pock_portal_control(cc.as_ptr(), val); }
        }
    }

    pub fn portal_seek(seconds: f64) {
        unsafe { pock_portal_seek(seconds); }
    }

    pub fn portal_poll_action() -> i32 {
        unsafe { pock_portal_poll_action() }
    }

    pub fn portal_unmount() {
        unsafe { pock_portal_unmount(); }
    }
}

#[cfg(not(target_os = "macos"))]
mod imp {
    use std::sync::Arc;
    pub fn shader_compile(_src: &str) -> Result<(), String> { Ok(()) }
    pub fn shader_render(_: u32, _: u32, _: f32, _: [f32; 3], _: [f32; 3], _: bool) -> Option<Arc<gpui::RenderImage>> { None }
    pub fn portal_mount(_: &str, _: &str, _: &str, _: &str, _: f32, _: f32, _: f32, _: f32) {}
    pub fn portal_mount_ex(_: &str, _: &str, _: &str, _: &str, _: &str, _: f32, _: f32, _: f32, _: f32) {}
    pub fn portal_control(_: &str, _: f64) {}
    pub fn portal_seek(_: f64) {}
    pub fn portal_poll_action() -> i32 { 0 }
    pub fn portal_unmount() {}
}

pub use imp::*;
