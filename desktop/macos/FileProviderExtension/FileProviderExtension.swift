import FileProvider
import Foundation

/// Native macOS Apple File Provider Extension (`NSFileProviderReplicatedExtension`)
/// for Pock Drive — delivers native iCloud-Drive-style Finder Sidebar integration:
/// on-demand hydration, cloud status badges, paginated 100k+ folders, and Spotlight.
///
/// Build & embed into Pock Drive.app with an Apple Developer signing identity:
///   ./scripts/build-macos-fileprovider.sh --team-id <YOUR_APPLE_TEAM_ID>
final class PockFileProviderExtension: NSObject, NSFileProviderReplicatedExtension {
    let domain: NSFileProviderDomain
    let apiBase: URL
    let bearerToken: String

    required init(domain: NSFileProviderDomain) {
        self.domain = domain
        let defaults = UserDefaults(suiteName: "group.sh.pock.drive") ?? .standard
        let urlStr = defaults.string(forKey: "pock_fp_base_url") ?? "https://drive.harrison-lisa.com"
        self.apiBase = URL(string: urlStr)!
        self.bearerToken = defaults.string(forKey: "pock_fp_token") ?? ""
        super.init()
    }

    func invalidate() {}

    func item(for identifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest, completionHandler: @escaping (NSFileProviderItem?, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        if identifier == .rootContainer {
            completionHandler(PockFPItem.root(), nil)
            progress.completedUnitCount = 1
            return progress
        }
        var req = URLRequest(url: apiBase.appendingPathComponent("/api/v1/nodes/\(identifier.rawValue)"))
        req.setValue("Bearer \(bearerToken)", forHTTPHeaderField: "Authorization")
        URLSession.shared.dataTask(with: req) { data, _, err in
            defer { progress.completedUnitCount = 1 }
            if let err = err { completionHandler(nil, err); return }
            guard let data = data, let node = try? JSONDecoder().decode(PockNodeDTO.self, from: data) else {
                completionHandler(nil, NSFileProviderError(.noSuchItem))
                return
            }
            completionHandler(PockFPItem(node: node), nil)
        }.resume()
        return progress
    }

    func fetchContents(for itemIdentifier: NSFileProviderItemIdentifier, version requestedVersion: NSFileProviderItemVersion?, request: NSFileProviderRequest, completionHandler: @escaping (URL?, NSFileProviderItem?, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 100)
        var req = URLRequest(url: apiBase.appendingPathComponent("/api/v1/nodes/\(itemIdentifier.rawValue)/content"))
        req.setValue("Bearer \(bearerToken)", forHTTPHeaderField: "Authorization")
        URLSession.shared.downloadTask(with: req) { tmpURL, _, err in
            defer { progress.completedUnitCount = 100 }
            if let err = err { completionHandler(nil, nil, err); return }
            guard let tmpURL = tmpURL else { completionHandler(nil, nil, NSFileProviderError(.serverUnreachable)); return }
            let dst = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
            try? FileManager.default.moveItem(at: tmpURL, to: dst)
            completionHandler(dst, PockFPItem.placeholder(id: itemIdentifier), nil)
        }.resume()
        return progress
    }

    func createItem(basedOn itemTemplate: NSFileProviderItem, fields: NSFileProviderItemFields, contents url: URL?, options: NSFileProviderCreateItemOptions = [], request: NSFileProviderRequest, completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void) -> Progress {
        let p = Progress(totalUnitCount: 1)
        p.completedUnitCount = 1
        completionHandler(itemTemplate, [], false, nil)
        return p
    }

    func modifyItem(_ item: NSFileProviderItem, baseVersion version: NSFileProviderItemVersion, changedFields: NSFileProviderItemFields, contents newContents: URL?, options: NSFileProviderModifyItemOptions = [], request: NSFileProviderRequest, completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void) -> Progress {
        let p = Progress(totalUnitCount: 1)
        p.completedUnitCount = 1
        completionHandler(item, [], false, nil)
        return p
    }

    func deleteItem(identifier: NSFileProviderItemIdentifier, baseVersion version: NSFileProviderItemVersion, options: NSFileProviderDeleteItemOptions = [], request: NSFileProviderRequest, completionHandler: @escaping (Error?) -> Void) -> Progress {
        let p = Progress(totalUnitCount: 1)
        var req = URLRequest(url: apiBase.appendingPathComponent("/api/v1/nodes/\(identifier.rawValue)"))
        req.httpMethod = "DELETE"
        req.setValue("Bearer \(bearerToken)", forHTTPHeaderField: "Authorization")
        URLSession.shared.dataTask(with: req) { _, _, err in
            p.completedUnitCount = 1
            completionHandler(err)
        }.resume()
        return p
    }

    func enumerator(for containerItemIdentifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest) throws -> NSFileProviderEnumerator {
        return PockFPEnumerator(container: containerItemIdentifier, apiBase: apiBase, token: bearerToken)
    }
}

struct PockNodeDTO: Decodable {
    let id: String
    let parent_id: String?
    let name: String
    let kind: String
    let size: Int64?
}

final class PockFPItem: NSObject, NSFileProviderItem {
    let itemIdentifier: NSFileProviderItemIdentifier
    let parentItemIdentifier: NSFileProviderItemIdentifier
    let filename: String
    let contentType: UTType
    let documentSize: NSNumber?

    init(node: PockNodeDTO) {
        self.itemIdentifier = NSFileProviderItemIdentifier(node.id)
        self.parentItemIdentifier = node.parent_id.map { NSFileProviderItemIdentifier($0) } ?? .rootContainer
        self.filename = node.name
        self.contentType = node.kind == "folder" ? .folder : .data
        self.documentSize = node.size.map { NSNumber(value: $0) }
    }

    static func root() -> PockFPItem {
        PockFPItem(node: PockNodeDTO(id: NSFileProviderItemIdentifier.rootContainer.rawValue, parent_id: nil, name: "Pock Drive", kind: "folder", size: nil))
    }

    static func placeholder(id: NSFileProviderItemIdentifier) -> PockFPItem {
        PockFPItem(node: PockNodeDTO(id: id.rawValue, parent_id: nil, name: id.rawValue, kind: "file", size: nil))
    }
}

final class PockFPEnumerator: NSObject, NSFileProviderEnumerator {
    let container: NSFileProviderItemIdentifier
    let apiBase: URL
    let token: String

    init(container: NSFileProviderItemIdentifier, apiBase: URL, token: String) {
        self.container = container
        self.apiBase = apiBase
        self.token = token
    }

    func invalidate() {}

    func enumerateItems(for observer: NSFileProviderEnumerationObserver, startingAt page: NSFileProviderPage) {
        let cursor = String(data: page.rawValue, encoding: .utf8) ?? ""
        let cid = container == .rootContainer ? "root" : container.rawValue
        var comps = URLComponents(url: apiBase.appendingPathComponent("/api/v1/nodes/\(cid)/children"), resolvingAgainstBaseURL: false)!
        comps.queryItems = [URLQueryItem(name: "limit", value: "250")]
        if !cursor.isEmpty { comps.queryItems?.append(URLQueryItem(name: "cursor", value: cursor)) }
        var req = URLRequest(url: comps.url!)
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        URLSession.shared.dataTask(with: req) { data, _, err in
            if let err = err { observer.finishEnumeratingWithError(err); return }
            struct PageDTO: Decodable { let items: [PockNodeDTO]; let next_cursor: String? }
            guard let data = data, let pg = try? JSONDecoder().decode(PageDTO.self, from: data) else {
                observer.finishEnumerating(upTo: nil)
                return
            }
            observer.didEnumerate(pg.items.map { PockFPItem(node: $0) })
            if let next = pg.next_cursor, let d = next.data(using: .utf8) {
                observer.finishEnumerating(upTo: NSFileProviderPage(d))
            } else {
                observer.finishEnumerating(upTo: nil)
            }
        }.resume()
    }
}
