import CoreGraphics
import CoreMedia
import CoreVideo
import DisplayMacCore
import Foundation
import ImageIO
@preconcurrency import ScreenCaptureKit
import UniformTypeIdentifiers

public struct SendableCGImage: @unchecked Sendable {
    public let cgImage: CGImage
    public init(_ cgImage: CGImage) {
        self.cgImage = cgImage
    }
}

public typealias CapturedFrame = FrameRecord<SendableCGImage>

public final class FrameStream: @unchecked Sendable {
    public typealias PreviewHandler = @Sendable (_ jpeg: Data, _ width: Int, _ height: Int, _ seq: UInt64) -> Void

    private enum PreviewAction: Sendable {
        case none
        case encode(handler: PreviewHandler, image: SendableCGImage, width: Int, height: Int, seq: UInt64)
        case schedule(waitMs: Int)
    }

    private let lock = NSLock()
    private let captureQueue = DispatchQueue(label: "com.hachimi.display.capture", qos: .userInteractive)
    private let previewQueue = DispatchQueue(label: "com.hachimi.display.preview", qos: .utility)

    private var ringBuffer = FrameRingBuffer<SendableCGImage>(maxCapacity: 60, maxAgeMs: 2_000)
    private var nextSeq: UInt64 = 1
    private var latestContentSeq: UInt64 = 0
    private var lastPreviewSentMs: Int64 = 0
    private var lastPreviewedSeq: UInt64 = 0
    private var previewEncoding = false
    private var previewScheduled = false
    private let previewMinIntervalMs: Int64 = 20

    private var stream: SCStream?
    private var outputProxy: StreamOutputProxy?
    private var activeFilter: SCContentFilter?
    private var activeConfig: SCStreamConfiguration?
    private var activeDisplayID: CGDirectDisplayID = 0
    private var targetWidth: Int = 1280
    private var targetHeight: Int = 800
    private var streamHealthy = false
    private var previewHandler: PreviewHandler?

    public init() {}

    public func setPreviewHandler(_ handler: PreviewHandler?) {
        lock.withLock { self.previewHandler = handler }
    }

    public func start(displayID: CGDirectDisplayID, width: Int, height: Int) async throws {
        await stop()

        var matchedDisplay: SCDisplay?
        for attempt in 0..<20 {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            if let found = content.displays.first(where: { $0.displayID == displayID }) {
                matchedDisplay = found
                break
            }
            if attempt < 19 {
                try? await Task.sleep(for: .milliseconds(75))
            }
        }

        guard let scDisplay = matchedDisplay else {
            if displayID != CGMainDisplayID() {
                throw NSError(
                    domain: "HachimiFrameStream",
                    code: 3,
                    userInfo: [NSLocalizedDescriptionKey: "Virtual display \(displayID) not available in ScreenCaptureKit"]
                )
            }
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            guard let fallback = content.displays.first else {
                throw NSError(
                    domain: "HachimiFrameStream",
                    code: 1,
                    userInfo: [NSLocalizedDescriptionKey: "No shareable display found for displayID \(displayID)"]
                )
            }
            try await startStream(display: fallback, width: width, height: height)
            return
        }

        try await startStream(display: scDisplay, width: width, height: height)
    }

    public func stop() async {
        let existingStream: SCStream? = lock.withLock {
            let s = self.stream
            self.stream = nil
            self.outputProxy = nil
            self.activeFilter = nil
            self.activeConfig = nil
            self.latestContentSeq = 0
            self.lastPreviewedSeq = 0
            self.lastPreviewSentMs = 0
            self.previewScheduled = false
            self.streamHealthy = false
            return s
        }
        if let s = existingStream {
            try? await s.stopCapture()
        }
    }

    public func latestFrame() -> CapturedFrame? {
        lock.withLock { ringBuffer.latest }
    }

    public func frames(sinceMs: Int64) -> [CapturedFrame] {
        lock.withLock { ringBuffer.frames(sinceMs: sinceMs) }
    }

    public func recordHeartbeatIfIdle() {
        let now = Self.nowMs()
        lock.withLock {
            guard let last = ringBuffer.latest else { return }
            if now - last.timestampMs >= 30 {
                let seq = nextSeq
                nextSeq += 1
                let synthetic = CapturedFrame(
                    seq: seq,
                    timestampMs: now,
                    width: last.width,
                    height: last.height,
                    grid: last.grid,
                    payload: last.payload
                )
                ringBuffer.append(synthetic)
            }
        }
    }

    public func captureLatestOrScreenshot() async throws -> CapturedFrame {
        let (isHealthy, cachedFrame) = lock.withLock { (streamHealthy, ringBuffer.latest) }
        if isHealthy, let cached = cachedFrame {
            return cached
        }

        if isHealthy {
            for _ in 0..<10 {
                try? await Task.sleep(for: .milliseconds(30))
                let (stillHealthy, retryFrame) = lock.withLock { (streamHealthy, ringBuffer.latest) }
                if !stillHealthy {
                    break
                }
                if let cached = retryFrame {
                    return cached
                }
            }
        }

        let pair: (SCContentFilter, SCStreamConfiguration)? = lock.withLock {
            guard let f = activeFilter, let c = activeConfig else { return nil }
            return (f, c)
        }
        guard let (filter, config) = pair else {
            throw NSError(
                domain: "HachimiFrameStream",
                code: 2,
                userInfo: [NSLocalizedDescriptionKey: "Capture stream is not initialized"]
            )
        }

        let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
        let grid = Self.downsampleCGImage(image)
        let now = Self.nowMs()
        let (frame, action) = lock.withLock { () -> (CapturedFrame, PreviewAction) in
            let seq = nextSeq
            nextSeq += 1
            let rec = CapturedFrame(
                seq: seq,
                timestampMs: now,
                width: image.width,
                height: image.height,
                grid: grid,
                payload: SendableCGImage(image)
            )
            ringBuffer.append(rec)
            latestContentSeq = seq
            return (rec, dispatchPreviewIfNeededLocked())
        }
        executePreviewAction(action)
        return frame
    }

    public func emitPreviewSnapshot() async {
        let pair: (SCContentFilter, SCStreamConfiguration)? = lock.withLock {
            guard let f = activeFilter, let c = activeConfig else { return nil }
            return (f, c)
        }
        guard let (filter, config) = pair else { return }
        guard let image = try? await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config) else {
            return
        }
        let grid = Self.downsampleCGImage(image)
        let now = Self.nowMs()
        let action = lock.withLock { () -> PreviewAction in
            guard self.activeFilter != nil else { return .none }
            let seq = nextSeq
            nextSeq += 1
            let rec = CapturedFrame(
                seq: seq,
                timestampMs: now,
                width: image.width,
                height: image.height,
                grid: grid,
                payload: SendableCGImage(image)
            )
            ringBuffer.append(rec)
            latestContentSeq = seq
            return dispatchPreviewIfNeededLocked()
        }
        executePreviewAction(action)
    }

    public static func encodePNG(_ image: CGImage) -> Data? {
        let data = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(
            data as CFMutableData,
            UTType.png.identifier as CFString,
            1,
            nil
        ) else {
            return nil
        }
        CGImageDestinationAddImage(dest, image, nil)
        guard CGImageDestinationFinalize(dest) else { return nil }
        return data as Data
    }

    public static func encodeJPEG(_ image: CGImage, quality: Double = 0.65) -> Data? {
        let data = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(
            data as CFMutableData,
            UTType.jpeg.identifier as CFString,
            1,
            nil
        ) else {
            return nil
        }
        let opts: [CFString: Any] = [kCGImageDestinationLossyCompressionQuality: quality]
        CGImageDestinationAddImage(dest, image, opts as CFDictionary)
        guard CGImageDestinationFinalize(dest) else { return nil }
        return data as Data
    }

    public static func cropAndZoom2x(_ image: CGImage, box: ZoomBox) -> CGImage? {
        let w = image.width
        let h = image.height
        guard w > 1, h > 1 else { return nil }

        let x1 = max(0.0, min(Double(w), min(box.x1, box.x2)))
        let y1 = max(0.0, min(Double(h), min(box.y1, box.y2)))
        let x2 = max(0.0, min(Double(w), max(box.x1, box.x2)))
        let y2 = max(0.0, min(Double(h), max(box.y1, box.y2)))

        let px1 = max(0, min(w - 1, Int(x1.rounded(.down))))
        let py1 = max(0, min(h - 1, Int(y1.rounded(.down))))
        let px2 = max(px1 + 1, min(w, Int(x2.rounded(.up))))
        let py2 = max(py1 + 1, min(h, Int(y2.rounded(.up))))

        let cropRect = CGRect(x: px1, y: py1, width: px2 - px1, height: py2 - py1)
        guard let cropped = image.cropping(to: cropRect) else { return nil }

        let outW = min(2560, cropped.width * 2)
        let outH = min(1600, cropped.height * 2)
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        let bitmapInfo = CGBitmapInfo(
            rawValue: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.noneSkipFirst.rawValue
        )
        guard let ctx = CGContext(
            data: nil,
            width: outW,
            height: outH,
            bitsPerComponent: 8,
            bytesPerRow: outW * 4,
            space: colorSpace,
            bitmapInfo: bitmapInfo.rawValue
        ) else {
            return cropped
        }
        ctx.interpolationQuality = .high
        ctx.draw(cropped, in: CGRect(x: 0, y: 0, width: outW, height: outH))
        return ctx.makeImage() ?? cropped
    }

    public static func nowMs() -> Int64 {
        Int64(Date().timeIntervalSince1970 * 1000.0)
    }

    private func startStream(display: SCDisplay, width: Int, height: Int) async throws {
        let filter = SCContentFilter(display: display, excludingWindows: [])
        let config = SCStreamConfiguration()
        config.width = max(320, width)
        config.height = max(240, height)
        config.minimumFrameInterval = CMTime(value: 1, timescale: 60)
        config.queueDepth = 4
        config.pixelFormat = kCVPixelFormatType_32BGRA
        config.showsCursor = false

        let proxy = StreamOutputProxy(owner: self)
        let newStream = SCStream(filter: filter, configuration: config, delegate: proxy)
        try newStream.addStreamOutput(proxy, type: .screen, sampleHandlerQueue: captureQueue)
        try await newStream.startCapture()

        lock.withLock {
            self.stream = newStream
            self.outputProxy = proxy
            self.activeFilter = filter
            self.activeConfig = config
            self.activeDisplayID = display.displayID
            self.targetWidth = config.width
            self.targetHeight = config.height
            self.ringBuffer = FrameRingBuffer<SendableCGImage>(maxCapacity: 60, maxAgeMs: 2_000)
            self.latestContentSeq = 0
            self.lastPreviewedSeq = 0
            self.lastPreviewSentMs = 0
            self.previewScheduled = false
            self.streamHealthy = true
        }

        Task.detached(priority: .utility) { [weak self] in
            try? await Task.sleep(for: .milliseconds(120))
            guard let self, self.latestFrame() == nil else { return }
            await self.emitPreviewSnapshot()
        }
    }

    private func dispatchPreviewIfNeededLocked() -> PreviewAction {
        guard let handler = previewHandler,
              !previewEncoding,
              let latest = ringBuffer.latest,
              latestContentSeq > lastPreviewedSeq else {
            return .none
        }

        let now = Self.nowMs()
        let elapsed = now - lastPreviewSentMs
        if elapsed < 0 || elapsed >= previewMinIntervalMs {
            previewEncoding = true
            previewScheduled = false
            lastPreviewSentMs = now
            lastPreviewedSeq = latest.seq
            return .encode(
                handler: handler,
                image: latest.payload,
                width: latest.width,
                height: latest.height,
                seq: latest.seq
            )
        }

        if !previewScheduled {
            previewScheduled = true
            let waitMs = max(1, Int(previewMinIntervalMs - elapsed))
            return .schedule(waitMs: waitMs)
        }

        return .none
    }

    private func executePreviewAction(_ action: PreviewAction) {
        switch action {
        case .none:
            return
        case let .encode(handler, image, width, height, seq):
            previewQueue.async { [weak self] in
                if let jpeg = Self.encodeJPEG(image.cgImage, quality: 0.65) {
                    handler(jpeg, width, height, seq)
                }
                guard let self else { return }
                let followUp = self.lock.withLock { () -> PreviewAction in
                    self.previewEncoding = false
                    return self.dispatchPreviewIfNeededLocked()
                }
                self.executePreviewAction(followUp)
            }
        case let .schedule(waitMs):
            previewQueue.asyncAfter(deadline: .now() + .milliseconds(waitMs)) { [weak self] in
                guard let self else { return }
                let followUp = self.lock.withLock { () -> PreviewAction in
                    self.previewScheduled = false
                    return self.dispatchPreviewIfNeededLocked()
                }
                self.executePreviewAction(followUp)
            }
        }
    }

    fileprivate func handleStreamStoppedWithError(_ error: Error, stream stoppedStream: SCStream) {
        lock.withLock {
            if self.stream === stoppedStream {
                self.streamHealthy = false
            }
        }
        let msg = "[hachimi-display-mac] SCStream stopped: \(error.localizedDescription)\n"
        _ = msg.withCString { Darwin.write(STDERR_FILENO, $0, strlen($0)) }
    }

    fileprivate func handleSampleBuffer(_ sampleBuffer: CMSampleBuffer) {
        guard CMSampleBufferIsValid(sampleBuffer) else { return }
        if let attachments = CMSampleBufferGetSampleAttachmentsArray(
            sampleBuffer,
            createIfNecessary: false
        ) as? [[SCStreamFrameInfo: Any]],
           let statusRaw = attachments.first?[.status] as? Int,
           let status = SCFrameStatus(rawValue: statusRaw) {
            if status == .idle {
                recordHeartbeatIfIdle()
                return
            }
            guard status == .complete else { return }
        }

        guard let pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        guard let (cgImage, grid, w, h) = extractFrame(from: pixelBuffer) else { return }

        let now = Self.nowMs()
        let sendable = SendableCGImage(cgImage)
        let action = lock.withLock { () -> PreviewAction in
            let s = nextSeq
            nextSeq += 1
            let rec = CapturedFrame(
                seq: s,
                timestampMs: now,
                width: w,
                height: h,
                grid: grid,
                payload: sendable
            )
            ringBuffer.append(rec)
            latestContentSeq = s
            return dispatchPreviewIfNeededLocked()
        }
        executePreviewAction(action)
    }

    private func extractFrame(from pixelBuffer: CVPixelBuffer) -> (CGImage, [UInt8], Int, Int)? {
        CVPixelBufferLockBaseAddress(pixelBuffer, .readOnly)
        defer { CVPixelBufferUnlockBaseAddress(pixelBuffer, .readOnly) }

        guard let baseAddress = CVPixelBufferGetBaseAddress(pixelBuffer) else { return nil }
        let width = CVPixelBufferGetWidth(pixelBuffer)
        let height = CVPixelBufferGetHeight(pixelBuffer)
        let bytesPerRow = CVPixelBufferGetBytesPerRow(pixelBuffer)
        guard width > 0, height > 0, bytesPerRow >= width * 4 else { return nil }

        let ptr = baseAddress.assumingMemoryBound(to: UInt8.self)
        let grid = FrameStateClassifier.downsampleBGRA(
            ptr,
            width: width,
            height: height,
            bytesPerRow: bytesPerRow
        )

        let totalBytes = bytesPerRow * height
        guard let cfData = CFDataCreate(kCFAllocatorDefault, ptr, totalBytes),
              let provider = CGDataProvider(data: cfData) else {
            return nil
        }

        let bitmapInfo = CGBitmapInfo(
            rawValue: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.noneSkipFirst.rawValue
        )
        guard let image = CGImage(
            width: width,
            height: height,
            bitsPerComponent: 8,
            bitsPerPixel: 32,
            bytesPerRow: bytesPerRow,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: bitmapInfo,
            provider: provider,
            decode: nil,
            shouldInterpolate: false,
            intent: .defaultIntent
        ) else {
            return nil
        }
        return (image, grid, width, height)
    }

    private static func downsampleCGImage(_ image: CGImage) -> [UInt8] {
        let gw = FrameStateClassifier.gridWidth
        let gh = FrameStateClassifier.gridHeight
        let bpr = gw * 4
        var raw = [UInt8](repeating: 0, count: bpr * gh)
        let bitmapInfo = CGBitmapInfo(
            rawValue: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.noneSkipFirst.rawValue
        )
        raw.withUnsafeMutableBytes { buf in
            guard let base = buf.baseAddress,
                  let ctx = CGContext(
                    data: base,
                    width: gw,
                    height: gh,
                    bitsPerComponent: 8,
                    bytesPerRow: bpr,
                    space: CGColorSpaceCreateDeviceRGB(),
                    bitmapInfo: bitmapInfo.rawValue
                  ) else {
                return
            }
            ctx.interpolationQuality = .low
            ctx.draw(image, in: CGRect(x: 0, y: 0, width: gw, height: gh))
        }
        return raw.withUnsafeBufferPointer { buf in
            guard let base = buf.baseAddress else {
                return [UInt8](repeating: 0, count: FrameStateClassifier.cellCount)
            }
            return FrameStateClassifier.downsampleBGRA(base, width: gw, height: gh, bytesPerRow: bpr)
        }
    }
}

private final class StreamOutputProxy: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    private weak var owner: FrameStream?

    init(owner: FrameStream) {
        self.owner = owner
    }

    func stream(
        _ stream: SCStream,
        didOutputSampleBuffer sampleBuffer: CMSampleBuffer,
        of type: SCStreamOutputType
    ) {
        guard type == .screen else { return }
        owner?.handleSampleBuffer(sampleBuffer)
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        if let owner {
            owner.handleStreamStoppedWithError(error, stream: stream)
        } else {
            let msg = "[hachimi-display-mac] SCStream stopped: \(error.localizedDescription)\n"
            _ = msg.withCString { Darwin.write(STDERR_FILENO, $0, strlen($0)) }
        }
    }
}
