import Darwin
import Foundation

public enum JSONValue: Sendable, Equatable {
    case null
    case bool(Bool)
    case int(Int64)
    case double(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public static func from<T: Encodable>(_ value: T) throws -> JSONValue {
        let encoder = JSONEncoder()
        let data = try encoder.encode(value)
        return try JSONDecoder().decode(JSONValue.self, from: data)
    }

    public func decode<T: Decodable>(_ type: T.Type) throws -> T {
        let data = try JSONEncoder().encode(self)
        return try JSONDecoder().decode(type, from: data)
    }
}

extension JSONValue: Codable {
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let b = try? container.decode(Bool.self) {
            self = .bool(b)
        } else if let i = try? container.decode(Int64.self) {
            self = .int(i)
        } else if let d = try? container.decode(Double.self) {
            self = .double(d)
        } else if let s = try? container.decode(String.self) {
            self = .string(s)
        } else if let arr = try? container.decode([JSONValue].self) {
            self = .array(arr)
        } else if let obj = try? container.decode([String: JSONValue].self) {
            self = .object(obj)
        } else {
            throw DecodingError.dataCorruptedError(
                in: container,
                debugDescription: "Unsupported JSON value"
            )
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .null:
            try container.encodeNil()
        case .bool(let b):
            try container.encode(b)
        case .int(let i):
            try container.encode(i)
        case .double(let d):
            try container.encode(d)
        case .string(let s):
            try container.encode(s)
        case .array(let arr):
            try container.encode(arr)
        case .object(let obj):
            try container.encode(obj)
        }
    }
}

public struct WireHeader: Codable, Sendable, Equatable {
    public var kind: String
    public var id: UInt64
    public var method: String
    public var params: JSONValue?
    public var result: JSONValue?
    public var error: String?
    public var frameLengths: [Int]?

    public init(
        kind: String,
        id: UInt64 = 0,
        method: String,
        params: JSONValue? = nil,
        result: JSONValue? = nil,
        error: String? = nil,
        frameLengths: [Int]? = nil
    ) {
        self.kind = kind
        self.id = id
        self.method = method
        self.params = params
        self.result = result
        self.error = error
        self.frameLengths = frameLengths
    }

    enum CodingKeys: String, CodingKey {
        case kind
        case id
        case method
        case params
        case result
        case error
        case frameLengths = "frame_lengths"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.kind = try c.decode(String.self, forKey: .kind)
        self.id = try c.decodeIfPresent(UInt64.self, forKey: .id) ?? 0
        self.method = try c.decodeIfPresent(String.self, forKey: .method) ?? ""
        self.params = try c.decodeIfPresent(JSONValue.self, forKey: .params)
        self.result = try c.decodeIfPresent(JSONValue.self, forKey: .result)
        self.error = try c.decodeIfPresent(String.self, forKey: .error)
        self.frameLengths = try c.decodeIfPresent([Int].self, forKey: .frameLengths)
    }
}

public struct WireFrame: Sendable, Equatable {
    public let header: WireHeader
    public let payload: Data
    public let frames: [Data]

    public init(header: WireHeader, payload: Data, frames: [Data]) {
        self.header = header
        self.payload = payload
        self.frames = frames
    }
}

public enum WireCodecError: Error, Sendable, Equatable {
    case invalidFrameLength(UInt32)
    case invalidHeaderLength(headerLen: UInt32, totalLen: UInt32)
    case frameLengthMismatch(expected: Int, actual: Int)
    case unexpectedEOF
    case ioError(Int32)
}

public enum WireCodec {
    public static let maxFrameBytes: UInt32 = 32 * 1024 * 1024

    public static func encode(header: WireHeader, frames: [Data] = []) throws -> Data {
        var hdr = header
        var payload = Data()
        if !frames.isEmpty {
            hdr.frameLengths = frames.map(\.count)
            payload.reserveCapacity(frames.reduce(0) { $0 + $1.count })
            for frame in frames {
                payload.append(frame)
            }
        }
        return try encode(header: hdr, payload: payload)
    }

    public static func encode(header: WireHeader, payload: Data) throws -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        let headerData = try encoder.encode(header)
        let headerLen = UInt32(headerData.count)
        let totalLen = UInt32(4) + headerLen + UInt32(payload.count)

        var out = Data(capacity: 4 + Int(totalLen))
        appendUInt32BE(totalLen, to: &out)
        appendUInt32BE(headerLen, to: &out)
        out.append(headerData)
        out.append(payload)
        return out
    }

    public static func decode(from data: Data) throws -> WireFrame {
        guard data.count >= 8 else {
            throw WireCodecError.unexpectedEOF
        }
        let totalLen = readUInt32BE(data, offset: 0)
        guard totalLen >= 4, totalLen <= maxFrameBytes else {
            throw WireCodecError.invalidFrameLength(totalLen)
        }
        guard data.count >= 4 + Int(totalLen) else {
            throw WireCodecError.unexpectedEOF
        }
        let body = data.subdata(in: 4..<(4 + Int(totalLen)))
        return try decodeBody(body, totalLen: totalLen)
    }

    public static func readFrame(fromFD fd: Int32) throws -> WireFrame? {
        guard let lenBytes = try readExact(4, fromFD: fd, allowCleanEOF: true) else {
            return nil
        }
        let totalLen = readUInt32BE(lenBytes, offset: 0)
        guard totalLen >= 4, totalLen <= maxFrameBytes else {
            throw WireCodecError.invalidFrameLength(totalLen)
        }
        guard let body = try readExact(Int(totalLen), fromFD: fd, allowCleanEOF: false) else {
            throw WireCodecError.unexpectedEOF
        }
        return try decodeBody(body, totalLen: totalLen)
    }

    public static func writeAll(_ data: Data, toFD fd: Int32) throws {
        try data.withUnsafeBytes { rawBuf in
            guard let base = rawBuf.baseAddress else { return }
            var written = 0
            while written < rawBuf.count {
                let n = Darwin.write(fd, base.advanced(by: written), rawBuf.count - written)
                if n < 0 {
                    let err = errno
                    if err == EINTR { continue }
                    throw WireCodecError.ioError(err)
                }
                if n == 0 {
                    throw WireCodecError.unexpectedEOF
                }
                written += n
            }
        }
    }

    private static func decodeBody(_ body: Data, totalLen: UInt32) throws -> WireFrame {
        let headerLen = readUInt32BE(body, offset: 0)
        guard headerLen <= totalLen - 4 else {
            throw WireCodecError.invalidHeaderLength(headerLen: headerLen, totalLen: totalLen)
        }
        let headerEnd = 4 + Int(headerLen)
        let headerData = body.subdata(in: 4..<headerEnd)
        let payload = body.subdata(in: headerEnd..<Int(totalLen))
        let header = try JSONDecoder().decode(WireHeader.self, from: headerData)

        var frames: [Data] = []
        if let lengths = header.frameLengths {
            var expected = 0
            for len in lengths {
                guard len >= 0 else {
                    throw WireCodecError.frameLengthMismatch(expected: -1, actual: payload.count)
                }
                let (next, overflow) = expected.addingReportingOverflow(len)
                guard !overflow else {
                    throw WireCodecError.frameLengthMismatch(expected: -1, actual: payload.count)
                }
                expected = next
            }
            guard expected == payload.count else {
                throw WireCodecError.frameLengthMismatch(expected: expected, actual: payload.count)
            }
            frames.reserveCapacity(lengths.count)
            var cursor = 0
            for len in lengths {
                frames.append(payload.subdata(in: cursor..<(cursor + len)))
                cursor += len
            }
        } else if !payload.isEmpty {
            frames = [payload]
        }
        return WireFrame(header: header, payload: payload, frames: frames)
    }

    private static func readExact(_ count: Int, fromFD fd: Int32, allowCleanEOF: Bool) throws -> Data? {
        if count == 0 { return Data() }
        var buf = Data(count: count)
        var totalRead = 0
        try buf.withUnsafeMutableBytes { rawBuf in
            guard let base = rawBuf.baseAddress else { return }
            while totalRead < count {
                let n = Darwin.read(fd, base.advanced(by: totalRead), count - totalRead)
                if n < 0 {
                    let err = errno
                    if err == EINTR { continue }
                    throw WireCodecError.ioError(err)
                }
                if n == 0 {
                    if totalRead == 0 && allowCleanEOF {
                        return
                    }
                    throw WireCodecError.unexpectedEOF
                }
                totalRead += n
            }
        }
        if totalRead == 0 && allowCleanEOF {
            return nil
        }
        return buf
    }

    private static func appendUInt32BE(_ value: UInt32, to data: inout Data) {
        var be = value.bigEndian
        withUnsafeBytes(of: &be) { data.append(contentsOf: $0) }
    }

    private static func readUInt32BE(_ data: Data, offset: Int) -> UInt32 {
        let b0 = UInt32(data[data.startIndex + offset]) << 24
        let b1 = UInt32(data[data.startIndex + offset + 1]) << 16
        let b2 = UInt32(data[data.startIndex + offset + 2]) << 8
        let b3 = UInt32(data[data.startIndex + offset + 3])
        return b0 | b1 | b2 | b3
    }
}

public struct OkResult: Codable, Sendable, Equatable {
    public let ok: Bool
    public init(ok: Bool) { self.ok = ok }
}

public struct InitDisplayParams: Codable, Sendable, Equatable {
    public let width: Int
    public let height: Int

    public init(width: Int = 1280, height: Int = 800) {
        self.width = width
        self.height = height
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.width = try c.decodeIfPresent(Int.self, forKey: .width) ?? 1280
        self.height = try c.decodeIfPresent(Int.self, forKey: .height) ?? 800
    }
}

public struct InitDisplayResult: Codable, Sendable, Equatable {
    public let displayID: UInt32
    public let width: Int
    public let height: Int
    public let virtual: Bool
    public let axTrusted: Bool
    public let screenCaptureGranted: Bool

    public init(
        displayID: UInt32,
        width: Int,
        height: Int,
        virtual: Bool,
        axTrusted: Bool,
        screenCaptureGranted: Bool = true
    ) {
        self.displayID = displayID
        self.width = width
        self.height = height
        self.virtual = virtual
        self.axTrusted = axTrusted
        self.screenCaptureGranted = screenCaptureGranted
    }

    enum CodingKeys: String, CodingKey {
        case displayID = "display_id"
        case width
        case height
        case virtual
        case axTrusted = "ax_trusted"
        case screenCaptureGranted = "screen_capture_granted"
    }
}

public struct RequestPermissionParams: Codable, Sendable, Equatable {
    public let kind: String

    public init(kind: String = "") {
        self.kind = kind
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
    }
}

public struct PermissionStatusResult: Codable, Sendable, Equatable {
    public let screenCaptureGranted: Bool
    public let axTrusted: Bool

    public init(screenCaptureGranted: Bool, axTrusted: Bool) {
        self.screenCaptureGranted = screenCaptureGranted
        self.axTrusted = axTrusted
    }

    enum CodingKeys: String, CodingKey {
        case screenCaptureGranted = "screen_capture_granted"
        case axTrusted = "ax_trusted"
    }
}

public enum WindowFilter {
    private static let excludedOwners: Set<String> = [
        "universalaccessauthwarn",
        "control center",
        "windowmanager",
        "notification center",
        "spotlight",
        "dock",
        "wallpaper",
        "screencapture",
        "usernotificationcenter",
        "systemuiserver",
        "loginwindow",
        "coreservicesuiagent",
    ]

    public static func shouldInclude(
        appName: String,
        pid: Int32,
        selfPID: Int32,
        parentPID: Int32
    ) -> Bool {
        if pid == selfPID || (parentPID > 0 && pid == parentPID) {
            return false
        }
        let normalized = appName.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if normalized == "hachimi"
            || normalized == "hachimilive"
            || normalized.hasPrefix("hachimi-")
            || normalized.hasPrefix("hachimi ")
            || normalized.hasPrefix("hachimilive-")
            || normalized.hasPrefix("hachimilive ") {
            return false
        }
        if excludedOwners.contains(normalized) {
            return false
        }
        return true
    }

    public struct Candidate: Sendable, Equatable {
        public let entry: WindowEntry
        public let x: Double
        public let y: Double
        public let width: Double
        public let height: Double

        public init(entry: WindowEntry, x: Double, y: Double, width: Double, height: Double) {
            self.entry = entry
            self.x = x
            self.y = y
            self.width = width
            self.height = height
        }
    }

    private static func containmentRatio(inner: Candidate, outer: Candidate) -> Double {
        let innerArea = max(0.0, inner.width) * max(0.0, inner.height)
        guard innerArea > 0 else { return 0 }
        let x1 = max(inner.x, outer.x)
        let y1 = max(inner.y, outer.y)
        let x2 = min(inner.x + inner.width, outer.x + outer.width)
        let y2 = min(inner.y + inner.height, outer.y + outer.height)
        let interW = max(0.0, x2 - x1)
        let interH = max(0.0, y2 - y1)
        return (interW * interH) / innerArea
    }

    public static func deduplicate(_ candidates: [Candidate], tolerance: Double = 2.0) -> [WindowEntry] {
        var kept: [Candidate] = []
        kept.reserveCapacity(candidates.count)

        for candidate in candidates {
            let candTitle = candidate.entry.title.trimmingCharacters(in: .whitespacesAndNewlines)
            let candArea = candidate.width * candidate.height
            if let existingIdx = kept.firstIndex(where: { existing in
                if existing.entry.windowID == candidate.entry.windowID {
                    return true
                }
                guard existing.entry.pid == candidate.entry.pid,
                      existing.entry.onVirtual == candidate.entry.onVirtual else {
                    return false
                }
                let existingTitle = existing.entry.title.trimmingCharacters(in: .whitespacesAndNewlines)
                let sameFrame = abs(existing.x - candidate.x) <= tolerance
                    && abs(existing.y - candidate.y) <= tolerance
                    && abs(existing.width - candidate.width) <= tolerance
                    && abs(existing.height - candidate.height) <= tolerance
                if sameFrame {
                    return existingTitle == candTitle || existingTitle.isEmpty || candTitle.isEmpty
                }
                // Collapse untitled Electron/Chrome helper strips & overlays contained inside a larger same-PID window.
                let existingArea = existing.width * existing.height
                if candTitle.isEmpty && candArea < existingArea && containmentRatio(inner: candidate, outer: existing) >= 0.90 {
                    return true
                }
                if existingTitle.isEmpty && existingArea < candArea && containmentRatio(inner: existing, outer: candidate) >= 0.90 {
                    return true
                }
                return false
            }) {
                let existing = kept[existingIdx]
                let existingTitle = existing.entry.title.trimmingCharacters(in: .whitespacesAndNewlines)
                let existingArea = existing.width * existing.height
                if (existingTitle.isEmpty && !candTitle.isEmpty && candArea >= existingArea * 0.9)
                    || (existingTitle.isEmpty && candArea > existingArea && containmentRatio(inner: existing, outer: candidate) >= 0.90) {
                    kept[existingIdx] = candidate
                    kept.removeAll { other in
                        guard other.entry.windowID != candidate.entry.windowID,
                              other.entry.pid == candidate.entry.pid,
                              other.entry.onVirtual == candidate.entry.onVirtual else {
                            return false
                        }
                        let otherTitle = other.entry.title.trimmingCharacters(in: .whitespacesAndNewlines)
                        let otherArea = other.width * other.height
                        return otherTitle.isEmpty
                            && otherArea < candArea
                            && containmentRatio(inner: other, outer: candidate) >= 0.90
                    }
                }
                continue
            }
            kept.append(candidate)
        }
        return kept.map(\.entry)
    }
}

public struct WindowEntry: Codable, Sendable, Equatable {
    public let windowID: UInt32
    public let pid: Int32
    public let appName: String
    public let title: String
    public let onVirtual: Bool
    public let thumbnailB64: String?

    public init(
        windowID: UInt32,
        pid: Int32,
        appName: String,
        title: String,
        onVirtual: Bool,
        thumbnailB64: String? = nil
    ) {
        self.windowID = windowID
        self.pid = pid
        self.appName = appName
        self.title = title
        self.onVirtual = onVirtual
        self.thumbnailB64 = thumbnailB64
    }

    enum CodingKeys: String, CodingKey {
        case windowID = "window_id"
        case pid
        case appName = "app_name"
        case title
        case onVirtual = "on_virtual"
        case onVirtualDisplay = "on_virtual_display"
        case thumbnailB64 = "thumbnail_b64"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.windowID = try c.decode(UInt32.self, forKey: .windowID)
        self.pid = try c.decodeIfPresent(Int32.self, forKey: .pid) ?? 0
        self.appName = try c.decodeIfPresent(String.self, forKey: .appName) ?? ""
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.onVirtual = try c.decodeIfPresent(Bool.self, forKey: .onVirtual)
            ?? c.decodeIfPresent(Bool.self, forKey: .onVirtualDisplay)
            ?? false
        self.thumbnailB64 = try c.decodeIfPresent(String.self, forKey: .thumbnailB64)
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(windowID, forKey: .windowID)
        try c.encode(pid, forKey: .pid)
        try c.encode(appName, forKey: .appName)
        try c.encode(title, forKey: .title)
        try c.encode(onVirtual, forKey: .onVirtual)
        try c.encode(onVirtual, forKey: .onVirtualDisplay)
        try c.encodeIfPresent(thumbnailB64, forKey: .thumbnailB64)
    }
}

public struct ListWindowsParams: Codable, Sendable, Equatable {
    public let includeThumbnails: Bool

    public init(includeThumbnails: Bool = true) {
        self.includeThumbnails = includeThumbnails
    }

    enum CodingKeys: String, CodingKey {
        case includeThumbnails = "include_thumbnails"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.includeThumbnails = try c.decodeIfPresent(Bool.self, forKey: .includeThumbnails) ?? true
    }
}

public struct ListWindowsResult: Codable, Sendable, Equatable {
    public let windows: [WindowEntry]
    public init(windows: [WindowEntry]) { self.windows = windows }
}

public struct InjectInputParams: Codable, Sendable, Equatable {
    public let kind: String
    public let x: Double?
    public let y: Double?
    public let x2: Double?
    public let y2: Double?
    public let button: String?
    public let clickCount: Int?
    public let dy: Double?
    public let dx: Double?
    public let key: String?
    public let text: String?

    public init(
        kind: String,
        x: Double? = nil,
        y: Double? = nil,
        x2: Double? = nil,
        y2: Double? = nil,
        button: String? = nil,
        clickCount: Int? = nil,
        dy: Double? = nil,
        dx: Double? = nil,
        key: String? = nil,
        text: String? = nil
    ) {
        self.kind = kind
        self.x = x
        self.y = y
        self.x2 = x2
        self.y2 = y2
        self.button = button
        self.clickCount = clickCount
        self.dy = dy
        self.dx = dx
        self.key = key
        self.text = text
    }

    enum CodingKeys: String, CodingKey {
        case kind, x, y, x2, y2, button, dy, dx, key, text
        case clickCount = "click_count"
    }
}

public struct MoveWindowParams: Codable, Sendable, Equatable {
    public let windowID: UInt32
    public let toVirtual: Bool

    public init(windowID: UInt32, toVirtual: Bool) {
        self.windowID = windowID
        self.toVirtual = toVirtual
    }

    enum CodingKeys: String, CodingKey {
        case windowID = "window_id"
        case toVirtual = "to_virtual"
    }
}

public struct LaunchAppParams: Codable, Sendable, Equatable {
    public let app: String

    public init(app: String) {
        self.app = app
    }
}

public struct LaunchAppResult: Codable, Sendable, Equatable {
    public let ok: Bool
    public let launched: String

    public init(ok: Bool, launched: String) {
        self.ok = ok
        self.launched = launched
    }
}

public struct ZoomBox: Codable, Sendable, Equatable {
    public let x1: Double
    public let y1: Double
    public let x2: Double
    public let y2: Double

    public init(x1: Double, y1: Double, x2: Double, y2: Double) {
        self.x1 = x1
        self.y1 = y1
        self.x2 = x2
        self.y2 = y2
    }
}

public struct CaptureParams: Codable, Sendable, Equatable {
    public let mode: String
    public let zoomBox: ZoomBox?

    public init(mode: String = "latest", zoomBox: ZoomBox? = nil) {
        self.mode = mode
        self.zoomBox = zoomBox
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.mode = try c.decodeIfPresent(String.self, forKey: .mode) ?? "latest"
        self.zoomBox = try c.decodeIfPresent(ZoomBox.self, forKey: .zoomBox)
            ?? c.decodeIfPresent(ZoomBox.self, forKey: .box)
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(mode, forKey: .mode)
        try c.encodeIfPresent(zoomBox, forKey: .zoomBox)
    }

    enum CodingKeys: String, CodingKey {
        case mode
        case zoomBox = "zoom_box"
        case box
    }
}

public struct CaptureResult: Codable, Sendable, Equatable {
    public let seq: UInt64
    public let width: Int
    public let height: Int
    public let status: String
    public let diffRatio: Double
    public let timestampsMs: [Int64]

    public init(seq: UInt64, width: Int, height: Int, status: String, diffRatio: Double, timestampsMs: [Int64]) {
        self.seq = seq
        self.width = width
        self.height = height
        self.status = status
        self.diffRatio = diffRatio
        self.timestampsMs = timestampsMs
    }

    enum CodingKeys: String, CodingKey {
        case seq
        case width
        case height
        case status
        case diffRatio = "diff_ratio"
        case timestampsMs = "timestamps_ms"
    }
}

public struct GetElementAtParams: Codable, Sendable, Equatable {
    public let x: Double
    public let y: Double

    public init(x: Double, y: Double) {
        self.x = x
        self.y = y
    }
}

public struct GetElementAtResult: Codable, Sendable, Equatable {
    public let found: Bool
    public let role: String
    public let title: String
    public let description: String
    public let pid: Int32
    public let supportsPress: Bool
    public let supportsSetValue: Bool

    public init(
        found: Bool,
        role: String = "",
        title: String = "",
        description: String = "",
        pid: Int32 = 0,
        supportsPress: Bool = false,
        supportsSetValue: Bool = false
    ) {
        self.found = found
        self.role = role
        self.title = title
        self.description = description
        self.pid = pid
        self.supportsPress = supportsPress
        self.supportsSetValue = supportsSetValue
    }

    enum CodingKeys: String, CodingKey {
        case found
        case role
        case title
        case description
        case pid
        case supportsPress = "supports_press"
        case supportsSetValue = "supports_set_value"
    }
}

public enum ActionRisk: Codable, Sendable, Equatable {
    case flag(Bool)
    case label(String)

    public var isHigh: Bool {
        switch self {
        case .flag(let v): return v
        case .label(let s): return !s.isEmpty && s.lowercased() != "none" && s.lowercased() != "low"
        }
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if let b = try? c.decode(Bool.self) {
            self = .flag(b)
        } else if let s = try? c.decode(String.self) {
            self = .label(s)
        } else {
            self = .flag(false)
        }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .flag(let b): try c.encode(b)
        case .label(let s): try c.encode(s)
        }
    }
}

public struct ChunkAction: Codable, Sendable, Equatable {
    public let a: String
    public let x: Double?
    public let y: Double?
    public let x2: Double?
    public let y2: Double?
    public let dy: Double?
    public let dx: Double?
    public let t: String?
    public let k: String?
    public let ms: Int?
    public let risk: ActionRisk?

    public init(
        a: String,
        x: Double? = nil,
        y: Double? = nil,
        x2: Double? = nil,
        y2: Double? = nil,
        dy: Double? = nil,
        dx: Double? = nil,
        t: String? = nil,
        k: String? = nil,
        ms: Int? = nil,
        risk: ActionRisk? = nil
    ) {
        self.a = a
        self.x = x
        self.y = y
        self.x2 = x2
        self.y2 = y2
        self.dy = dy
        self.dx = dx
        self.t = t
        self.k = k
        self.ms = ms
        self.risk = risk
    }
}

public struct ExecuteChunkParams: Codable, Sendable, Equatable {
    public let chunkID: UInt64
    public let actions: [ChunkAction]
    public let abortDiffThreshold: Double
    public let humanIdleMs: Int
    public let approved: Bool
    public let skipSettle: Bool

    public init(
        chunkID: UInt64,
        actions: [ChunkAction],
        abortDiffThreshold: Double = 0.0,
        humanIdleMs: Int = 250,
        approved: Bool = false,
        skipSettle: Bool = false
    ) {
        self.chunkID = chunkID
        self.actions = actions
        self.abortDiffThreshold = abortDiffThreshold
        self.humanIdleMs = humanIdleMs
        self.approved = approved
        self.skipSettle = skipSettle
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.chunkID = try c.decodeIfPresent(UInt64.self, forKey: .chunkID) ?? 0
        self.actions = try c.decodeIfPresent([ChunkAction].self, forKey: .actions) ?? []
        self.abortDiffThreshold = try c.decodeIfPresent(Double.self, forKey: .abortDiffThreshold) ?? 0.0
        self.humanIdleMs = try c.decodeIfPresent(Int.self, forKey: .humanIdleMs) ?? 250
        self.approved = try c.decodeIfPresent(Bool.self, forKey: .approved) ?? false
        self.skipSettle = try c.decodeIfPresent(Bool.self, forKey: .skipSettle) ?? false
    }

    enum CodingKeys: String, CodingKey {
        case chunkID = "chunk_id"
        case actions
        case abortDiffThreshold = "abort_diff_threshold"
        case humanIdleMs = "human_idle_ms"
        case approved
        case skipSettle = "skip_settle"
    }
}

public struct ExecuteChunkResult: Codable, Sendable, Equatable {
    public let chunkID: UInt64
    public let executedCount: Int
    public let abortedReason: String?
    public let layerUsed: String
    public let seq: UInt64
    public let width: Int
    public let height: Int
    public let status: String
    public let diffRatio: Double
    public let timestampsMs: [Int64]

    public init(
        chunkID: UInt64,
        executedCount: Int,
        abortedReason: String? = nil,
        layerUsed: String,
        seq: UInt64,
        width: Int,
        height: Int,
        status: String,
        diffRatio: Double,
        timestampsMs: [Int64]
    ) {
        self.chunkID = chunkID
        self.executedCount = executedCount
        self.abortedReason = abortedReason
        self.layerUsed = layerUsed
        self.seq = seq
        self.width = width
        self.height = height
        self.status = status
        self.diffRatio = diffRatio
        self.timestampsMs = timestampsMs
    }

    enum CodingKeys: String, CodingKey {
        case chunkID = "chunk_id"
        case executedCount = "executed_count"
        case abortedReason = "aborted_reason"
        case layerUsed = "layer_used"
        case seq
        case width
        case height
        case status
        case diffRatio = "diff_ratio"
        case timestampsMs = "timestamps_ms"
        case frame
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.chunkID = try c.decode(UInt64.self, forKey: .chunkID)
        self.executedCount = try c.decode(Int.self, forKey: .executedCount)
        self.abortedReason = try c.decodeIfPresent(String.self, forKey: .abortedReason)
        self.layerUsed = try c.decodeIfPresent(String.self, forKey: .layerUsed) ?? "AX"
        let nested = try c.decodeIfPresent(CaptureResult.self, forKey: .frame)
        self.seq = try c.decodeIfPresent(UInt64.self, forKey: .seq) ?? nested?.seq ?? 0
        self.width = try c.decodeIfPresent(Int.self, forKey: .width) ?? nested?.width ?? 0
        self.height = try c.decodeIfPresent(Int.self, forKey: .height) ?? nested?.height ?? 0
        self.status = try c.decodeIfPresent(String.self, forKey: .status) ?? nested?.status ?? FrameStatus.static.rawValue
        self.diffRatio = try c.decodeIfPresent(Double.self, forKey: .diffRatio) ?? nested?.diffRatio ?? 0.0
        self.timestampsMs = try c.decodeIfPresent([Int64].self, forKey: .timestampsMs) ?? nested?.timestampsMs ?? []
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(chunkID, forKey: .chunkID)
        try c.encode(executedCount, forKey: .executedCount)
        try c.encodeIfPresent(abortedReason, forKey: .abortedReason)
        try c.encode(layerUsed, forKey: .layerUsed)
        try c.encode(seq, forKey: .seq)
        try c.encode(width, forKey: .width)
        try c.encode(height, forKey: .height)
        try c.encode(status, forKey: .status)
        try c.encode(diffRatio, forKey: .diffRatio)
        try c.encode(timestampsMs, forKey: .timestampsMs)
        let nested = CaptureResult(
            seq: seq,
            width: width,
            height: height,
            status: status,
            diffRatio: diffRatio,
            timestampsMs: timestampsMs
        )
        try c.encode(nested, forKey: .frame)
    }
}

public struct CancelChunkParams: Codable, Sendable, Equatable {
    public let chunkID: UInt64

    public init(chunkID: UInt64) { self.chunkID = chunkID }

    enum CodingKeys: String, CodingKey {
        case chunkID = "chunk_id"
    }
}

public struct PreviewFrameEvent: Codable, Sendable, Equatable {
    public let width: Int
    public let height: Int
    public let seq: UInt64

    public init(width: Int, height: Int, seq: UInt64) {
        self.width = width
        self.height = height
        self.seq = seq
    }
}

public struct WatchFrameEvent: Codable, Sendable, Equatable {
    public let seq: UInt64
    public let width: Int
    public let height: Int
    public let status: String
    public let diffRatio: Double

    public init(seq: UInt64, width: Int, height: Int, status: String, diffRatio: Double) {
        self.seq = seq
        self.width = width
        self.height = height
        self.status = status
        self.diffRatio = diffRatio
    }

    enum CodingKeys: String, CodingKey {
        case seq
        case width
        case height
        case status
        case diffRatio = "diff_ratio"
    }
}

public struct HumanInterruptEvent: Codable, Sendable, Equatable {
    public let reason: String
    public init(reason: String) { self.reason = reason }
}

public struct PortalCursorEvent: Codable, Sendable, Equatable {
    public let active: Bool
    public let x: Double
    public let y: Double
    public let pressed: Bool
    public let inputKind: String?

    public init(active: Bool, x: Double, y: Double, pressed: Bool, inputKind: String? = nil) {
        self.active = active
        self.x = x
        self.y = y
        self.pressed = pressed
        self.inputKind = inputKind
    }

    enum CodingKeys: String, CodingKey {
        case active, x, y, pressed
        case inputKind = "input_kind"
    }
}

public enum FrameStatus: String, Codable, Sendable, Equatable {
    case `static` = "STATIC"
    case dynamic = "DYNAMIC"
    case transient = "TRANSIENT"
    case noChange = "NO_CHANGE"
    case zoomCrop = "ZOOM_CROP"
}

public struct FrameRecord<Payload: Sendable>: Sendable {
    public let seq: UInt64
    public let timestampMs: Int64
    public let width: Int
    public let height: Int
    public let grid: [UInt8]
    public let payload: Payload

    public init(
        seq: UInt64,
        timestampMs: Int64,
        width: Int,
        height: Int,
        grid: [UInt8],
        payload: Payload
    ) {
        self.seq = seq
        self.timestampMs = timestampMs
        self.width = width
        self.height = height
        self.grid = grid
        self.payload = payload
    }
}

public struct ClassificationResult<Payload: Sendable>: Sendable {
    public let status: FrameStatus
    public let selectedFrames: [FrameRecord<Payload>]
    public let diffRatio: Double
    public let timestampsMs: [Int64]

    public init(
        status: FrameStatus,
        selectedFrames: [FrameRecord<Payload>],
        diffRatio: Double,
        timestampsMs: [Int64]
    ) {
        self.status = status
        self.selectedFrames = selectedFrames
        self.diffRatio = diffRatio
        self.timestampsMs = timestampsMs
    }
}

public struct FrameRingBuffer<Payload: Sendable>: Sendable {
    public let maxCapacity: Int
    public let maxAgeMs: Int64
    private var buffer: [FrameRecord<Payload>] = []

    public init(maxCapacity: Int = 60, maxAgeMs: Int64 = 2_000) {
        self.maxCapacity = maxCapacity
        self.maxAgeMs = maxAgeMs
    }

    public var count: Int { buffer.count }
    public var latest: FrameRecord<Payload>? { buffer.last }
    public var allFrames: [FrameRecord<Payload>] { buffer }

    public mutating func append(_ frame: FrameRecord<Payload>) {
        buffer.append(frame)
        let cutoff = frame.timestampMs - maxAgeMs
        if buffer.count > maxCapacity || (buffer.first.map { $0.timestampMs < cutoff } ?? false) {
            buffer.removeAll { $0.timestampMs < cutoff }
            if buffer.count > maxCapacity {
                buffer.removeFirst(buffer.count - maxCapacity)
            }
        }
    }

    public func frames(sinceMs: Int64) -> [FrameRecord<Payload>] {
        buffer.filter { $0.timestampMs >= sinceMs }
    }

    public func frameClosest(to timestampMs: Int64) -> FrameRecord<Payload>? {
        buffer.min { abs($0.timestampMs - timestampMs) < abs($1.timestampMs - timestampMs) }
    }
}

public struct FrameStateClassifier: Sendable {
    public static let gridWidth = 64
    public static let gridHeight = 40
    public static let cellCount = gridWidth * gridHeight
    public static let pixelDeltaThreshold = 12
    public static let stableThreshold = 0.0005
    public static let activeThreshold = 0.0015
    public static let transientThreshold = 0.005
    public static let stableFrameCount = 2
    public static let dynamicLookbackMs: Int64 = 400

    public let pixelDeltaThreshold: Int
    public let stableThreshold: Double
    public let activeThreshold: Double
    public let transientThreshold: Double
    public let stableFrameCount: Int
    public let dynamicLookbackMs: Int64

    public init(
        pixelDeltaThreshold: Int = FrameStateClassifier.pixelDeltaThreshold,
        stableThreshold: Double = FrameStateClassifier.stableThreshold,
        activeThreshold: Double = FrameStateClassifier.activeThreshold,
        transientThreshold: Double = FrameStateClassifier.transientThreshold,
        stableFrameCount: Int = FrameStateClassifier.stableFrameCount,
        dynamicLookbackMs: Int64 = FrameStateClassifier.dynamicLookbackMs
    ) {
        self.pixelDeltaThreshold = pixelDeltaThreshold
        self.stableThreshold = stableThreshold
        self.activeThreshold = activeThreshold
        self.transientThreshold = transientThreshold
        self.stableFrameCount = stableFrameCount
        self.dynamicLookbackMs = dynamicLookbackMs
    }

    public static func downsampleBGRA(
        _ baseAddress: UnsafePointer<UInt8>,
        width: Int,
        height: Int,
        bytesPerRow: Int
    ) -> [UInt8] {
        guard width > 0, height > 0 else {
            return [UInt8](repeating: 0, count: cellCount)
        }
        var grid = [UInt8](repeating: 0, count: cellCount)
        for gy in 0..<gridHeight {
            let py = min(height - 1, ((gy * 2 + 1) * height) / (gridHeight * 2))
            let rowPtr = baseAddress.advanced(by: py * bytesPerRow)
            let rowOffset = gy * gridWidth
            for gx in 0..<gridWidth {
                let px = min(width - 1, ((gx * 2 + 1) * width) / (gridWidth * 2))
                let p = rowPtr.advanced(by: px * 4)
                let b = Int(p[0])
                let g = Int(p[1])
                let r = Int(p[2])
                grid[rowOffset + gx] = UInt8((299 * r + 587 * g + 114 * b) / 1000)
            }
        }
        return grid
    }

    public static func diffRatio(
        _ a: [UInt8],
        _ b: [UInt8],
        maskedCells: Set<Int> = [],
        pixelDeltaThreshold: Int = FrameStateClassifier.pixelDeltaThreshold
    ) -> Double {
        let count = min(a.count, b.count)
        guard count > 0 else { return 0.0 }
        var changed = 0
        for i in 0..<count {
            if maskedCells.contains(i) { continue }
            if abs(Int(a[i]) - Int(b[i])) >= pixelDeltaThreshold {
                changed += 1
            }
        }
        return Double(changed) / Double(count)
    }

    public func diffRatio(_ a: [UInt8], _ b: [UInt8], maskedCells: Set<Int> = []) -> Double {
        Self.diffRatio(a, b, maskedCells: maskedCells, pixelDeltaThreshold: pixelDeltaThreshold)
    }

    public func detectPeriodicNoiseMask<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>]
    ) -> Set<Int> {
        let sequence = [baseline] + window
        guard sequence.count >= 3 else { return [] }
        let cellTotal = min(sequence[0].grid.count, Self.cellCount)
        guard cellTotal > 0 else { return [] }

        var seenInTinyStep = Set<Int>()
        var oscillating = Set<Int>()

        for t in 1..<sequence.count {
            let prev = sequence[t - 1].grid
            let curr = sequence[t].grid
            var stepChanged: [Int] = []
            for i in 0..<min(prev.count, curr.count) {
                if abs(Int(prev[i]) - Int(curr[i])) >= pixelDeltaThreshold {
                    stepChanged.append(i)
                }
            }
            let ratio = Double(stepChanged.count) / Double(cellTotal)
            guard ratio > 0.0 && ratio < activeThreshold else { continue }

            for idx in stepChanged {
                let lookbackStart = max(0, t - 12)
                var reverted = false
                if t >= 2 {
                    for k in lookbackStart..<(t - 1) {
                        if abs(Int(curr[idx]) - Int(sequence[k].grid[idx])) < pixelDeltaThreshold {
                            reverted = true
                            break
                        }
                    }
                }
                if reverted || seenInTinyStep.contains(idx) {
                    oscillating.insert(idx)
                }
                seenInTinyStep.insert(idx)
            }
        }

        let maskRatio = Double(oscillating.count) / Double(cellTotal)
        if maskRatio < activeThreshold {
            return oscillating
        }
        return []
    }

    public func shouldSettleEarly<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>]
    ) -> Bool {
        guard window.count >= stableFrameCount + 1 else { return false }
        let mask = detectPeriodicNoiseMask(baseline: baseline, window: window)
        let hasOnset = window.contains { diffRatio(baseline.grid, $0.grid, maskedCells: mask) >= activeThreshold }
        guard hasOnset else { return false }

        let tailStart = window.count - stableFrameCount
        for i in tailStart..<window.count {
            if diffRatio(window[i - 1].grid, window[i].grid, maskedCells: mask) >= stableThreshold {
                return false
            }
        }
        return true
    }

    public func isWaitSettled<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>],
        nowMs: Int64,
        settleHoldMs: Int64 = 280
    ) -> Bool {
        guard !window.isEmpty else { return false }
        let mask = detectPeriodicNoiseMask(baseline: baseline, window: window)
        var sawChange = false
        var lastChangeMs: Int64 = baseline.timestampMs
        var prevGrid = baseline.grid

        for frame in window {
            let fromBase = diffRatio(baseline.grid, frame.grid, maskedCells: mask)
            let fromPrev = diffRatio(prevGrid, frame.grid, maskedCells: mask)
            if fromBase >= activeThreshold {
                if !sawChange || fromPrev >= stableThreshold {
                    sawChange = true
                    lastChangeMs = frame.timestampMs
                }
            } else if sawChange && fromPrev >= stableThreshold {
                lastChangeMs = frame.timestampMs
            }
            prevGrid = frame.grid
        }
        return sawChange && (nowMs - lastChangeMs) >= settleHoldMs
    }

    public func isActivelyMoving<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>],
        nowMs: Int64,
        recencyMs: Int64 = 120
    ) -> Bool {
        guard window.count >= 2 else { return false }
        let mask = detectPeriodicNoiseMask(baseline: baseline, window: window)
        var sawOnset = false
        var changeCount = 0
        var lastChangeMs: Int64 = baseline.timestampMs
        var prevGrid = baseline.grid

        for frame in window {
            let fromBase = diffRatio(baseline.grid, frame.grid, maskedCells: mask)
            let fromPrev = diffRatio(prevGrid, frame.grid, maskedCells: mask)
            if fromBase >= activeThreshold {
                sawOnset = true
            }
            if fromPrev >= stableThreshold {
                changeCount += 1
                lastChangeMs = frame.timestampMs
            }
            prevGrid = frame.grid
        }
        return sawOnset && changeCount >= 2 && (nowMs - lastChangeMs) <= recencyMs
    }

    public func classify<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>]
    ) -> ClassificationResult<Payload> {
        guard let latest = window.last else {
            return ClassificationResult(
                status: .noChange,
                selectedFrames: [baseline],
                diffRatio: 0.0,
                timestampsMs: [baseline.timestampMs]
            )
        }

        let mask = detectPeriodicNoiseMask(baseline: baseline, window: window)

        var stepDiffs: [Double] = []
        stepDiffs.reserveCapacity(window.count)
        for i in 0..<window.count {
            let prevGrid = (i == 0) ? baseline.grid : window[i - 1].grid
            stepDiffs.append(diffRatio(prevGrid, window[i].grid, maskedCells: mask))
        }

        var baselineDiffs: [Double] = []
        baselineDiffs.reserveCapacity(window.count)
        var onsetIndex: Int?
        var peakBaselineDiff = 0.0
        for i in 0..<window.count {
            let d = diffRatio(baseline.grid, window[i].grid, maskedCells: mask)
            baselineDiffs.append(d)
            if d > peakBaselineDiff {
                peakBaselineDiff = d
            }
            if onsetIndex == nil && d >= activeThreshold {
                onsetIndex = i
            }
        }

        let peakStepDiff = stepDiffs.max() ?? 0.0
        if onsetIndex == nil && peakStepDiff < activeThreshold {
            return ClassificationResult(
                status: .noChange,
                selectedFrames: [latest],
                diffRatio: peakBaselineDiff,
                timestampsMs: [latest.timestampMs]
            )
        }

        let tailSteps = Array(stepDiffs.suffix(stableFrameCount))
        let isTailDynamic = tailSteps.count >= stableFrameCount && tailSteps.allSatisfy { $0 > activeThreshold }
        let isTailSettled = tailSteps.count >= stableFrameCount && tailSteps.allSatisfy { $0 < stableThreshold }

        if isTailDynamic || (!isTailSettled && (tailSteps.last ?? 0.0) > activeThreshold) {
            let selected = selectDynamicPair(baseline: baseline, window: window, latest: latest)
            return ClassificationResult(
                status: .dynamic,
                selectedFrames: selected,
                diffRatio: tailSteps.last ?? peakStepDiff,
                timestampsMs: selected.map(\.timestampMs)
            )
        }

        let finalDiff = baselineDiffs.last ?? peakBaselineDiff
        let scanStart = onsetIndex ?? 0
        var bestTransientIndex: Int?
        var bestTransientScore = 0.0
        for i in scanStart..<(window.count - 1) {
            let fromBase = baselineDiffs[i]
            let fromLatest = diffRatio(window[i].grid, latest.grid, maskedCells: mask)
            if fromBase > transientThreshold && fromLatest > transientThreshold && finalDiff < fromBase * 0.5 {
                let score = min(fromBase, fromLatest)
                if score > bestTransientScore {
                    bestTransientScore = score
                    bestTransientIndex = i
                }
            }
        }

        if let peakIdx = bestTransientIndex {
            let peakFrame = window[peakIdx]
            return ClassificationResult(
                status: .transient,
                selectedFrames: [peakFrame, latest],
                diffRatio: baselineDiffs[peakIdx],
                timestampsMs: [peakFrame.timestampMs, latest.timestampMs]
            )
        }

        if finalDiff < activeThreshold {
            return ClassificationResult(
                status: .noChange,
                selectedFrames: [latest],
                diffRatio: finalDiff,
                timestampsMs: [latest.timestampMs]
            )
        }

        return ClassificationResult(
            status: .static,
            selectedFrames: [latest],
            diffRatio: finalDiff,
            timestampsMs: [latest.timestampMs]
        )
    }

    private func selectDynamicPair<Payload: Sendable>(
        baseline: FrameRecord<Payload>,
        window: [FrameRecord<Payload>],
        latest: FrameRecord<Payload>
    ) -> [FrameRecord<Payload>] {
        let targetMs = latest.timestampMs - dynamicLookbackMs
        let candidates = window.count >= 2 ? Array(window.dropLast()) : [baseline]
        let earlier = candidates.min {
            abs($0.timestampMs - targetMs) < abs($1.timestampMs - targetMs)
        } ?? baseline
        return [earlier, latest]
    }
}

public struct AXSnapshotItem: Codable, Sendable, Equatable {
    public let key: String
    public let line: String

    public init(key: String, line: String) {
        self.key = key
        self.line = line
    }
}

public struct CaptureAXSnapshotResult: Codable, Sendable, Equatable {
    public let items: [AXSnapshotItem]
    public let moreBelow: Bool
    public let moreRight: Bool

    public init(items: [AXSnapshotItem] = [], moreBelow: Bool = false, moreRight: Bool = false) {
        self.items = items
        self.moreBelow = moreBelow
        self.moreRight = moreRight
    }

    enum CodingKeys: String, CodingKey {
        case items
        case moreBelow = "more_below"
        case moreRight = "more_right"
    }
}

public struct RawAXControl: Sendable, Equatable {
    public let role: String
    public let label: String
    public let value: String?
    public let disabled: Bool
    public let checked: Bool?
    public let selected: Bool
    public let expanded: Bool
    public let x: Int
    public let y: Int

    public init(
        role: String,
        label: String,
        value: String? = nil,
        disabled: Bool = false,
        checked: Bool? = nil,
        selected: Bool = false,
        expanded: Bool = false,
        x: Int,
        y: Int
    ) {
        self.role = role
        self.label = label
        self.value = value
        self.disabled = disabled
        self.checked = checked
        self.selected = selected
        self.expanded = expanded
        self.x = x
        self.y = y
    }
}

public enum AXSnapshotFormatter {
    public static let maxItems = 55
    public static let maxLabelChars = 40
    public static let maxValueChars = 24

    public static func normalizeRole(_ axRole: String) -> String? {
        switch axRole {
        case "AXButton", "AXDisclosureTriangle": return "button"
        case "AXLink": return "link"
        case "AXTextField", "AXSearchField": return "input"
        case "AXTextArea": return "textarea"
        case "AXComboBox", "AXPopUpButton": return "combobox"
        case "AXCheckBox": return "checkbox"
        case "AXRadioButton": return "radio"
        case "AXSwitch": return "switch"
        case "AXTab": return "tab"
        case "AXMenuItem": return "menuitem"
        case "AXSlider", "AXIncrementor": return "slider"
        default: return nil
        }
    }

    public static func cleanText(_ raw: String, maxChars: Int) -> String {
        let collapsed = raw
            .components(separatedBy: .whitespacesAndNewlines)
            .filter { !$0.isEmpty }
            .joined(separator: " ")
        guard collapsed.count > maxChars else { return collapsed }
        return String(collapsed.prefix(maxChars)) + "…"
    }

    public static func format(
        controls: [RawAXControl],
        moreBelow: Bool = false,
        moreRight: Bool = false
    ) -> CaptureAXSnapshotResult {
        struct Entry {
            let key: String
            let line: String
            let x: Int
            let y: Int
        }

        var seenPts = Set<String>()
        var entries: [Entry] = []
        entries.reserveCapacity(min(controls.count, maxItems))

        for ctrl in controls {
            guard let role = normalizeRole(ctrl.role) else { continue }
            let label = cleanText(ctrl.label, maxChars: maxLabelChars)
            let ptKey = "\(role)@\(ctrl.x / 4),\(ctrl.y / 4)"
            guard seenPts.insert(ptKey).inserted else { continue }

            var states: [String] = []
            if ctrl.disabled { states.append("disabled") }
            if let checked = ctrl.checked {
                states.append(checked ? "checked" : "unchecked")
            }
            if ctrl.selected { states.append("selected") }
            if ctrl.expanded { states.append("expanded") }
            if let rawVal = ctrl.value {
                let val = cleanText(rawVal, maxChars: maxValueChars)
                if !val.isEmpty {
                    states.append("val=\"\(val)\"")
                }
            }

            let labelPart = label.isEmpty ? "" : " \"\(label)\""
            let statePart = states.isEmpty ? "" : " [\(states.joined(separator: ","))]"
            let line = "\(role)\(labelPart)\(statePart) (\(ctrl.x),\(ctrl.y))"
            let key = "\(role)|\(label)|\(ctrl.y / 12)"
            entries.append(Entry(key: key, line: line, x: ctrl.x, y: ctrl.y))
        }

        entries.sort { a, b in
            if abs(a.y - b.y) > 8 {
                return a.y < b.y
            }
            return a.x < b.x
        }

        let trimmed = entries.prefix(maxItems).map { AXSnapshotItem(key: $0.key, line: $0.line) }
        return CaptureAXSnapshotResult(items: trimmed, moreBelow: moreBelow, moreRight: moreRight)
    }
}

public struct DisplayRect: Sendable, Equatable {
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }

    public var minX: Double { x }
    public var minY: Double { y }
    public var maxX: Double { x + max(0.0, width) }
    public var maxY: Double { y + max(0.0, height) }

    public func contains(x px: Double, y py: Double) -> Bool {
        px >= minX && px < maxX && py >= minY && py < maxY
    }

    public func clampPoint(x px: Double, y py: Double) -> (x: Double, y: Double) {
        let hiX = max(minX, maxX - 1.0)
        let hiY = max(minY, maxY - 1.0)
        return (min(max(px, minX), hiX), min(max(py, minY), hiY))
    }
}

public enum VirtualDisplayGeometry {
    public static func computeDiagonalParkingOrigin(physicalBounds: [DisplayRect]) -> (x: Int32, y: Int32) {
        guard let first = physicalBounds.first else {
            return (0, 0)
        }
        var maxRight = first.maxX
        var maxBottom = first.maxY
        for rect in physicalBounds.dropFirst() {
            maxRight = max(maxRight, rect.maxX)
            maxBottom = max(maxBottom, rect.maxY)
        }
        return (Int32(maxRight.rounded()), Int32(maxBottom.rounded()))
    }

    public static func clampToNearestPhysical(
        x: Double,
        y: Double,
        physicalBounds: [DisplayRect]
    ) -> (x: Double, y: Double) {
        guard !physicalBounds.isEmpty else {
            return (x, y)
        }
        for rect in physicalBounds where rect.contains(x: x, y: y) {
            return (x, y)
        }
        var bestPoint = physicalBounds[0].clampPoint(x: x, y: y)
        let dx0 = bestPoint.x - x
        let dy0 = bestPoint.y - y
        var bestDistSq = dx0 * dx0 + dy0 * dy0
        for rect in physicalBounds.dropFirst() {
            let cand = rect.clampPoint(x: x, y: y)
            let dx = cand.x - x
            let dy = cand.y - y
            let distSq = dx * dx + dy * dy
            if distSq < bestDistSq {
                bestDistSq = distSq
                bestPoint = cand
            }
        }
        return bestPoint
    }
}

public enum HumanInputPolicy {
    public static let postWarpSuppressionMs: Int64 = 45

    public static func isSyntheticSuppressed(
        depth: Int,
        nowMs: Int64,
        suppressionUntilMs: Int64
    ) -> Bool {
        depth > 0 || nowMs < suppressionUntilMs
    }

    public static func shouldRestoreCursor(
        chunkStartMs: Int64,
        lastHumanEventMs: Int64
    ) -> Bool {
        lastHumanEventMs < chunkStartMs
    }

    public static func shouldRestoreForeground(
        chunkStartMs: Int64,
        lastHumanFocusActionMs: Int64
    ) -> Bool {
        lastHumanFocusActionMs < chunkStartMs
    }
}
