import Cocoa
import Foundation

struct MenubarSession: Codable {
    var base_url: String
    var token: String
    var cookie: String
}

class DropStatusView: NSView {
    var onDropFiles: (([URL]) -> Void)?
    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        registerForDraggedTypes([.fileURL])
    }
    required init?(coder: NSCoder) { fatalError() }
    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        return .copy
    }
    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        guard let urls = sender.draggingPasteboard.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL], !urls.isEmpty else {
            return false
        }
        onDropFiles?(urls)
        return true
    }
}

class PockMenubarDelegate: NSObject, NSApplicationDelegate {
    var statusItem: NSStatusItem!
    var statusMenuItem: NSMenuItem!
    var session: MenubarSession?

    func loadSession() -> MenubarSession? {
        let p = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".config/pock-drive/menubar_session.json")
        guard let data = try? Data(contentsOf: p), let s = try? JSONDecoder().decode(MenubarSession.self, from: data) else {
            return nil
        }
        return s
    }

    func drawMonolithIcon() -> NSImage {
        let img = NSImage(size: NSSize(width: 18, height: 18), flipped: false) { rect in
            NSColor.black.setStroke()
            NSColor.black.setFill()
            // Outer rounded monolith frame
            let outer = NSBezierPath(roundedRect: NSRect(x: 2.2, y: 2.2, width: 13.6, height: 13.6), xRadius: 3.2, yRadius: 3.2)
            outer.lineWidth = 1.6
            outer.stroke()
            // Pocket horizontal notch + inner dot
            let bar = NSBezierPath()
            bar.move(to: NSPoint(x: 4.5, y: 8.6))
            bar.line(to: NSPoint(x: 13.5, y: 8.6))
            bar.lineWidth = 1.5
            bar.stroke()
            let dot = NSBezierPath(ovalIn: NSRect(x: 7.4, y: 4.6, width: 3.2, height: 3.2))
            dot.fill()
            return true
        }
        img.isTemplate = true
        return img
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        session = loadSession()
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let btn = statusItem.button {
            btn.image = drawMonolithIcon()
            btn.toolTip = "Pock Drive — Drop files here to upload & copy share link"
            let dropView = DropStatusView(frame: btn.bounds)
            dropView.autoresizingMask = [.width, .height]
            dropView.onDropFiles = { [weak self] urls in
                self?.uploadAndShare(urls: urls)
            }
            btn.addSubview(dropView)
        }

        let menu = NSMenu()
        statusMenuItem = NSMenuItem(title: "Pock Drive · Connected", action: nil, keyEquivalent: "")
        statusMenuItem.isEnabled = false
        menu.addItem(statusMenuItem)
        menu.addItem(NSMenuItem.separator())

        menu.addItem(NSMenuItem(title: "Open Pock Drive", action: #selector(openApp), keyEquivalent: "o"))
        menu.addItem(NSMenuItem(title: "Upload File & Copy Share Link…", action: #selector(pickAndUpload), keyEquivalent: "u"))
        menu.addItem(NSMenuItem(title: "Upload Clipboard Image → Share Link", action: #selector(uploadClipboardImage), keyEquivalent: "v"))
        menu.addItem(NSMenuItem(title: "Open Mounted Drives in Finder", action: #selector(openMountsFolder), keyEquivalent: "m"))
        menu.addItem(NSMenuItem.separator())
        menu.addItem(NSMenuItem(title: "Quit Menubar Companion", action: #selector(quitApp), keyEquivalent: "q"))

        for item in menu.items { item.target = self }
        statusItem.menu = menu
        refreshStatus()
    }

    func refreshStatus() {
        session = loadSession()
        let host = session?.base_url.replacingOccurrences(of: "https://", with: "").replacingOccurrences(of: "http://", with: "") ?? "drive.harrison-lisa.com"
        statusMenuItem.title = "Pock Drive · \(host)"
    }

    @objc func openApp() {
        NSWorkspace.shared.open(URL(fileURLWithPath: "/Applications/Pock Drive.app"))
    }

    @objc func openMountsFolder() {
        let p = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("PockDrives")
        if FileManager.default.fileExists(atPath: p.path) {
            NSWorkspace.shared.open(p)
        } else {
            NSWorkspace.shared.open(URL(fileURLWithPath: "/Volumes"))
        }
    }

    @objc func pickAndUpload() {
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = true
        panel.canChooseDirectories = false
        if panel.runModal() == .OK, !panel.urls.isEmpty {
            uploadAndShare(urls: panel.urls)
        }
    }

    @objc func uploadClipboardImage() {
        let pb = NSPasteboard.general
        guard let img = NSImage(pasteboard: pb),
              let tiff = img.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else {
            notify(title: "Pock Drive", body: "No image found in clipboard.")
            return
        }
        let ts = Int(Date().timeIntervalSince1970)
        let tmp = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("pock-clip-\(ts).png")
        try? png.write(to: tmp)
        uploadAndShare(urls: [tmp])
    }

    func uploadAndShare(urls: [URL]) {
        session = loadSession()
        guard let sess = session, !sess.base_url.isEmpty else {
            notify(title: "Pock Drive", body: "Open Pock Drive and sign in first.")
            return
        }
        statusMenuItem.title = "Uploading \(urls.count) file(s)…"
        DispatchQueue.global(qos: .userInitiated).async {
            let base = sess.base_url.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
            func makeReq(_ urlStr: String, method: String = "GET") -> URLRequest? {
                guard let u = URL(string: urlStr) else { return nil }
                var req = URLRequest(url: u)
                req.httpMethod = method
                req.setValue("1", forHTTPHeaderField: "X-Drive-Request")
                if !sess.token.isEmpty {
                    req.setValue("Bearer \(sess.token)", forHTTPHeaderField: "Authorization")
                } else if !sess.cookie.isEmpty {
                    req.setValue(sess.cookie, forHTTPHeaderField: "Cookie")
                }
                return req
            }
            func syncData(_ req: URLRequest) -> Data? {
                var out: Data?
                let sem = DispatchSemaphore(value: 0)
                URLSession.shared.dataTask(with: req) { d, _, _ in out = d; sem.signal() }.resume()
                sem.wait()
                return out
            }

            // Get root_id via /api/v1/me
            guard let meReq = makeReq("\(base)/api/v1/me"),
                  let meData = syncData(meReq),
                  let meJson = try? JSONSerialization.jsonObject(with: meData) as? [String: Any],
                  let rootId = meJson["root_id"] as? String else {
                DispatchQueue.main.async {
                    self.refreshStatus()
                    self.notify(title: "Pock Drive Upload Failed", body: "Session expired — sign in to Pock Drive.")
                }
                return
            }

            var lastShareUrl: String?
            var okCount = 0
            for fileUrl in urls {
                guard let data = try? Data(contentsOf: fileUrl) else { continue }
                let fname = fileUrl.lastPathComponent
                guard var tReq = makeReq("\(base)/api/v1/uploads", method: "POST") else { continue }
                tReq.setValue("application/json", forHTTPHeaderField: "Content-Type")
                tReq.httpBody = try? JSONSerialization.data(withJSONObject: [
                    "parent_id": rootId,
                    "name": fname,
                    "size": data.count,
                    "mime": "application/octet-stream",
                    "conflict": "rename"
                ])
                guard let tData = syncData(tReq),
                      let tJson = try? JSONSerialization.jsonObject(with: tData) as? [String: Any],
                      let uploadId = tJson["upload_id"] as? String else { continue }

                let putTarget = (tJson["url"] as? String) ?? ""
                let fullPut = putTarget.hasPrefix("http") ? putTarget : "\(base)\(putTarget)"
                guard var pReq = makeReq(fullPut, method: "PUT") else { continue }
                pReq.httpBody = data
                _ = syncData(pReq)

                guard var cReq = makeReq("\(base)/api/v1/uploads/\(uploadId)/complete", method: "POST") else { continue }
                cReq.setValue("application/json", forHTTPHeaderField: "Content-Type")
                cReq.httpBody = "{}".data(using: .utf8)
                guard let cData = syncData(cReq),
                      let cJson = try? JSONSerialization.jsonObject(with: cData) as? [String: Any],
                      let nodeId = cJson["id"] as? String else { continue }
                okCount += 1

                // Create a public share link for the uploaded file
                if var lReq = makeReq("\(base)/api/v1/nodes/\(nodeId)/links", method: "POST") {
                    lReq.setValue("application/json", forHTTPHeaderField: "Content-Type")
                    lReq.httpBody = try? JSONSerialization.data(withJSONObject: ["mode": "download"])
                    if let lData = syncData(lReq),
                       let lJson = try? JSONSerialization.jsonObject(with: lData) as? [String: Any],
                       let u = (lJson["url"] as? String) ?? (lJson["token_url"] as? String) {
                        lastShareUrl = u.hasPrefix("http") ? u : "\(base)\(u)"
                    }
                }
            }

            DispatchQueue.main.async {
                self.refreshStatus()
                if let link = lastShareUrl {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(link, forType: .string)
                    self.notify(title: "Uploaded \(okCount) file(s) to Pock Drive", body: "Share link copied to clipboard!")
                } else if okCount > 0 {
                    self.notify(title: "Uploaded \(okCount) file(s) to Pock Drive", body: "Saved to Drive root.")
                } else {
                    self.notify(title: "Pock Drive Upload Failed", body: "Could not upload selected file(s).")
                }
            }
        }
    }

    func notify(title: String, body: String) {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
        p.arguments = [
            "-e", "on run argv",
            "-e", "display notification (item 2 of argv) with title (item 1 of argv)",
            "-e", "end run",
            "--", title, body
        ]
        try? p.run()
    }

    @objc func quitApp() {
        NSApp.terminate(nil)
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let del = PockMenubarDelegate()
app.delegate = del
app.run()
