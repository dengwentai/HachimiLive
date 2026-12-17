import AppKit
import ApplicationServices
import CoreGraphics
import Darwin
import DisplayMacCore
import Foundation
import ScreenCaptureKit

private func logErr(_ message: String) {
    let line = "[hachimi-display-mac] \(message)\n"
    _ = line.withCString { Darwin.write(STDERR_FILENO, $0, strlen($0)) }
}

private final class SerialTaskQueue: @unchecked Sendable {
    private let lock = NSLock()
    private var tail: Task<Void, Never>?

    func enqueue(
        priority: TaskPriority = .userInitiated,
        _ operation: @escaping @Sendable () async -> Void
    ) {
        lock.withLock {
            let previous = tail
            tail = Task.detached(priority: priority) {
                await previous?.value
                await operation()
            }
        }
    }
}

private final class SidecarServer: @unchecked Sendable {
    private let stdoutLock = NSLock()
    private let portalEmitQueue = DispatchQueue(label: "com.hachimi.display.portal-emit", qos: .userInteractive)
    private let mutationQueue = SerialTaskQueue()
    private let displayManager = VirtualDisplayManager()
    private let windowManager = WindowManager()
    private let frameStream = FrameStream()
    private let executor: HybridExecutor
    private let startupGuardLock = NSLock()
    private var startupGuardGen: UInt64 = 0
    private var userPlacedOnVirtual: Bool = false
    private var sigIntSource: DispatchSourceSignal?
    private var sigTermSource: DispatchSourceSignal?

    init() {
        self.executor = HybridExecutor(windowManager: windowManager, frameStream: frameStream)
        frameStream.setPreviewHandler { [weak self] jpeg, width, height, seq in
            self?.emitEvent(
                method: "preview_frame",
                payload: PreviewFrameEvent(width: width, height: height, seq: seq),
                frames: [jpeg]
            )
        }
        frameStream.setWatchHandler { [weak self] jpeg, width, height, seq, diffRatio in
            self?.emitEvent(
                method: "watch_event",
                payload: WatchFrameEvent(
                    seq: seq,
                    width: width,
                    height: height,
                    status: FrameStatus.static.rawValue,
                    diffRatio: diffRatio
                ),
                frames: [jpeg]
            )
        }
        executor.setHumanInterruptHandler { [weak self] reason in
            self?.emitEvent(
                method: "human_interrupt",
                payload: HumanInterruptEvent(reason: reason),
                frames: []
            )
        }
        executor.setPortalCursorHandler { [weak self] event in
            guard let self else { return }
            self.portalEmitQueue.async { [weak self] in
                self?.emitEvent(
                    method: "portal_cursor",
                    payload: event,
                    frames: []
                )
            }
        }
        executor.setAgentCursorHandler { [weak self] event in
            self?.emitEvent(
                method: "agent_cursor",
                payload: event,
                frames: []
            )
        }
    }

    func start() {
        installSignalHandlers()
        let reader = Thread { [weak self] in
            self?.readLoop()
        }
        reader.name = "hachimi.stdin.reader"
        reader.qualityOfService = .userInteractive
        reader.start()
    }

    func shutdownAndExit(_ code: Int32 = 0) {
        executor.exitPortalIfActive()
        executor.stopEventTap()
        let activeDisplayID = displayManager.activeDisplayID
        let wasVirtual = displayManager.isVirtualActive
        let sem = DispatchSemaphore(value: 0)
        Task.detached { [windowManager, frameStream] in
            if wasVirtual {
                _ = await windowManager.evacuateVirtualDisplay(
                    virtualDisplayID: activeDisplayID,
                    isVirtual: true
                )
            }
            await frameStream.stop()
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + 1.0)
        displayManager.teardown()
        Darwin._exit(code)
    }

    private func installSignalHandlers() {
        _ = Darwin.signal(SIGPIPE, SIG_IGN)
        _ = Darwin.signal(SIGINT, SIG_IGN)
        _ = Darwin.signal(SIGTERM, SIG_IGN)

        let intSource = DispatchSource.makeSignalSource(signal: SIGINT, queue: .global(qos: .utility))
        intSource.setEventHandler { [weak self] in
            self?.shutdownAndExit(0)
        }
        intSource.resume()
        sigIntSource = intSource

        let termSource = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .global(qos: .utility))
        termSource.setEventHandler { [weak self] in
            self?.shutdownAndExit(0)
        }
        termSource.resume()
        sigTermSource = termSource
    }

    private func readLoop() {
        while true {
            do {
                guard let frame = try WireCodec.readFrame(fromFD: STDIN_FILENO) else {
                    shutdownAndExit(0)
                    return
                }
                handleIncomingFrame(frame)
            } catch {
                logErr("stdin read error: \(error)")
                shutdownAndExit(1)
                return
            }
        }
    }

    private func handleIncomingFrame(_ frame: WireFrame) {
        let req = frame.header
        guard req.kind == "req" else { return }

        switch req.method {
        case "ping":
            sendResponse(id: req.id, method: req.method, result: OkResult(ok: true))

        case "cancel_chunk":
            let chunkID: UInt64
            if let params = req.params, let decoded = try? params.decode(CancelChunkParams.self) {
                chunkID = decoded.chunkID
            } else {
                chunkID = 0
            }
            executor.cancelChunk(chunkID: chunkID)
            sendResponse(id: req.id, method: req.method, result: OkResult(ok: true))

        case "execute_chunk", "inject_input", "move_window", "launch_app":
            mutationQueue.enqueue(priority: .userInitiated) { [weak self] in
                await self?.dispatchAsyncRPC(req)
            }

        default:
            Task.detached(priority: .userInitiated) { [weak self] in
                await self?.dispatchAsyncRPC(req)
            }
        }
    }

    private func dispatchAsyncRPC(_ req: WireHeader) async {
        do {
            switch req.method {
            case "init_display":
                let params: InitDisplayParams
                if let raw = req.params {
                    params = try raw.decode(InitDisplayParams.self)
                } else {
                    params = InitDisplayParams()
                }
                executor.exitPortalIfActive()
                let info = await MainActor.run {
                    let result = displayManager.initialize(width: params.width, height: params.height)
                    if result.screenCaptureGranted {
                        executor.setVirtualDisplayID(result.displayID, isVirtual: result.isVirtual)
                        executor.installEventTapOnMainRunLoop()
                    }
                    return result
                }
                if !info.screenCaptureGranted {
                    let res = InitDisplayResult(
                        displayID: info.displayID,
                        width: info.width,
                        height: info.height,
                        virtual: info.isVirtual,
                        axTrusted: info.axTrusted,
                        screenCaptureGranted: false
                    )
                    sendResponse(id: req.id, method: req.method, result: res)
                    return
                }
                do {
                    try await frameStream.start(
                        displayID: info.displayID,
                        width: info.width,
                        height: info.height
                    )
                } catch {
                    executor.exitPortalIfActive()
                    executor.setVirtualDisplayID(0, isVirtual: false)
                    displayManager.teardown()
                    if Self.isScreenCapturePermissionError(error) {
                        let res = InitDisplayResult(
                            displayID: 0,
                            width: info.width,
                            height: info.height,
                            virtual: false,
                            axTrusted: info.axTrusted,
                            screenCaptureGranted: false
                        )
                        sendResponse(id: req.id, method: req.method, result: res)
                        return
                    }
                    throw error
                }
                let guardGen: UInt64 = startupGuardLock.withLock {
                    startupGuardGen &+= 1
                    userPlacedOnVirtual = false
                    return startupGuardGen
                }
                if info.isVirtual {
                    let moved = await windowManager.evacuateVirtualDisplay(
                        virtualDisplayID: info.displayID,
                        isVirtual: true
                    )
                    if moved > 0 {
                        logErr("evacuated \(moved) window(s) from virtual display on startup")
                        await frameStream.emitPreviewSnapshot()
                    }
                    let virtualID = info.displayID
                    Task.detached(priority: .utility) { [weak self] in
                        for delayMs in [300, 600, 900] {
                            try? await Task.sleep(for: .milliseconds(delayMs))
                            guard let self else { return }
                            let shouldSweep = self.startupGuardLock.withLock {
                                self.startupGuardGen == guardGen && !self.userPlacedOnVirtual
                            }
                            guard shouldSweep else { return }
                            let moved = await self.windowManager.evacuateVirtualDisplay(
                                virtualDisplayID: virtualID,
                                isVirtual: true
                            )
                            if moved > 0 {
                                logErr("startup guard evacuated \(moved) restored window(s) from virtual display")
                                await self.frameStream.emitPreviewSnapshot()
                            }
                        }
                    }
                }
                let res = InitDisplayResult(
                    displayID: info.displayID,
                    width: info.width,
                    height: info.height,
                    virtual: info.isVirtual,
                    axTrusted: info.axTrusted,
                    screenCaptureGranted: true
                )
                sendResponse(id: req.id, method: req.method, result: res)

            case "request_permission":
                let kind: String
                if let raw = req.params {
                    let params = try raw.decode(RequestPermissionParams.self)
                    kind = params.kind.lowercased()
                } else {
                    kind = ""
                }
                let status = await MainActor.run {
                    switch kind {
                    case "screen":
                        VirtualDisplayManager.requestScreenCaptureAccess()
                    case "accessibility":
                        VirtualDisplayManager.requestAccessibilityAccess()
                    default:
                        break
                    }
                    return PermissionStatusResult(
                        screenCaptureGranted: VirtualDisplayManager.hasScreenCaptureAccess(),
                        axTrusted: AXIsProcessTrusted()
                    )
                }
                sendResponse(id: req.id, method: req.method, result: status)

            case "list_windows":
                let params: ListWindowsParams
                if let raw = req.params {
                    params = try raw.decode(ListWindowsParams.self)
                } else {
                    params = ListWindowsParams()
                }
                let windows = await windowManager.listWindowsWithThumbnails(
                    virtualDisplayID: displayManager.activeDisplayID,
                    isVirtual: displayManager.isVirtualActive,
                    includeThumbnails: params.includeThumbnails
                )
                sendResponse(id: req.id, method: req.method, result: ListWindowsResult(windows: windows))

            case "inject_input":
                guard let raw = req.params else {
                    sendError(id: req.id, method: req.method, message: "missing params")
                    return
                }
                let params = try raw.decode(InjectInputParams.self)
                let ok = await executor.injectHumanInput(params, displayID: displayManager.activeDisplayID)
                sendResponse(id: req.id, method: req.method, result: OkResult(ok: ok))

            case "move_window":
                guard let raw = req.params else {
                    sendError(id: req.id, method: req.method, message: "missing params")
                    return
                }
                let params = try raw.decode(MoveWindowParams.self)
                if params.toVirtual {
                    startupGuardLock.withLock { userPlacedOnVirtual = true }
                }
                let outcome = await windowManager.moveWindow(
                    windowID: params.windowID,
                    toVirtual: params.toVirtual,
                    virtualDisplayID: displayManager.activeDisplayID,
                    isVirtual: displayManager.isVirtualActive
                )
                switch outcome {
                case .moved:
                    sendResponse(id: req.id, method: req.method, result: OkResult(ok: true))
                    Task.detached(priority: .utility) { [frameStream] in
                        try? await Task.sleep(for: .milliseconds(100))
                        await frameStream.emitPreviewSnapshot()
                    }
                case .missingAccessibility:
                    sendError(
                        id: req.id,
                        method: req.method,
                        message: "Accessibility permission is required to move windows. Enable it in System Settings -> Privacy & Security -> Accessibility for your terminal."
                    )
                case .missingVirtualDisplay:
                    sendError(
                        id: req.id,
                        method: req.method,
                        message: "Virtual display is not ready. Enable Screen Recording permission and restart your terminal."
                    )
                case .windowNotFound:
                    sendError(
                        id: req.id,
                        method: req.method,
                        message: "Target window is closed or not visible."
                    )
                case .axMoveFailed:
                    sendError(
                        id: req.id,
                        method: req.method,
                        message: "Unable to move this window (it may be fullscreen or restrict Accessibility control)."
                    )
                }

            case "launch_app":
                guard let raw = req.params else {
                    sendError(id: req.id, method: req.method, message: "missing params")
                    return
                }
                let params = try raw.decode(LaunchAppParams.self)
                startupGuardLock.withLock { userPlacedOnVirtual = true }
                let vDisplayID = displayManager.activeDisplayID
                let isVirtual = displayManager.isVirtualActive
                let outcome = await executor.withVirtualDisplayCursor(
                    displayID: vDisplayID,
                    isVirtual: isVirtual
                ) { [windowManager] in
                    await windowManager.launchApp(
                        name: params.app,
                        virtualDisplayID: vDisplayID,
                        isVirtual: isVirtual
                    )
                }
                switch outcome {
                case .success(let launched):
                    sendResponse(
                        id: req.id,
                        method: req.method,
                        result: LaunchAppResult(ok: true, launched: launched)
                    )
                case .failure(let msg):
                    sendError(id: req.id, method: req.method, message: msg)
                }

            case "capture":
                let params: CaptureParams
                if let raw = req.params {
                    params = try raw.decode(CaptureParams.self)
                } else {
                    params = CaptureParams()
                }
                let frame = try await frameStream.captureLatestOrScreenshot()
                if params.mode == "zoom", let box = params.zoomBox {
                    guard let zoomed = FrameStream.cropAndZoom2x(frame.payload.cgImage, box: box),
                          let jpeg = FrameStream.encodeJPEG(zoomed, quality: 0.82) else {
                        sendError(id: req.id, method: req.method, message: "failed to crop/encode zoom frame")
                        return
                    }
                    let res = CaptureResult(
                        seq: frame.seq,
                        width: zoomed.width,
                        height: zoomed.height,
                        status: FrameStatus.zoomCrop.rawValue,
                        diffRatio: 0.0,
                        timestampsMs: [frame.timestampMs]
                    )
                    sendResponse(id: req.id, method: req.method, result: res, frames: [jpeg])
                } else {
                    guard let jpeg = FrameStream.encodeAgentJPEG(frame.payload.cgImage) else {
                        sendError(id: req.id, method: req.method, message: "failed to encode JPEG frame")
                        return
                    }
                    executor.recordObservedFrame(frame)
                    let res = CaptureResult(
                        seq: frame.seq,
                        width: frame.width,
                        height: frame.height,
                        status: FrameStatus.static.rawValue,
                        diffRatio: 0.0,
                        timestampsMs: [frame.timestampMs]
                    )
                    sendResponse(id: req.id, method: req.method, result: res, frames: [jpeg])
                }

            case "get_element_at":
                guard let raw = req.params else {
                    sendError(id: req.id, method: req.method, message: "missing params")
                    return
                }
                let params = try raw.decode(GetElementAtParams.self)
                let res = executor.getElementAt(
                    x: params.x,
                    y: params.y,
                    displayID: displayManager.activeDisplayID
                )
                sendResponse(id: req.id, method: req.method, result: res)

            case "capture_ax_snapshot":
                let res = executor.captureAXSnapshot(displayID: displayManager.activeDisplayID)
                sendResponse(id: req.id, method: req.method, result: res)

            case "execute_chunk":
                guard let raw = req.params else {
                    sendError(id: req.id, method: req.method, message: "missing params")
                    return
                }
                let params = try raw.decode(ExecuteChunkParams.self)
                let (res, frames) = try await executor.executeChunk(
                    params: params,
                    displayID: displayManager.activeDisplayID
                )
                sendResponse(id: req.id, method: req.method, result: res, frames: frames)

            default:
                sendError(id: req.id, method: req.method, message: "unknown method: \(req.method)")
            }
        } catch {
            sendError(id: req.id, method: req.method, message: error.localizedDescription)
        }
    }

    private func sendResponse<T: Encodable>(
        id: UInt64,
        method: String,
        result: T,
        frames: [Data] = []
    ) {
        do {
            let resultVal = try JSONValue.from(result)
            let header = WireHeader(kind: "resp", id: id, method: method, result: resultVal)
            try writeFrame(header: header, frames: frames)
        } catch {
            logErr("failed to send response for \(method): \(error)")
        }
    }

    private func sendError(id: UInt64, method: String, message: String) {
        do {
            let header = WireHeader(kind: "resp", id: id, method: method, error: message)
            try writeFrame(header: header, frames: [])
        } catch {
            logErr("failed to send error for \(method): \(error)")
        }
    }

    private func emitEvent<T: Encodable>(method: String, payload: T, frames: [Data]) {
        do {
            let val = try JSONValue.from(payload)
            let header = WireHeader(kind: "event", id: 0, method: method, params: val, result: val)
            try writeFrame(header: header, frames: frames)
        } catch {
            logErr("failed to emit event \(method): \(error)")
        }
    }

    private static func isScreenCapturePermissionError(_ error: Error) -> Bool {
        if !VirtualDisplayManager.hasScreenCaptureAccess() {
            return true
        }
        if let scErr = error as? SCStreamError, scErr.code == .userDeclined {
            return true
        }
        let msg = error.localizedDescription.lowercased()
        return msg.contains("tcc") ||
            msg.contains("declined") ||
            msg.contains("screen recording") ||
            msg.contains("not permitted") ||
            msg.contains("permission")
    }

    private func writeFrame(header: WireHeader, frames: [Data]) throws {
        let encoded = try WireCodec.encode(header: header, frames: frames)
        try stdoutLock.withLock {
            try WireCodec.writeAll(encoded, toFD: STDOUT_FILENO)
        }
    }
}

private let server = SidecarServer()
MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.prohibited)
    server.start()
    app.run()
}
