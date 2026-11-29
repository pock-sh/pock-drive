//! Zero-Config LAN Device Radar, AirDrop-Style Direct Post-Quantum LAN Transfers,
//! and Smart LAN Fast-Path Server Auto-Detection.
//!
//! Protocol:
//! - Discovery: UDP multicast `239.255.77.77:41920` + local broadcast every 2.5s.
//!   Works completely offline (no internet needed) across macOS, Linux, and Windows.
//! - Direct LAN Transfer: Direct TCP (`POCKLAN1` framing) using `pock-core`
//!   X-Wing (ML-KEM-768 + X25519) session key exchange + 256 KB chunked XChaCha20-Poly1305.
//! - Smart LAN Fast-Path: Matches discovered `kind="server"` beacons against your active
//!   Drive server (`server_id` or `public_url`) to offer 1-click local Gigabit routing
//!   (`http://<lan_ip>:<port>`) bypassing Cloudflare/WAN hairpins!

use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LanPeer {
    pub device_id: String,
    pub kind: String, // "desktop" | "server"
    pub name: String,
    pub os: String,
    pub ip: String,
    pub tcp_port: u16,
    pub lan_http_port: u16,
    pub lan_sftp_port: u16,
    pub public_url: String,
    pub server_id: String,
    pub kem_pubkey_hex: String,
    pub rtt_ms: Option<f32>,
    pub last_seen_secs_ago: u64,
}

#[derive(Clone, Debug, Default)]
pub struct IncomingLanOffer {
    pub session_id: String,
    pub sender_name: String,
    pub sender_ip: String,
    pub file_name: String,
    pub file_size: u64,
}

#[derive(Clone, Debug, Default)]
pub struct LanTransferProgress {
    pub active: bool,
    pub role: String, // "send" | "receive"
    pub peer_name: String,
    pub file_name: String,
    pub bytes_done: u64,
    pub bytes_total: u64,
    pub mb_per_sec: f32,
    pub status: String,
    pub saved_path: Option<String>,
    pub error: Option<String>,
}

#[derive(Clone, Debug, Default)]
pub struct LanSnapshot {
    pub running: bool,
    pub local_device_name: String,
    pub local_device_id: String,
    pub local_tcp_port: u16,
    pub phone_drop_url: String,
    pub qr_size: usize,
    pub qr_modules: Vec<bool>,
    pub peers: Vec<LanPeer>,
    pub web_peers: Vec<pock_api::NearbyBrowserPeer>,
    pub web_offers: Vec<pock_api::NearbyBrowserOffer>,
    pub incoming_offers: Vec<IncomingLanOffer>,
    pub transfer: LanTransferProgress,
    pub auto_accept: bool,
}

#[cfg(target_family = "wasm")]
pub fn start_lan_radar() {}

#[cfg(target_family = "wasm")]
pub fn poll_snapshot() -> LanSnapshot {
    LanSnapshot::default()
}

#[cfg(target_family = "wasm")]
pub fn set_auto_accept(_on: bool) {}

#[cfg(target_family = "wasm")]
pub fn respond_incoming_offer(_session_id: &str, _accept: bool) {}

#[cfg(target_family = "wasm")]
pub fn pick_and_send_to_peer(_peer: LanPeer) -> Result<(), String> {
    Err("Direct LAN Radar requires the native Pock Drive desktop app".into())
}

#[cfg(target_family = "wasm")]
pub fn clear_transfer_banner() {}

#[cfg(target_family = "wasm")]
pub fn rotate_phone_drop_token() {}
#[cfg(target_family = "wasm")]
pub fn update_nearby_auth(_base_url: String, _bearer: String) {}
#[cfg(target_family = "wasm")]
pub fn pick_and_send_to_web_peer(_peer: pock_api::NearbyBrowserPeer) -> Result<(), String> { Err("web".into()) }
#[cfg(target_family = "wasm")]
pub fn accept_web_relay_offer(_offer: pock_api::NearbyBrowserOffer) {}
#[cfg(target_family = "wasm")]
pub fn dismiss_web_relay_offer(_offer_id: &str) {}

#[cfg(not(target_family = "wasm"))]
mod native {
    use super::{IncomingLanOffer, LanPeer, LanSnapshot, LanTransferProgress};
    use pock_core::kem::{kem_generate, KemPublic, KemSecret};
    use pock_core::p2p::{p2p_accept_session, p2p_initiate_session, p2p_open_chunk, p2p_seal_chunk};
    use serde::{Deserialize, Serialize};
    use std::collections::HashMap;
    use std::io::{Read, Write};
    use std::net::{Ipv4Addr, SocketAddr, SocketAddrV4, TcpListener, TcpStream, UdpSocket};
    use std::path::PathBuf;
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::{Arc, Condvar, Mutex, OnceLock};
    use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

    const MULTICAST_IP: Ipv4Addr = Ipv4Addr::new(239, 255, 77, 77);
    const DISCOVERY_PORT: u16 = 41920;
    const CHUNK_SIZE: usize = 256 * 1024;

    #[derive(Serialize, Deserialize)]
    struct WireBeacon {
        v: u8,
        kind: String,
        device_id: String,
        name: String,
        os: String,
        #[serde(default)]
        tcp_port: u16,
        #[serde(default)]
        lan_http_port: u16,
        #[serde(default)]
        lan_sftp_port: u16,
        #[serde(default)]
        public_url: String,
        #[serde(default)]
        server_id: String,
        #[serde(default)]
        kem_pubkey_hex: String,
    }

    #[derive(Serialize, Deserialize)]
    struct OfferHeader {
        session_id: String,
        sender_name: String,
        file_name: String,
        file_size: u64,
        kem_ct_hex: String,
    }

    struct PendingOfferGate {
        offer: IncomingLanOffer,
        decision: Arc<(Mutex<Option<bool>>, Condvar)>,
    }

    struct PeerEntry {
        peer: LanPeer,
        last_seen: Instant,
    }

    struct RadarCore {
        device_id: String,
        device_name: String,
        tcp_port: u16,
        http_port: u16,
        http_token: String,
        phone_drop_url: String,
        qr_size: usize,
        qr_modules: Vec<bool>,
        kem_sec: KemSecret,
        kem_pub_bytes: Vec<u8>,
        auth_base_url: String,
        auth_bearer: String,
        peers: HashMap<String, PeerEntry>,
        web_peers: Vec<pock_api::NearbyBrowserPeer>,
        web_offers: Vec<pock_api::NearbyBrowserOffer>,
        pending: Vec<PendingOfferGate>,
        transfer: LanTransferProgress,
    }

    static STARTED: AtomicBool = AtomicBool::new(false);
    static AUTO_ACCEPT: AtomicBool = AtomicBool::new(false);
    static CORE: OnceLock<Arc<Mutex<RadarCore>>> = OnceLock::new();

    fn hex_encode(bytes: &[u8]) -> String {
        const HEX: &[u8; 16] = b"0123456789abcdef";
        let mut s = String::with_capacity(bytes.len() * 2);
        for &b in bytes {
            s.push(HEX[(b >> 4) as usize] as char);
            s.push(HEX[(b & 0xf) as usize] as char);
        }
        s
    }

    fn hex_decode(s: &str) -> Result<Vec<u8>, String> {
        let b = s.as_bytes();
        if b.len() % 2 != 0 {
            return Err("odd hex".into());
        }
        let val = |c: u8| -> Result<u8, String> {
            match c {
                b'0'..=b'9' => Ok(c - b'0'),
                b'a'..=b'f' => Ok(c - b'a' + 10),
                b'A'..=b'F' => Ok(c - b'A' + 10),
                _ => Err("bad hex".into()),
            }
        };
        let mut out = Vec::with_capacity(b.len() / 2);
        for i in (0..b.len()).step_by(2) {
            out.push((val(b[i])? << 4) | val(b[i + 1])?);
        }
        Ok(out)
    }

    fn detect_device_name() -> String {
        #[cfg(target_os = "macos")]
        {
            if let Ok(out) = std::process::Command::new("/usr/sbin/scutil")
                .args(["--get", "ComputerName"])
                .output()
            {
                let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
                if !s.is_empty() {
                    return s;
                }
            }
        }
        if let Ok(out) = std::process::Command::new("hostname").output() {
            let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
            if !s.is_empty() {
                return s.split('.').next().unwrap_or(&s).to_string();
            }
        }
        std::env::var("COMPUTERNAME")
            .or_else(|_| std::env::var("USER"))
            .unwrap_or_else(|_| "Pock Desktop".into())
    }

    fn downloads_dir() -> PathBuf {
        #[cfg(target_os = "windows")]
        let home = std::env::var("USERPROFILE").unwrap_or_else(|_| "C:\\Users\\Public".into());
        #[cfg(not(target_os = "windows"))]
        let home = std::env::var("HOME").unwrap_or_else(|_| "/tmp".into());
        let d = PathBuf::from(home).join("Downloads");
        let _ = std::fs::create_dir_all(&d);
        d
    }

    fn secure_random_hex_128() -> String {
        // Generate 128-bit CSPRNG token from X-Wing keygen OS entropy
        let (_, pubk) = kem_generate();
        let bytes = pubk.as_bytes();
        hex_encode(&bytes[..16.min(bytes.len())])
    }

    fn const_time_eq(a: &[u8], b: &[u8]) -> bool {
        if a.len() != b.len() {
            return false;
        }
        let mut diff: u8 = 0;
        for (x, y) in a.iter().zip(b.iter()) {
            diff |= x ^ y;
        }
        diff == 0
    }

    fn html_escape(s: &str) -> String {
        let mut out = String::with_capacity(s.len());
        for c in s.chars() {
            match c {
                '&' => out.push_str("&amp;"),
                '<' => out.push_str("&lt;"),
                '>' => out.push_str("&gt;"),
                '"' => out.push_str("&quot;"),
                '\'' => out.push_str("&#39;"),
                '`' => out.push_str("&#96;"),
                _ if c.is_control() => {}
                _ => out.push(c),
            }
        }
        out
    }

    fn unique_save_path(file_name: &str) -> PathBuf {
        let leaf = file_name
            .rsplit(|c| c == '/' || c == '\\')
            .next()
            .unwrap_or("pock-drop.bin")
            .chars()
            .filter(|c| !c.is_control() && *c != '\0')
            .collect::<String>();
        let trimmed = leaf.trim().trim_start_matches('.');
        let safe_str: String = if trimmed.is_empty() || trimmed == "." || trimmed == ".." {
            "pock-drop.bin".into()
        } else {
            trimmed.chars().take(180).collect()
        };
        let clean = safe_str.as_str();
        let base = downloads_dir();
        let cand = base.join(clean);
        if !cand.exists() {
            return cand;
        }
        let stem = cand.file_stem().and_then(|s| s.to_str()).unwrap_or("pock-drop");
        let ext = cand.extension().and_then(|s| s.to_str()).unwrap_or("");
        for i in 1..1000 {
            let next = if ext.is_empty() {
                base.join(format!("{stem} ({i})"))
            } else {
                base.join(format!("{stem} ({i}).{ext}"))
            };
            if !next.exists() {
                return next;
            }
        }
        cand
    }

    fn measure_tcp_rtt(ip: &str, port: u16) -> Option<f32> {
        if port == 0 {
            return None;
        }
        let addr: SocketAddr = format!("{ip}:{port}").parse().ok()?;
        let t0 = Instant::now();
        if TcpStream::connect_timeout(&addr, Duration::from_millis(350)).is_ok() {
            Some(t0.elapsed().as_secs_f32() * 1000.0)
        } else {
            None
        }
    }

    fn detect_lan_ipv4() -> Option<Ipv4Addr> {
        for probe in ["1.1.1.1:80", "192.168.1.1:80", "10.0.0.1:80"] {
            if let Ok(s) = UdpSocket::bind("0.0.0.0:0") {
                if s.connect(probe).is_ok() {
                    if let Ok(SocketAddr::V4(v4)) = s.local_addr() {
                        let ip = *v4.ip();
                        if !ip.is_loopback() && !ip.is_unspecified() {
                            return Some(ip);
                        }
                    }
                }
            }
        }
        None
    }

    fn bind_discovery_socket() -> std::io::Result<UdpSocket> {
        let sock = UdpSocket::bind(SocketAddrV4::new(Ipv4Addr::UNSPECIFIED, DISCOVERY_PORT))
            .or_else(|_| UdpSocket::bind(SocketAddrV4::new(Ipv4Addr::UNSPECIFIED, 0)))?;
        let _ = sock.set_broadcast(true);
        let _ = sock.join_multicast_v4(&MULTICAST_IP, &Ipv4Addr::UNSPECIFIED);
        if let Some(lan_ip) = detect_lan_ipv4() {
            let _ = sock.join_multicast_v4(&MULTICAST_IP, &lan_ip);
        }
        let _ = sock.set_multicast_loop_v4(true);
        let _ = sock.set_read_timeout(Some(Duration::from_millis(600)));
        Ok(sock)
    }

    pub fn start_lan_radar() {
        if STARTED.swap(true, Ordering::SeqCst) {
            return;
        }
        let listener = match TcpListener::bind("0.0.0.0:0") {
            Ok(l) => l,
            Err(_) => return,
        };
        let tcp_port = listener.local_addr().map(|a| a.port()).unwrap_or(0);
        let (kem_sec, kem_pub) = kem_generate();
        let kem_pub_bytes = kem_pub.as_bytes().to_vec();
        let dev_name = detect_device_name();
        let seed_ns = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(1);
        let dev_id = format!("pock-dev-{:x}-{}", std::process::id(), (seed_ns & 0xffff_ffff) as u32);

        let http_listener = TcpListener::bind("0.0.0.0:0").ok();
        let http_port = http_listener
            .as_ref()
            .and_then(|l| l.local_addr().ok())
            .map(|a| a.port())
            .unwrap_or(0);
        let http_token = secure_random_hex_128();
        let lan_ip_str = detect_lan_ipv4()
            .map(|ip| ip.to_string())
            .unwrap_or_else(|| "127.0.0.1".into());
        let phone_drop_url = if http_port > 0 {
            format!("http://{lan_ip_str}:{http_port}/drop/{http_token}")
        } else {
            String::new()
        };
        let (qr_size, qr_modules) = encode_qr_matrix(&phone_drop_url);

        let core = Arc::new(Mutex::new(RadarCore {
            device_id: dev_id.clone(),
            device_name: dev_name.clone(),
            tcp_port,
            http_port,
            http_token,
            phone_drop_url,
            qr_size,
            qr_modules,
            kem_sec,
            kem_pub_bytes,
            auth_base_url: String::new(),
            auth_bearer: String::new(),
            peers: HashMap::new(),
            web_peers: Vec::new(),
            web_offers: Vec::new(),
            pending: Vec::new(),
            transfer: LanTransferProgress::default(),
        }));
        let _ = CORE.set(Arc::clone(&core));

        // Thread 5: Unified Nearby Presence Heartbeat (Desktop App <-> Phone Browsers)
        let core_hb = Arc::clone(&core);
        std::thread::spawn(move || loop {
            std::thread::sleep(Duration::from_millis(2500));
            let (base, tok, dev_id, dev_name, kem_pub_b64) = {
                let st = core_hb.lock().unwrap();
                (
                    st.auth_base_url.clone(),
                    st.auth_bearer.clone(),
                    st.device_id.clone(),
                    st.device_name.clone(),
                    crate::p2p_crypto::b64url_encode(&st.kem_pub_bytes),
                )
            };
            if base.is_empty() {
                continue;
            }
            let url = format!("{}/api/v1/p2p/nearby/heartbeat", base.trim_end_matches('/'));
            let body = serde_json::json!({
                "device_id": dev_id,
                "kind": "desktop",
                "name": dev_name,
                "os": std::env::consts::OS,
                "browser": "Desktop App",
                "kem_pub_b64": kem_pub_b64,
            });
            let mut req = pock_api::native_agent().post(&url).set("X-Drive-Request", "1");
            if !tok.is_empty() {
                req = req.set("Authorization", &format!("Bearer {tok}"));
            }
            if let Ok(resp) = req.send_json(body) {
                if let Ok(parsed) = resp.into_json::<pock_api::NearbyBrowserState>() {
                    let mut st = core_hb.lock().unwrap();
                    st.web_peers = parsed.peers;
                    st.web_offers = parsed.offers;
                }
            }
        });

        // Thread 4: Phone <-> Mac Direct LAN HTTP Drop Receiver (capped at 8 concurrent connections)
        if let Some(hl) = http_listener {
            let core_http = Arc::clone(&core);
            let active_http = Arc::new(std::sync::atomic::AtomicUsize::new(0));
            std::thread::spawn(move || {
                for stream in hl.incoming().flatten() {
                    if active_http.load(Ordering::SeqCst) >= 8 {
                        drop(stream);
                        continue;
                    }
                    active_http.fetch_add(1, Ordering::SeqCst);
                    let c = Arc::clone(&core_http);
                    let cnt = Arc::clone(&active_http);
                    std::thread::spawn(move || {
                        handle_phone_http_drop(stream, c);
                        cnt.fetch_sub(1, Ordering::SeqCst);
                    });
                }
            });
        }

        // Thread 1: Direct LAN PQ TCP receiver
        let core_tcp = Arc::clone(&core);
        std::thread::spawn(move || {
            for stream in listener.incoming().flatten() {
                let c = Arc::clone(&core_tcp);
                std::thread::spawn(move || handle_incoming_drop(stream, c));
            }
        });

        // Thread 2: UDP Multicast/Broadcast Receiver
        let core_rx = Arc::clone(&core);
        let my_id_rx = dev_id.clone();
        std::thread::spawn(move || {
            let Ok(sock) = bind_discovery_socket() else { return };
            let mut buf = [0u8; 4096];
            loop {
                match sock.recv_from(&mut buf) {
                    Ok((n, src)) => {
                        if let Ok(b) = serde_json::from_slice::<WireBeacon>(&buf[..n]) {
                            if b.device_id == my_id_rx || b.device_id.is_empty() {
                                continue;
                            }
                            let ip = src.ip().to_string();
                            let probe_port = if b.kind == "server" { b.lan_http_port } else { b.tcp_port };
                            let need_rtt = {
                                let st = core_rx.lock().unwrap();
                                st.peers.get(&b.device_id).and_then(|e| e.peer.rtt_ms).is_none()
                            };
                            let rtt = if need_rtt { measure_tcp_rtt(&ip, probe_port) } else { None };
                            let mut st = core_rx.lock().unwrap();
                            let prev_rtt = st.peers.get(&b.device_id).and_then(|e| e.peer.rtt_ms);
                            st.peers.insert(
                                b.device_id.clone(),
                                PeerEntry {
                                    peer: LanPeer {
                                        device_id: b.device_id,
                                        kind: b.kind,
                                        name: b.name,
                                        os: b.os,
                                        ip,
                                        tcp_port: b.tcp_port,
                                        lan_http_port: b.lan_http_port,
                                        lan_sftp_port: b.lan_sftp_port,
                                        public_url: b.public_url,
                                        server_id: b.server_id,
                                        kem_pubkey_hex: b.kem_pubkey_hex,
                                        rtt_ms: rtt.or(prev_rtt),
                                        last_seen_secs_ago: 0,
                                    },
                                    last_seen: Instant::now(),
                                },
                            );
                        }
                    }
                    Err(_) => {
                        // Prune peers silent for > 12s
                        let mut st = core_rx.lock().unwrap();
                        st.peers.retain(|_, v| v.last_seen.elapsed() < Duration::from_secs(12));
                    }
                }
            }
        });

        // Thread 3: UDP Multicast/Broadcast Announcer (every 2.5s, tiny <200B unfragmented packet)
        std::thread::spawn(move || {
            let Ok(tx) = UdpSocket::bind("0.0.0.0:0") else { return };
            let _ = tx.set_broadcast(true);
            let mcast_dst = SocketAddrV4::new(MULTICAST_IP, DISCOVERY_PORT);
            let bcast_dst = SocketAddrV4::new(Ipv4Addr::BROADCAST, DISCOVERY_PORT);
            let beacon = WireBeacon {
                v: 1,
                kind: "desktop".into(),
                device_id: dev_id,
                name: dev_name,
                os: std::env::consts::OS.into(),
                tcp_port,
                lan_http_port: 0,
                lan_sftp_port: 0,
                public_url: String::new(),
                server_id: String::new(),
                kem_pubkey_hex: String::new(),
            };
            let payload = serde_json::to_vec(&beacon).unwrap_or_default();
            loop {
                if let Some(lan_ip) = detect_lan_ipv4() {
                    let o = lan_ip.octets();
                    let subnet_bcast = SocketAddrV4::new(Ipv4Addr::new(o[0], o[1], o[2], 255), DISCOVERY_PORT);
                    let _ = tx.send_to(&payload, subnet_bcast);
                }
                let _ = tx.send_to(&payload, mcast_dst);
                let _ = tx.send_to(&payload, bcast_dst);
                std::thread::sleep(Duration::from_millis(2500));
            }
        });
    }

    fn read_frame(s: &mut TcpStream) -> std::io::Result<Vec<u8>> {
        let mut len_b = [0u8; 4];
        s.read_exact(&mut len_b)?;
        let len = u32::from_be_bytes(len_b) as usize;
        if len > 16 * 1024 * 1024 {
            return Err(std::io::Error::new(std::io::ErrorKind::InvalidData, "frame too large"));
        }
        let mut buf = vec![0u8; len];
        s.read_exact(&mut buf)?;
        Ok(buf)
    }

    fn write_frame(s: &mut TcpStream, data: &[u8]) -> std::io::Result<()> {
        let len = data.len() as u32;
        s.write_all(&len.to_be_bytes())?;
        s.write_all(data)?;
        Ok(())
    }

    fn handle_incoming_drop(mut stream: TcpStream, core: Arc<Mutex<RadarCore>>) {
        let _ = stream.set_nodelay(true);
        let _ = stream.set_read_timeout(Some(Duration::from_secs(90)));
        let sender_ip = stream.peer_addr().map(|a| a.ip().to_string()).unwrap_or_default();

        let mut magic = [0u8; 8];
        if stream.read_exact(&mut magic).is_err() || &magic != b"POCKLAN1" {
            return;
        }
        // Send our X-Wing PQ public key in-band over lossless TCP (keeps UDP beacons tiny <200B!)
        let pub_bytes = core.lock().unwrap().kem_pub_bytes.clone();
        if write_frame(&mut stream, &pub_bytes).is_err() || stream.flush().is_err() {
            return;
        }
        let Ok(hdr_bytes) = read_frame(&mut stream) else { return };
        let Ok(hdr) = serde_json::from_slice::<OfferHeader>(&hdr_bytes) else { return };

        let offer = IncomingLanOffer {
            session_id: hdr.session_id.clone(),
            sender_name: hdr.sender_name.clone(),
            sender_ip,
            file_name: hdr.file_name.clone(),
            file_size: hdr.file_size,
        };

        let accepted = if AUTO_ACCEPT.load(Ordering::Relaxed) {
            true
        } else {
            let gate = Arc::new((Mutex::new(None::<bool>), Condvar::new()));
            {
                let mut st = core.lock().unwrap();
                if st.pending.len() >= 12 {
                    let _ = write_frame(&mut stream, b"DECLINE");
                    return;
                }
                st.pending.push(PendingOfferGate {
                    offer: offer.clone(),
                    decision: Arc::clone(&gate),
                });
            }
            let (lock, cv) = &*gate;
            let mut dec = lock.lock().unwrap();
            let timeout = Duration::from_secs(60);
            let deadline = Instant::now() + timeout;
            while dec.is_none() {
                let rem = deadline.saturating_duration_since(Instant::now());
                if rem.is_zero() {
                    break;
                }
                let (d, _) = cv.wait_timeout(dec, rem).unwrap();
                dec = d;
            }
            let ans = dec.unwrap_or(false);
            let mut st = core.lock().unwrap();
            st.pending.retain(|p| p.offer.session_id != hdr.session_id);
            ans
        };

        if !accepted {
            let _ = write_frame(&mut stream, b"DECLINE");
            let _ = stream.flush();
            return;
        }

        // Decapsulate X-Wing post-quantum session key!
        let kem_ct = match hex_decode(&hdr.kem_ct_hex) {
            Ok(v) => v,
            Err(_) => {
                let _ = write_frame(&mut stream, b"DECLINE");
                return;
            }
        };
        let session_key = {
            let st = core.lock().unwrap();
            match p2p_accept_session(&st.kem_sec, &kem_ct, &hdr.session_id) {
                Ok(k) => k,
                Err(_) => {
                    let _ = write_frame(&mut stream, b"DECLINE");
                    return;
                }
            }
        };

        if write_frame(&mut stream, b"ACCEPT").is_err() || stream.flush().is_err() {
            return;
        }

        let save_path = unique_save_path(&hdr.file_name);
        let Ok(mut out_file) = std::fs::File::create(&save_path) else { return };

        {
            let mut st = core.lock().unwrap();
            st.transfer = LanTransferProgress {
                active: true,
                role: "receive".into(),
                peer_name: hdr.sender_name.clone(),
                file_name: hdr.file_name.clone(),
                bytes_done: 0,
                bytes_total: hdr.file_size,
                mb_per_sec: 0.0,
                status: "Receiving over Direct LAN (X-Wing PQ)...".into(),
                saved_path: None,
                error: None,
            };
        }

        let t0 = Instant::now();
        let mut chunk_idx: u64 = 0;
        let mut done_bytes: u64 = 0;
        loop {
            let mut flag = [0u8; 1];
            if stream.read_exact(&mut flag).is_err() {
                let mut st = core.lock().unwrap();
                st.transfer.active = false;
                st.transfer.error = Some("Connection closed mid-transfer".into());
                return;
            }
            let is_final = flag[0] == 1;
            let Ok(ct) = read_frame(&mut stream) else {
                let mut st = core.lock().unwrap();
                st.transfer.active = false;
                st.transfer.error = Some("Read failed".into());
                return;
            };
            let plain = match p2p_open_chunk(&session_key, &hdr.session_id, chunk_idx, is_final, &ct) {
                Ok(p) => p,
                Err(_) => {
                    let mut st = core.lock().unwrap();
                    st.transfer.active = false;
                    st.transfer.error = Some("PQ AEAD authentication failed".into());
                    return;
                }
            };
            if !plain.is_empty() && out_file.write_all(&plain).is_err() {
                let mut st = core.lock().unwrap();
                st.transfer.active = false;
                st.transfer.error = Some("Disk write failed".into());
                return;
            }
            done_bytes += plain.len() as u64;
            chunk_idx += 1;
            let elapsed = t0.elapsed().as_secs_f32().max(0.01);
            let mbps = (done_bytes as f32 / (1024.0 * 1024.0)) / elapsed;
            if chunk_idx % 4 == 0 || is_final {
                let mut st = core.lock().unwrap();
                st.transfer.bytes_done = done_bytes;
                st.transfer.mb_per_sec = mbps;
            }
            if is_final {
                break;
            }
        }
        let _ = out_file.flush();
        let _ = write_frame(&mut stream, b"OK");
        let _ = stream.flush();

        let elapsed = t0.elapsed().as_secs_f32().max(0.01);
        let mbps = (done_bytes as f32 / (1024.0 * 1024.0)) / elapsed;
        let mut st = core.lock().unwrap();
        st.transfer.active = false;
        st.transfer.bytes_done = done_bytes;
        st.transfer.mb_per_sec = mbps;
        st.transfer.saved_path = Some(save_path.to_string_lossy().to_string());
        st.transfer.status = format!("Saved to {} ({:.1} MB/s)", save_path.display(), mbps);
    }

    fn pick_file_dialog() -> Option<PathBuf> {
        #[cfg(target_os = "macos")]
        {
            let out = std::process::Command::new("/usr/bin/osascript")
                .args(["-e", "POSIX path of (choose file with prompt \"Choose a file to send over Direct LAN\")"])
                .output()
                .ok()?;
            if !out.status.success() {
                return None;
            }
            let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
            return (!s.is_empty()).then(|| PathBuf::from(s));
        }
        #[cfg(target_os = "linux")]
        {
            if let Ok(out) = std::process::Command::new("zenity")
                .args(["--file-selection", "--title=Send File Over Direct LAN"])
                .output()
            {
                if out.status.success() {
                    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
                    if !s.is_empty() {
                        return Some(PathBuf::from(s));
                    }
                }
            }
            return None;
        }
        #[cfg(target_os = "windows")]
        {
            let ps = "Add-Type -AssemblyName System.Windows.Forms; $f = New-Object System.Windows.Forms.OpenFileDialog; if ($f.ShowDialog() -eq 'OK') { $f.FileName }";
            let out = std::process::Command::new("powershell")
                .args(["-NoProfile", "-Command", ps])
                .output()
                .ok()?;
            let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
            return (!s.is_empty()).then(|| PathBuf::from(s));
        }
        #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
        None
    }

    pub fn pick_and_send_to_peer(peer: LanPeer) -> Result<(), String> {
        let Some(core) = CORE.get() else {
            return Err("LAN Radar not started".into());
        };
        let core_bg = Arc::clone(core);
        std::thread::spawn(move || {
            let Some(path) = pick_file_dialog() else {
                return;
            };
            let _ = send_file_to_peer_sync(core_bg, peer, path);
        });
        Ok(())
    }

    fn send_file_to_peer_sync(core: Arc<Mutex<RadarCore>>, peer: LanPeer, path: PathBuf) -> Result<(), String> {
        let meta = std::fs::metadata(&path).map_err(|e| format!("Stat failed: {e}"))?;
        let file_size = meta.len();
        let file_name = path
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or("file.bin")
            .to_string();

        let session_id = format!(
            "lan-{}-{}",
            std::process::id(),
            SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis()).unwrap_or(0)
        );
        let sender_name = core.lock().unwrap().device_name.clone();

        {
            let mut st = core.lock().unwrap();
            st.transfer = LanTransferProgress {
                active: true,
                role: "send".into(),
                peer_name: peer.name.clone(),
                file_name: file_name.clone(),
                bytes_done: 0,
                bytes_total: file_size,
                mb_per_sec: 0.0,
                status: format!("Handshaking PQ key with {}...", peer.name),
                saved_path: None,
                error: None,
            };
        }

        let addr = format!("{}:{}", peer.ip, peer.tcp_port);
        let mut stream = TcpStream::connect_timeout(
            &addr.parse().map_err(|_| "Invalid peer address".to_string())?,
            Duration::from_secs(5),
        )
        .map_err(|e| {
            let mut st = core.lock().unwrap();
            st.transfer.active = false;
            st.transfer.error = Some(format!("Connect failed: {e}"));
            format!("Connect failed: {e}")
        })?;
        let _ = stream.set_nodelay(true);
        let _ = stream.set_read_timeout(Some(Duration::from_secs(70)));

        stream.write_all(b"POCKLAN1").map_err(|e| e.to_string())?;
        stream.flush().map_err(|e| e.to_string())?;

        // Read peer X-Wing PQ public key over TCP
        let pub_bytes = read_frame(&mut stream).map_err(|e| {
            let mut st = core.lock().unwrap();
            st.transfer.active = false;
            st.transfer.error = Some(format!("PQ handshake failed: {e}"));
            e.to_string()
        })?;
        let recip_pub = KemPublic::from_bytes(&pub_bytes).map_err(|e| format!("Bad peer PQ key: {e:?}"))?;
        let (kem_ct, session_key) = p2p_initiate_session(&recip_pub, &session_id);

        {
            let mut st = core.lock().unwrap();
            st.transfer.status = format!("Waiting for {} to accept...", peer.name);
        }

        let hdr = OfferHeader {
            session_id: session_id.clone(),
            sender_name,
            file_name: file_name.clone(),
            file_size,
            kem_ct_hex: hex_encode(&kem_ct),
        };
        let hdr_bytes = serde_json::to_vec(&hdr).unwrap();
        write_frame(&mut stream, &hdr_bytes).map_err(|e| e.to_string())?;
        stream.flush().map_err(|e| e.to_string())?;

        let reply = read_frame(&mut stream).map_err(|e| {
            let mut st = core.lock().unwrap();
            st.transfer.active = false;
            st.transfer.error = Some(format!("No response: {e}"));
            e.to_string()
        })?;
        if reply != b"ACCEPT" {
            let mut st = core.lock().unwrap();
            st.transfer.active = false;
            st.transfer.error = Some(format!("{} declined the transfer", peer.name));
            return Err("Declined".into());
        }

        {
            let mut st = core.lock().unwrap();
            st.transfer.status = format!("Streaming to {} (X-Wing PQ Direct LAN)...", peer.name);
        }

        let mut file = std::fs::File::open(&path).map_err(|e| e.to_string())?;
        let mut buf = vec![0u8; CHUNK_SIZE];
        let t0 = Instant::now();
        let mut sent: u64 = 0;
        let mut chunk_idx: u64 = 0;

        loop {
            let n = file.read(&mut buf).map_err(|e| e.to_string())?;
            let is_final = n == 0 || sent + (n as u64) >= file_size;
            let ct = p2p_seal_chunk(&session_key, &session_id, chunk_idx, is_final, &buf[..n]);
            stream.write_all(&[if is_final { 1 } else { 0 }]).map_err(|e| e.to_string())?;
            write_frame(&mut stream, &ct).map_err(|e| e.to_string())?;
            sent += n as u64;
            chunk_idx += 1;
            let elapsed = t0.elapsed().as_secs_f32().max(0.01);
            let mbps = (sent as f32 / (1024.0 * 1024.0)) / elapsed;
            if chunk_idx % 4 == 0 || is_final {
                let mut st = core.lock().unwrap();
                st.transfer.bytes_done = sent;
                st.transfer.mb_per_sec = mbps;
            }
            if is_final {
                break;
            }
        }
        let _ = stream.flush();
        let _ = read_frame(&mut stream);

        let elapsed = t0.elapsed().as_secs_f32().max(0.01);
        let mbps = (sent as f32 / (1024.0 * 1024.0)) / elapsed;
        let mut st = core.lock().unwrap();
        st.transfer.active = false;
        st.transfer.bytes_done = sent;
        st.transfer.mb_per_sec = mbps;
        st.transfer.status = format!("Sent {} to {} ({:.1} MB/s)", file_name, peer.name, mbps);
        Ok(())
    }

    pub fn set_auto_accept(on: bool) {
        AUTO_ACCEPT.store(on, Ordering::Relaxed);
    }

    pub fn respond_incoming_offer(session_id: &str, accept: bool) {
        let Some(core) = CORE.get() else { return };
        let gate = {
            let st = core.lock().unwrap();
            st.pending
                .iter()
                .find(|p| p.offer.session_id == session_id)
                .map(|p| Arc::clone(&p.decision))
        };
        if let Some(g) = gate {
            let (lock, cv) = &*g;
            *lock.lock().unwrap() = Some(accept);
            cv.notify_all();
        }
    }

    pub fn clear_transfer_banner() {
        if let Some(core) = CORE.get() {
            let mut st = core.lock().unwrap();
            if !st.transfer.active {
                st.transfer = LanTransferProgress::default();
            }
        }
    }

    pub fn poll_snapshot() -> LanSnapshot {
        let Some(core) = CORE.get() else {
            return LanSnapshot::default();
        };
        let st = core.lock().unwrap();
        let mut peers: Vec<LanPeer> = st
            .peers
            .values()
            .filter(|e| e.last_seen.elapsed() < Duration::from_secs(12))
            .map(|e| {
                let mut p = e.peer.clone();
                p.last_seen_secs_ago = e.last_seen.elapsed().as_secs();
                p
            })
            .collect();
        peers.sort_by(|a, b| a.kind.cmp(&b.kind).then(a.name.cmp(&b.name)));
        LanSnapshot {
            running: true,
            local_device_name: st.device_name.clone(),
            local_device_id: st.device_id.clone(),
            local_tcp_port: st.tcp_port,
            phone_drop_url: st.phone_drop_url.clone(),
            qr_size: st.qr_size,
            qr_modules: st.qr_modules.clone(),
            peers,
            web_peers: st.web_peers.clone(),
            web_offers: st.web_offers.clone(),
            incoming_offers: st.pending.iter().map(|p| p.offer.clone()).collect(),
            transfer: st.transfer.clone(),
            auto_accept: AUTO_ACCEPT.load(Ordering::Relaxed),
        }
    }

    fn encode_qr_matrix(text: &str) -> (usize, Vec<bool>) {
        if text.is_empty() {
            return (0, Vec::new());
        }
        match qrcodegen::QrCode::encode_text(text, qrcodegen::QrCodeEcc::Low) {
            Ok(qr) => {
                let sz = qr.size() as usize;
                let mut mods = Vec::with_capacity(sz * sz);
                for y in 0..sz {
                    for x in 0..sz {
                        mods.push(qr.get_module(x as i32, y as i32));
                    }
                }
                (sz, mods)
            }
            Err(_) => (0, Vec::new()),
        }
    }

    pub fn rotate_phone_drop_token() {
        let Some(core) = CORE.get() else { return };
        let mut st = core.lock().unwrap();
        st.http_token = secure_random_hex_128();
        let lan_ip = detect_lan_ipv4().map(|ip| ip.to_string()).unwrap_or_else(|| "127.0.0.1".into());
        if st.http_port > 0 {
            st.phone_drop_url = format!("http://{lan_ip}:{}/drop/{}", st.http_port, st.http_token);
            let (sz, mods) = encode_qr_matrix(&st.phone_drop_url);
            st.qr_size = sz;
            st.qr_modules = mods;
        }
    }

    fn url_decode_simple(s: &str) -> String {
        let bytes = s.as_bytes();
        let mut out = Vec::with_capacity(bytes.len());
        let mut i = 0;
        while i < bytes.len() {
            if bytes[i] == b'%' && i + 2 < bytes.len() {
                if let Ok(hex_str) = std::str::from_utf8(&bytes[i + 1..i + 3]) {
                    if let Ok(v) = u8::from_str_radix(hex_str, 16) {
                        out.push(v);
                        i += 3;
                        continue;
                    }
                }
            } else if bytes[i] == b'+' {
                out.push(b' ');
                i += 1;
                continue;
            }
            out.push(bytes[i]);
            i += 1;
        }
        String::from_utf8_lossy(&out).into_owned()
    }

    fn handle_phone_http_drop(mut stream: TcpStream, core: Arc<Mutex<RadarCore>>) {
        let _ = stream.set_read_timeout(Some(Duration::from_secs(30)));
        let mut req_buf = Vec::with_capacity(4096);
        let mut tmp = [0u8; 2048];
        let header_end = loop {
            match stream.read(&mut tmp) {
                Ok(0) | Err(_) => return,
                Ok(n) => {
                    req_buf.extend_from_slice(&tmp[..n]);
                    if let Some(pos) = req_buf.windows(4).position(|w| w == b"\r\n\r\n") {
                        break pos;
                    }
                    if req_buf.len() > 32 * 1024 {
                        return;
                    }
                }
            }
        };
        let hdr_str = String::from_utf8_lossy(&req_buf[..header_end]).to_string();
        let mut lines = hdr_str.lines();
        let first = lines.next().unwrap_or("");
        let mut parts = first.split_whitespace();
        let method = parts.next().unwrap_or("");
        let target = parts.next().unwrap_or("");
        let (path_only, query_str) = target.split_once('?').unwrap_or((target, ""));

        let mut content_len: u64 = 0;
        let mut has_beam_hdr = false;
        for l in lines {
            if let Some((k, v)) = l.split_once(':') {
                if k.trim().eq_ignore_ascii_case("content-length") {
                    content_len = v.trim().parse().unwrap_or(0);
                } else if k.trim().eq_ignore_ascii_case("x-pock-beam") && v.trim() == "1" {
                    has_beam_hdr = true;
                }
            }
        }

        let (expected_token, raw_dev_name) = {
            let st = core.lock().unwrap();
            (st.http_token.clone(), st.device_name.clone())
        };
        let dev_name = html_escape(&raw_dev_name);
        let drop_prefix = format!("/drop/{expected_token}");
        let drop_prefix_slash = format!("{drop_prefix}/");
        let upload_path = format!("/drop/{expected_token}/upload");

        if method == "GET" && (const_time_eq(path_only.as_bytes(), drop_prefix.as_bytes()) || const_time_eq(path_only.as_bytes(), drop_prefix_slash.as_bytes())) {
            let page = format!(r#"<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover"><title>Pock Beam · {dev}</title>
<style>
*{{box-sizing:border-box}}body{{margin:0;background:#09090B;color:#FAFAFA;font-family:-apple-system,system-ui,sans-serif;padding:24px 16px;min-height:100dvh;display:flex;align-items:center;justify-content:center}}
.card{{width:100%;max-width:420px;background:#0E0E12;border:1px solid #27272A;border-radius:12px;padding:22px;display:flex;flex-direction:column;gap:14px}}
.tag{{display:inline-block;font-family:ui-monospace,monospace;font-size:11px;color:#60A5FA;background:rgba(40,83,255,.15);border:1px solid rgba(40,83,255,.4);padding:3px 8px;border-radius:4px}}
h1{{margin:4px 0 0;font-size:19px}}p{{margin:0;color:#A1A1AA;font-size:13.5px;line-height:1.45}}
.btn{{display:flex;align-items:center;justify-content:center;gap:8px;width:100%;min-height:48px;border-radius:8px;background:#2853FF;color:#fff;font-weight:600;font-size:15px;border:none;cursor:pointer}}
.bar{{height:6px;background:#18181F;border-radius:4px;overflow:hidden;display:none}}.fill{{height:100%;width:0%;background:#2853FF;transition:width .1s}}
#log{{font-family:ui-monospace,monospace;font-size:12px;color:#A1A1AA;white-space:pre-wrap;line-height:1.5}}
</style></head><body><div class="card">
<div><span class="tag">DIRECT GIGABIT LAN BEAM</span><h1>Send to {dev}</h1></div>
<p>Files beam straight over local Wi-Fi into <code>~/Downloads</code> on your Mac — zero internet or cloud upload.</p>
<label class="btn">Choose Photos, Videos, or Files<input id="f" type="file" multiple style="display:none"></label>
<div class="bar" id="bar"><div class="fill" id="fill"></div></div>
<div id="log">Ready on local Wi-Fi.</div></div>
<script>
const f=document.getElementById('f'),bar=document.getElementById('bar'),fill=document.getElementById('fill'),log=document.getElementById('log');
f.onchange=async()=>{{
  const files=[...f.files]; if(!files.length) return;
  bar.style.display='block';
  for(let i=0;i<files.length;i++){{
    const file=files[i]; const t0=performance.now();
    log.textContent=`Sending ${{i+1}}/${{files.length}}: ${{file.name}}...`;
    await new Promise((res,rej)=>{{
      const x=new XMLHttpRequest();
      x.open('POST','{upload}?name='+encodeURIComponent(file.name));x.setRequestHeader('X-Pock-Beam','1');
      x.upload.onprogress=(e)=>{{
        if(e.lengthComputable){{
          const pct=(e.loaded/e.total*100).toFixed(1);
          const mbps=(e.loaded/1048576)/Math.max(0.05,(performance.now()-t0)/1000);
          fill.style.width=pct+'%';
          log.textContent=`${{file.name}} · ${{pct}}% · ${{mbps.toFixed(1)}} MB/s`;
        }}
      }};
      x.onload=()=>x.status<300?res():rej(new Error('HTTP '+x.status));
      x.onerror=()=>rej(new Error('Network error'));
      x.send(file);
    }});
  }}
  fill.style.width='100%';
  log.textContent=`Beamed ${{files.length}} file(s) straight to {dev} ~/Downloads!`;
  f.value='';
}};
</script></body></html>"#, dev = dev_name, upload = upload_path);
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nX-Content-Type-Options: nosniff\r\nX-Frame-Options: DENY\r\nReferrer-Policy: no-referrer\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                page.len()
            );
            let _ = stream.write_all(resp.as_bytes());
            let _ = stream.write_all(page.as_bytes());
            return;
        }

        if method == "POST" && const_time_eq(path_only.as_bytes(), upload_path.as_bytes()) {
            if !has_beam_hdr {
                let _ = stream.write_all(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 9\r\nConnection: close\r\n\r\nForbidden");
                return;
            }
            const MAX_PHONE_DROP_BYTES: u64 = 25 * 1024 * 1024 * 1024; // 25 GB safety cap
            if content_len > MAX_PHONE_DROP_BYTES {
                let _ = stream.write_all(b"HTTP/1.1 413 Payload Too Large\r\nContent-Length: 9\r\nConnection: close\r\n\r\nToo Large");
                return;
            }
            let mut fname = "phone-drop.bin".to_string();
            for kv in query_str.split('&') {
                if let Some((k, v)) = kv.split_once('=') {
                    if k == "name" {
                        let dec = url_decode_simple(v);
                        if !dec.trim().is_empty() {
                            fname = dec;
                        }
                    }
                }
            }
            let save_path = unique_save_path(&fname);
            let Ok(mut out_f) = std::fs::File::create(&save_path) else {
                let _ = stream.write_all(b"HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                return;
            };
            {
                let mut st = core.lock().unwrap();
                st.transfer = LanTransferProgress {
                    active: true,
                    role: "receive".into(),
                    peer_name: "Phone (QR LAN Beam)".into(),
                    file_name: fname.clone(),
                    bytes_done: 0,
                    bytes_total: content_len,
                    mb_per_sec: 0.0,
                    status: "Receiving from Phone over Local Wi-Fi…".into(),
                    saved_path: None,
                    error: None,
                };
            }

            let t0 = Instant::now();
            let already = &req_buf[header_end + 4..];
            let mut written: u64 = 0;
            if !already.is_empty() {
                let take = if content_len > 0 {
                    (already.len() as u64).min(content_len) as usize
                } else {
                    already.len()
                };
                if out_f.write_all(&already[..take]).is_ok() {
                    written += take as u64;
                }
            }
            let _ = stream.set_read_timeout(Some(Duration::from_secs(120)));
            let mut chunk = vec![0u8; 64 * 1024];
            while content_len == 0 || written < content_len {
                let want = if content_len > 0 {
                    ((content_len - written) as usize).min(chunk.len())
                } else {
                    chunk.len()
                };
                match stream.read(&mut chunk[..want]) {
                    Ok(0) => break,
                    Ok(n) => {
                        if out_f.write_all(&chunk[..n]).is_err() {
                            break;
                        }
                        written += n as u64;
                        let dt = t0.elapsed().as_secs_f64().max(0.01);
                        let mbps = (written as f64 / 1_048_576.0) as f32 / dt as f32;
                        let mut st = core.lock().unwrap();
                        st.transfer.bytes_done = written;
                        st.transfer.mb_per_sec = mbps;
                    }
                    Err(_) => break,
                }
            }
            let _ = out_f.flush();
            {
                let mut st = core.lock().unwrap();
                st.transfer.active = false;
                st.transfer.bytes_done = written;
                st.transfer.bytes_total = written.max(content_len);
                st.transfer.saved_path = Some(save_path.to_string_lossy().into_owned());
                st.transfer.status = format!("Saved from Phone → {}", save_path.display());
            }
            let body = r#"{"ok":true}"#;
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            let _ = stream.write_all(resp.as_bytes());
            return;
        }

        let _ = stream.write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 9\r\nConnection: close\r\n\r\nNot Found");
    }


    pub fn update_nearby_auth(base_url: String, bearer: String) {
        let Some(core) = CORE.get() else { return };
        let mut st = core.lock().unwrap();
        st.auth_base_url = base_url;
        st.auth_bearer = bearer;
    }

    pub fn dismiss_web_relay_offer(offer_id: &str) {
        let Some(core) = CORE.get() else { return };
        let (base, tok, dev_id) = {
            let mut st = core.lock().unwrap();
            st.web_offers.retain(|o| o.offer_id != offer_id);
            (st.auth_base_url.clone(), st.auth_bearer.clone(), st.device_id.clone())
        };
        if base.is_empty() {
            return;
        }
        let oid = offer_id.to_string();
        std::thread::spawn(move || {
            let url = format!("{}/api/v1/p2p/nearby/dismiss", base.trim_end_matches('/'));
            let mut req = pock_api::native_agent().post(&url).set("X-Drive-Request", "1");
            if !tok.is_empty() {
                req = req.set("Authorization", &format!("Bearer {tok}"));
            }
            let _ = req.send_json(serde_json::json!({ "offer_id": oid, "device_id": dev_id }));
        });
    }

    pub fn pick_and_send_to_web_peer(peer: pock_api::NearbyBrowserPeer) -> Result<(), String> {
        let Some(core) = CORE.get() else {
            return Err("LAN Radar not started".into());
        };
        let core_bg = Arc::clone(core);
        std::thread::spawn(move || {
            let Some(path) = pick_file_dialog() else { return };
            let _ = send_to_web_peer_sync(core_bg, peer, path);
        });
        Ok(())
    }

    fn send_to_web_peer_sync(core: Arc<Mutex<RadarCore>>, peer: pock_api::NearbyBrowserPeer, path: PathBuf) -> Result<(), String> {
        let (base, tok, dev_id, dev_name) = {
            let st = core.lock().unwrap();
            (st.auth_base_url.clone(), st.auth_bearer.clone(), st.device_id.clone(), st.device_name.clone())
        };
        if base.is_empty() {
            return Err("Sign in required".into());
        }
        let meta = std::fs::metadata(&path).map_err(|e| format!("Stat failed: {e}"))?;
        let file_size = meta.len();
        let file_name = path.file_name().and_then(|s| s.to_str()).unwrap_or("file.bin").to_string();

        let pk_bytes = crate::p2p_crypto::b64url_decode(&peer.kem_pub_b64)?;
        let recip_pub = KemPublic::from_bytes(&pk_bytes).map_err(|e| format!("Bad peer PQ key: {e:?}"))?;
        let session_id = format!("rly-{}", secure_random_hex_128());
        let (kem_ct, session_key) = p2p_initiate_session(&recip_pub, &session_id);
        let kem_ct_b64 = crate::p2p_crypto::b64url_encode(&kem_ct);

        {
            let mut st = core.lock().unwrap();
            st.transfer = LanTransferProgress {
                active: true,
                role: "send".into(),
                peer_name: peer.name.clone(),
                file_name: file_name.clone(),
                bytes_done: 0,
                bytes_total: file_size,
                mb_per_sec: 0.0,
                status: format!("Encrypting (X-Wing PQ) for {}…", peer.name),
                saved_path: None,
                error: None,
            };
        }

        let t0 = Instant::now();
        let raw = std::fs::read(&path).map_err(|e| format!("Read failed: {e}"))?;
        let mut framed = Vec::with_capacity(raw.len() + 4096);
        let total_chunks = (raw.len().max(1)).div_ceil(CHUNK_SIZE);
        for idx in 0..total_chunks {
            let start = idx * CHUNK_SIZE;
            let end = (start + CHUNK_SIZE).min(raw.len());
            let slice = if start < raw.len() { &raw[start..end] } else { &[][..] };
            let is_final = idx + 1 == total_chunks;
            let ct = p2p_seal_chunk(&session_key, &session_id, idx as u64, is_final, slice);
            framed.extend_from_slice(&(ct.len() as u32).to_be_bytes());
            framed.push(if is_final { 1 } else { 0 });
            framed.extend_from_slice(&ct);
        }

        {
            let mut st = core.lock().unwrap();
            st.transfer.status = format!("Beaming encrypted file to {}…", peer.name);
        }

        let put_url = format!("{}/api/v1/p2p/relay/{}", base.trim_end_matches('/'), session_id);
        let mut put_req = pock_api::native_agent()
            .put(&put_url)
            .set("X-Drive-Request", "1")
            .set("Content-Type", "application/octet-stream");
        if !tok.is_empty() {
            put_req = put_req.set("Authorization", &format!("Bearer {tok}"));
        }
        if let Err(e) = put_req.send_bytes(&framed)
        {
            let mut st = core.lock().unwrap();
            st.transfer.active = false;
            st.transfer.error = Some(format!("Relay upload failed: {e}"));
            return Err(format!("Relay upload failed: {e}"));
        }

        let offer_url = format!("{}/api/v1/p2p/nearby/offer", base.trim_end_matches('/'));
        let mut off_req = pock_api::native_agent()
            .post(&offer_url)
            .set("X-Drive-Request", "1");
        if !tok.is_empty() {
            off_req = off_req.set("Authorization", &format!("Bearer {tok}"));
        }
        let _ = off_req.send_json(serde_json::json!({
                "mode": "relay",
                "from_device_id": dev_id,
                "from_name": dev_name,
                "to_device_id": peer.device_id,
                "code": session_id,
                "session_id": session_id,
                "kem_ct_b64": kem_ct_b64,
                "file_name": file_name,
                "file_size": file_size,
            }));

        let dt = t0.elapsed().as_secs_f32().max(0.01);
        let mbps = (file_size as f32 / 1_048_576.0) / dt;
        let mut st = core.lock().unwrap();
        st.transfer.active = false;
        st.transfer.bytes_done = file_size;
        st.transfer.mb_per_sec = mbps;
        st.transfer.status = format!("Sent to {} — waiting for them to tap Accept ({mbps:.1} MB/s)", peer.name);
        Ok(())
    }

    pub fn accept_web_relay_offer(offer: pock_api::NearbyBrowserOffer) {
        dismiss_web_relay_offer(&offer.offer_id);
        let Some(core) = CORE.get() else { return };
        let core_bg = Arc::clone(core);
        std::thread::spawn(move || {
            let _ = receive_web_relay_sync(core_bg, offer);
        });
    }

    fn receive_web_relay_sync(core: Arc<Mutex<RadarCore>>, offer: pock_api::NearbyBrowserOffer) -> Result<(), String> {
        let (base, tok, session_key) = {
            let st = core.lock().unwrap();
            let ct = crate::p2p_crypto::b64url_decode(&offer.kem_ct_b64)?;
            let sid = if offer.session_id.is_empty() { &offer.code } else { &offer.session_id };
            let sk = p2p_accept_session(&st.kem_sec, &ct, sid).map_err(|e| format!("PQ decaps failed: {e:?}"))?;
            (st.auth_base_url.clone(), st.auth_bearer.clone(), sk)
        };
        let sid = if offer.session_id.is_empty() { offer.code.clone() } else { offer.session_id.clone() };
        {
            let mut st = core.lock().unwrap();
            st.transfer = LanTransferProgress {
                active: true,
                role: "receive".into(),
                peer_name: offer.from_name.clone(),
                file_name: offer.file_name.clone(),
                bytes_done: 0,
                bytes_total: offer.file_size.max(0) as u64,
                mb_per_sec: 0.0,
                status: format!("Receiving from {} (X-Wing PQ)…", offer.from_name),
                saved_path: None,
                error: None,
            };
        }

        let t0 = Instant::now();
        let get_url = format!("{}/api/v1/p2p/relay/{}", base.trim_end_matches('/'), sid);
        let mut get_req = pock_api::native_agent()
            .get(&get_url)
            .set("X-Drive-Request", "1");
        if !tok.is_empty() {
            get_req = get_req.set("Authorization", &format!("Bearer {tok}"));
        }
        let resp = get_req.call()
            .map_err(|e| {
                let mut st = core.lock().unwrap();
                st.transfer.active = false;
                st.transfer.error = Some(format!("Download failed: {e}"));
                format!("Download failed: {e}")
            })?;

        let mut reader = resp.into_reader();
        let save_path = unique_save_path(&offer.file_name);
        let mut out_file = std::fs::File::create(&save_path).map_err(|e| format!("Create file failed: {e}"))?;
        let mut chunk_idx: u64 = 0;
        let mut done_bytes: u64 = 0;
        loop {
            let mut hdr = [0u8; 5];
            if reader.read_exact(&mut hdr).is_err() {
                break;
            }
            let ct_len = u32::from_be_bytes([hdr[0], hdr[1], hdr[2], hdr[3]]) as usize;
            if ct_len > 16 * 1024 * 1024 {
                return Err("Frame too large".into());
            }
            let is_final = hdr[4] == 1;
            let mut ct = vec![0u8; ct_len];
            reader.read_exact(&mut ct).map_err(|e| format!("Stream interrupted: {e}"))?;
            let plain = p2p_open_chunk(&session_key, &sid, chunk_idx, is_final, &ct)
                .map_err(|_| "PQ AEAD verification failed".to_string())?;
            if !plain.is_empty() {
                out_file.write_all(&plain).map_err(|e| format!("Write failed: {e}"))?;
                done_bytes += plain.len() as u64;
            }
            let dt = t0.elapsed().as_secs_f32().max(0.01);
            {
                let mut st = core.lock().unwrap();
                st.transfer.bytes_done = done_bytes;
                st.transfer.mb_per_sec = (done_bytes as f32 / 1_048_576.0) / dt;
            }
            chunk_idx += 1;
            if is_final {
                break;
            }
        }
        let _ = out_file.flush();
        let mut st = core.lock().unwrap();
        st.transfer.active = false;
        st.transfer.bytes_done = done_bytes;
        st.transfer.bytes_total = done_bytes;
        st.transfer.saved_path = Some(save_path.to_string_lossy().into_owned());
        st.transfer.status = format!("Saved from {} → {}", offer.from_name, save_path.display());
        Ok(())
    }

}

#[cfg(not(target_family = "wasm"))]
pub use native::{
    clear_transfer_banner, rotate_phone_drop_token, pick_and_send_to_peer, poll_snapshot, respond_incoming_offer,
    set_auto_accept, start_lan_radar, update_nearby_auth, pick_and_send_to_web_peer,
    accept_web_relay_offer, dismiss_web_relay_offer,
};
