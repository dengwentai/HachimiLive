import AppKit
import ApplicationServices
import CoreGraphics
import CoreVideo
import Darwin
import DisplayMacCore
import Foundation
@preconcurrency import ScreenCaptureKit

private struct SendableSCWindow: @unchecked Sendable {
    let window: SCWindow
}

public struct WindowHit: Sendable {
    public let windowID: CGWindowID
    public let pid: pid_t
    public let bounds: CGRect
    public let title: String
}

private enum AXWindowBridge {
    typealias GetWindowFn = @convention(c) (UnsafeRawPointer, UnsafeMutablePointer<CGWindowID>) -> Int32
    typealias CreateWithRemoteTokenFn = @convention(c) (CFData) -> Unmanaged<AXUIElement>?

    static let getWindowID: GetWindowFn? = {
        guard let sym = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementGetWindow") else {
            return nil
        }
        return unsafeBitCast(sym, to: GetWindowFn.self)
    }()

    static let createWithRemoteToken: CreateWithRemoteTokenFn? = {
        guard let sym = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "_AXUIElementCreateWithRemoteToken") else {
            return nil
        }
        return unsafeBitCast(sym, to: CreateWithRemoteTokenFn.self)
    }()

    static func windowID(of element: AXUIElement) -> CGWindowID? {
        guard let fn = getWindowID else { return nil }
        var wid: CGWindowID = 0
        let err = fn(Unmanaged.passUnretained(element).toOpaque(), &wid)
        return err == AXError.success.rawValue ? wid : nil
    }

    static func findOffSpaceWindow(pid: pid_t, windowID targetWindowID: CGWindowID) -> AXUIElement? {
        guard let createFn = createWithRemoteToken, getWindowID != nil else {
            return nil
        }
        var token = Data(count: 20)
        var pidLE = pid
        var zero: Int32 = 0
        var magic: Int32 = 0x636f636f
        withUnsafeBytes(of: &pidLE) { token.replaceSubrange(0..<4, with: $0) }
        withUnsafeBytes(of: &zero) { token.replaceSubrange(4..<8, with: $0) }
        withUnsafeBytes(of: &magic) { token.replaceSubrange(8..<12, with: $0) }

        let deadline = Date().timeIntervalSinceReferenceDate + 0.06
        for elemID: UInt64 in 0..<5000 {
            if elemID % 64 == 0 && Date().timeIntervalSinceReferenceDate >= deadline {
                break
            }
            var idVal = elemID
            withUnsafeBytes(of: &idVal) { token.replaceSubrange(12..<20, with: $0) }
            guard let unmanaged = createFn(token as CFData) else { continue }
            let el = unmanaged.takeRetainedValue()
            guard let wid = windowID(of: el), wid == targetWindowID else { continue }
            var roleRef: CFTypeRef?
            if AXUIElementCopyAttributeValue(el, kAXRoleAttribute as CFString, &roleRef) == .success,
               let role = roleRef as? String,
               role == kAXWindowRole as String {
                return el
            }
        }
        return nil
    }
}

public enum MoveWindowOutcome: Sendable, Equatable {
    case moved
    case missingAccessibility
    case missingVirtualDisplay
    case windowNotFound
    case axMoveFailed
}

public enum LaunchAppOutcome: Sendable, Equatable {
    case success(String)
    case failure(String)
}

public final class WindowManager: @unchecked Sendable {
    private let selfPID: pid_t = ProcessInfo.processInfo.processIdentifier
    private let parentPID: pid_t = getppid()
    private let lock = NSLock()
    private var axEnabledPIDs = Set<pid_t>()

    public init() {}

    private func collectOnScreenCandidates(
        virtualDisplayID: CGDirectDisplayID,
        isVirtual: Bool
    ) -> [WindowFilter.Candidate] {
        let virtualBounds = isVirtual ? CGDisplayBounds(virtualDisplayID) : .zero
        guard let rawList = CGWindowListCopyWindowInfo(
            [.optionOnScreenOnly, .excludeDesktopElements],
            kCGNullWindowID
        ) as? [[String: Any]] else {
            return []
        }

        var candidates: [WindowFilter.Candidate] = []
        for dict in rawList {
            guard let layer = dict[kCGWindowLayer as String] as? Int, layer == 0,
                  let widNum = dict[kCGWindowNumber as String] as? UInt32,
                  let pidNum = dict[kCGWindowOwnerPID as String] as? Int32 else {
                continue
            }
            let appName = (dict[kCGWindowOwnerName as String] as? String) ?? ""
            guard WindowFilter.shouldInclude(
                appName: appName,
                pid: pidNum,
                selfPID: selfPID,
                parentPID: parentPID
            ) else {
                continue
            }
            guard let boundsDict = dict[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict),
                  bounds.width >= 100,
                  bounds.height >= 100 else {
                continue
            }

            let title = (dict[kCGWindowName as String] as? String) ?? ""
            let center = CGPoint(x: bounds.midX, y: bounds.midY)
            let onVirtual = isVirtual && !virtualBounds.isEmpty && virtualBounds.contains(center)

            let entry = WindowEntry(
                windowID: widNum,
                pid: pidNum,
                appName: appName,
                title: title,
                onVirtual: onVirtual
            )
            candidates.append(WindowFilter.Candidate(
                entry: entry,
                x: Double(bounds.origin.x),
                y: Double(bounds.origin.y),
                width: Double(bounds.width),
                height: Double(bounds.height)
            ))
        }
        return candidates
    }

    public func listWindows(virtualDisplayID: CGDirectDisplayID, isVirtual: Bool) -> [WindowEntry] {
        WindowFilter.deduplicate(collectOnScreenCandidates(virtualDisplayID: virtualDisplayID, isVirtual: isVirtual))
    }

    public func listWindowsWithThumbnails(
        virtualDisplayID: CGDirectDisplayID,
        isVirtual: Bool,
        includeThumbnails: Bool
    ) async -> [WindowEntry] {
        var candidates = collectOnScreenCandidates(virtualDisplayID: virtualDisplayID, isVirtual: isVirtual)
        guard VirtualDisplayManager.hasScreenCaptureAccess(),
              let shareable = try? await SCShareableContent.excludingDesktopWindows(
                true,
                onScreenWindowsOnly: false
              ) else {
            return WindowFilter.deduplicate(candidates)
        }

        let virtualBounds = isVirtual ? CGDisplayBounds(virtualDisplayID) : .zero
        var seenIDs = Set(candidates.map(\.entry.windowID))

        for scWin in shareable.windows {
            guard !seenIDs.contains(scWin.windowID),
                  scWin.windowLayer == 0,
                  scWin.frame.width >= 100,
                  scWin.frame.height >= 100,
                  let app = scWin.owningApplication else {
                continue
            }
            let title = scWin.title ?? ""
            guard scWin.isOnScreen || !title.isEmpty else {
                continue
            }
            let appName = app.applicationName
            let pid = app.processID
            guard WindowFilter.shouldInclude(
                appName: appName,
                pid: pid,
                selfPID: selfPID,
                parentPID: parentPID
            ) else {
                continue
            }
            let center = CGPoint(x: scWin.frame.midX, y: scWin.frame.midY)
            let onVirtual = scWin.isOnScreen && isVirtual && !virtualBounds.isEmpty && virtualBounds.contains(center)
            seenIDs.insert(scWin.windowID)
            let entry = WindowEntry(
                windowID: scWin.windowID,
                pid: pid,
                appName: appName,
                title: title,
                onVirtual: onVirtual
            )
            candidates.append(WindowFilter.Candidate(
                entry: entry,
                x: Double(scWin.frame.origin.x),
                y: Double(scWin.frame.origin.y),
                width: Double(scWin.frame.width),
                height: Double(scWin.frame.height)
            ))
        }

        let entries = WindowFilter.deduplicate(candidates)

        guard includeThumbnails, !entries.isEmpty else {
            return entries
        }

        let scByID = Dictionary(
            shareable.windows.map { ($0.windowID, $0) },
            uniquingKeysWith: { first, _ in first }
        )

        var targets: [(UInt32, SendableSCWindow)] = []
        targets.reserveCapacity(min(entries.count, 16))
        for entry in entries {
            if let scWin = scByID[entry.windowID] {
                targets.append((entry.windowID, SendableSCWindow(window: scWin)))
                if targets.count >= 16 {
                    break
                }
            }
        }
        guard !targets.isEmpty else { return entries }

        var thumbnails: [UInt32: String] = [:]
        thumbnails.reserveCapacity(targets.count)

        await withTaskGroup(of: (UInt32, String?).self) { group in
            for (wid, boxedWin) in targets {
                group.addTask {
                    let scWin = boxedWin.window
                    let maxW = 280.0
                    let maxH = 175.0
                    let srcW = Double(scWin.frame.width)
                    let srcH = Double(scWin.frame.height)
                    let thumbW: Int
                    let thumbH: Int
                    if srcW > 0, srcH > 0 {
                        let scale = min(maxW / srcW, maxH / srcH)
                        thumbW = min(Int(maxW), max(64, Int((srcW * scale).rounded())))
                        thumbH = min(Int(maxH), max(40, Int((srcH * scale).rounded())))
                    } else {
                        thumbW = Int(maxW)
                        thumbH = Int(maxH)
                    }

                    let config = SCStreamConfiguration()
                    config.width = thumbW
                    config.height = thumbH
                    config.showsCursor = false
                    config.pixelFormat = kCVPixelFormatType_32BGRA

                    let filter = SCContentFilter(desktopIndependentWindow: scWin)
                    guard let img = try? await SCScreenshotManager.captureImage(
                        contentFilter: filter,
                        configuration: config
                    ),
                    let jpeg = FrameStream.encodeJPEG(img, quality: 0.55) else {
                        return (wid, nil)
                    }
                    return (wid, jpeg.base64EncodedString())
                }
            }

            for await (wid, b64) in group {
                if let b64 {
                    thumbnails[wid] = b64
                }
            }
        }

        return entries.map { entry in
            WindowEntry(
                windowID: entry.windowID,
                pid: entry.pid,
                appName: entry.appName,
                title: entry.title,
                onVirtual: entry.onVirtual,
                thumbnailB64: thumbnails[entry.windowID]
            )
        }
    }

    public func enableManualAccessibility(pid: pid_t) {
        let alreadyEnabled = lock.withLock { axEnabledPIDs.contains(pid) }
        guard !alreadyEnabled else { return }

        let appElement = AXUIElementCreateApplication(pid)
        AXUIElementSetAttributeValue(
            appElement,
            "AXManualAccessibility" as CFString,
            kCFBooleanTrue
        )
        AXUIElementSetAttributeValue(
            appElement,
            "AXEnhancedUserInterface" as CFString,
            kCFBooleanTrue
        )
        lock.withLock { _ = axEnabledPIDs.insert(pid) }
    }

    public func moveWindow(
        windowID: UInt32,
        toVirtual: Bool,
        virtualDisplayID: CGDirectDisplayID,
        isVirtual: Bool,
        allowActivateFallback: Bool = true
    ) async -> MoveWindowOutcome {
        if toVirtual && (!isVirtual || virtualDisplayID == 0) {
            return .missingVirtualDisplay
        }
        if !AXIsProcessTrusted() {
            if allowActivateFallback {
                VirtualDisplayManager.requestAccessibilityAccess()
            }
            return .missingAccessibility
        }
        guard let target = findWindowInfo(windowID: windowID) else {
            return .windowNotFound
        }

        let destDisplayID = toVirtual ? virtualDisplayID : CGMainDisplayID()
        let destBounds = CGDisplayBounds(destDisplayID)
        guard !destBounds.isEmpty else {
            return toVirtual ? .missingVirtualDisplay : .axMoveFailed
        }

        enableManualAccessibility(pid: target.pid)
        let appElement = AXUIElementCreateApplication(target.pid)

        var restoreParentFocus = false
        var resolvedWindow = findAXWindow(appElement: appElement, target: target)
        if resolvedWindow == nil {
            resolvedWindow = AXWindowBridge.findOffSpaceWindow(pid: target.pid, windowID: target.windowID)
        }
        if resolvedWindow == nil && allowActivateFallback {
            let bundleURL: URL? = await MainActor.run {
                guard let app = NSRunningApplication(processIdentifier: target.pid) else { return nil }
                if app.isHidden {
                    _ = app.unhide()
                }
                return app.bundleURL
            }
            _ = AXUIElementSetAttributeValue(appElement, kAXFrontmostAttribute as CFString, kCFBooleanTrue)
            if let bundleURL {
                try? await Self.openAppBundle(at: bundleURL, activates: true)
            }
            restoreParentFocus = true
            for _ in 0..<8 {
                try? await Task.sleep(for: .milliseconds(50))
                if let found = findAXWindow(appElement: appElement, target: target)
                    ?? AXWindowBridge.findOffSpaceWindow(pid: target.pid, windowID: target.windowID) {
                    resolvedWindow = found
                    break
                }
            }
        }

        defer {
            if restoreParentFocus {
                self.raiseFrontWindow(pid: self.parentPID)
            }
        }

        guard var axWindow = resolvedWindow else {
            return .axMoveFailed
        }

        if readAXBool(axWindow, attribute: kAXMinimizedAttribute) == true {
            AXUIElementSetAttributeValue(axWindow, kAXMinimizedAttribute as CFString, kCFBooleanFalse)
            try? await Task.sleep(for: .milliseconds(120))
        }

        let initialPos = readAXPosition(axWindow) ?? target.bounds.origin
        let initialSize = readAXSize(axWindow) ?? target.bounds.size
        let initialCenter = CGPoint(
            x: initialPos.x + initialSize.width / 2.0,
            y: initialPos.y + initialSize.height / 2.0
        )
        let initialDisplayBounds = CGDisplayBounds(displayIDContaining(initialCenter))
        let coversFullDisplay = !initialDisplayBounds.isEmpty
            && abs(initialSize.width - initialDisplayBounds.width) <= 2.0
            && abs(initialSize.height - initialDisplayBounds.height) <= 2.0
            && abs(initialPos.y - initialDisplayBounds.minY) <= 2.0

        let axFullScreenFlag = (readAXBool(axWindow, attribute: "AXFullScreen") == true)
        let wasFullScreen = axFullScreenFlag || coversFullDisplay
        if wasFullScreen {
            restoreParentFocus = true
            let setErr = AXUIElementSetAttributeValue(axWindow, "AXFullScreen" as CFString, kCFBooleanFalse)
            var pressedButton = false
            if setErr != .success {
                pressedButton = pressFullScreenButton(axWindow)
            }
            for step in 0..<40 {
                try? await Task.sleep(for: .milliseconds(50))
                let fsNow = readAXBool(axWindow, attribute: "AXFullScreen")
                if fsNow == false {
                    break
                }
                if fsNow == nil,
                   let p = readAXPosition(axWindow),
                   let s = readAXSize(axWindow),
                   !initialDisplayBounds.isEmpty,
                   (abs(s.height - initialDisplayBounds.height) > 4.0 || p.y > initialDisplayBounds.minY + 4.0) {
                    break
                }
                if step == 6 && !pressedButton {
                    pressedButton = pressFullScreenButton(axWindow)
                }
            }
            try? await Task.sleep(for: .milliseconds(220))
            if let refreshed = findAXWindow(appElement: appElement, target: target) {
                axWindow = refreshed
            }
        }

        let destVisibleRaw = await usableFrame(for: destDisplayID)
        let destVisible = destVisibleRaw.isEmpty ? destBounds : destVisibleRaw

        let currentPos = readAXPosition(axWindow) ?? target.bounds.origin
        let currentSize = readAXSize(axWindow) ?? target.bounds.size
        let currentCenter = CGPoint(
            x: currentPos.x + currentSize.width / 2.0,
            y: currentPos.y + currentSize.height / 2.0
        )

        if toVirtual && !wasFullScreen
            && destBounds.contains(currentCenter)
            && currentSize.width <= destVisible.width + 2.0
            && currentSize.height <= destVisible.height + 2.0 {
            let targetPID = target.pid
            await MainActor.run {
                if let app = NSRunningApplication(processIdentifier: targetPID), app.isHidden {
                    _ = app.unhide()
                }
            }
            _ = AXUIElementPerformAction(axWindow, kAXRaiseAction as CFString)
            _ = AXUIElementSetAttributeValue(axWindow, kAXMainAttribute as CFString, kCFBooleanTrue)
            return .moved
        }

        let wasEnhanced = (readAXBool(appElement, attribute: "AXEnhancedUserInterface") == true)
        if wasEnhanced {
            AXUIElementSetAttributeValue(
                appElement,
                "AXEnhancedUserInterface" as CFString,
                kCFBooleanFalse
            )
        }
        defer {
            if wasEnhanced {
                AXUIElementSetAttributeValue(
                    appElement,
                    "AXEnhancedUserInterface" as CFString,
                    kCFBooleanTrue
                )
            }
        }

        let sourceDisplayID = displayIDContaining(currentCenter)
        let sourceVisibleRaw = await usableFrame(for: sourceDisplayID)
        let sourceRefBounds = sourceVisibleRaw.isEmpty ? CGDisplayBounds(sourceDisplayID) : sourceVisibleRaw

        let wasMaximized = wasFullScreen || (
            !sourceRefBounds.isEmpty &&
            currentSize.width >= sourceRefBounds.width * 0.92 &&
            currentSize.height >= sourceRefBounds.height * 0.92
        )

        let targetSize: CGSize
        let targetOrigin: CGPoint
        if toVirtual {
            if wasMaximized {
                targetSize = destVisible.size
                targetOrigin = destVisible.origin
            } else {
                targetSize = CGSize(
                    width: min(max(currentSize.width, 320), destVisible.width),
                    height: min(max(currentSize.height, 240), destVisible.height)
                )
                targetOrigin = destVisible.origin
            }
        } else {
            if wasMaximized {
                if wasFullScreen {
                    targetSize = CGSize(
                        width: max(320, min(destVisible.width * 0.92, destVisible.width)),
                        height: max(240, min(destVisible.height * 0.92, destVisible.height))
                    )
                } else {
                    let inset: CGFloat = 24.0
                    targetSize = CGSize(
                        width: max(320, destVisible.width - inset * 2.0),
                        height: max(240, destVisible.height - inset * 2.0)
                    )
                }
            } else {
                targetSize = CGSize(
                    width: min(max(currentSize.width, 320), destVisible.width),
                    height: min(max(currentSize.height, 240), destVisible.height)
                )
            }
            let offsetX = max(0.0, (destVisible.width - targetSize.width) / 2.0)
            let offsetY = max(0.0, (destVisible.height - targetSize.height) / 2.0)
            targetOrigin = CGPoint(
                x: destVisible.minX + offsetX,
                y: destVisible.minY + offsetY
            )
        }

        let landedInDest = { () -> Bool? in
            guard let pos = self.readAXPosition(axWindow),
                  let sz = self.readAXSize(axWindow) else {
                return nil
            }
            let center = CGPoint(x: pos.x + sz.width / 2.0, y: pos.y + sz.height / 2.0)
            return destBounds.contains(center)
        }

        if currentSize.width > targetSize.width || currentSize.height > targetSize.height {
            _ = writeAXSize(axWindow, size: targetSize)
            if currentSize.width - targetSize.width > 200.0 || currentSize.height - targetSize.height > 200.0 {
                try? await Task.sleep(for: .milliseconds(35))
            }
        }
        var posErr = writeAXPosition(axWindow, point: targetOrigin)
        _ = writeAXSize(axWindow, size: targetSize)

        if let inside = landedInDest() {
            if inside {
                return .moved
            }
        } else if posErr == .success {
            return .moved
        }

        for _ in 0..<3 {
            try? await Task.sleep(for: .milliseconds(80))
            _ = writeAXSize(axWindow, size: targetSize)
            posErr = writeAXPosition(axWindow, point: targetOrigin)
            _ = writeAXSize(axWindow, size: targetSize)
            if let inside = landedInDest(), inside {
                return .moved
            }
        }

        if let inside = landedInDest() {
            return inside ? .moved : .axMoveFailed
        }
        return posErr == .success ? .moved : .axMoveFailed
    }

    @discardableResult
    public func evacuateVirtualDisplay(
        virtualDisplayID: CGDirectDisplayID,
        isVirtual: Bool
    ) async -> Int {
        guard isVirtual, virtualDisplayID != 0, AXIsProcessTrusted() else {
            return 0
        }
        let entries = listWindows(virtualDisplayID: virtualDisplayID, isVirtual: true)
            .filter(\.onVirtual)
        guard !entries.isEmpty else { return 0 }

        var moved = 0
        for entry in entries {
            let outcome = await moveWindow(
                windowID: entry.windowID,
                toVirtual: false,
                virtualDisplayID: virtualDisplayID,
                isVirtual: true,
                allowActivateFallback: false
            )
            if outcome == .moved {
                moved += 1
            }
        }
        return moved
    }

    public func isPopupMenuAt(displayPoint: CGPoint) -> Bool {
        guard let rawList = CGWindowListCopyWindowInfo(
            [.optionOnScreenOnly, .excludeDesktopElements],
            kCGNullWindowID
        ) as? [[String: Any]] else {
            return false
        }

        for dict in rawList {
            guard let layer = dict[kCGWindowLayer as String] as? Int,
                  layer >= 24 && layer <= 105,
                  let pidNum = dict[kCGWindowOwnerPID as String] as? Int32,
                  pidNum != selfPID,
                  pidNum != parentPID else {
                continue
            }
            let alpha = (dict[kCGWindowAlpha as String] as? Double) ?? 1.0
            guard alpha > 0.01 else {
                continue
            }
            guard let boundsDict = dict[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict),
                  bounds.contains(displayPoint) else {
                continue
            }
            return true
        }
        return false
    }

    public func launchApp(
        name: String,
        virtualDisplayID: CGDirectDisplayID = 0,
        isVirtual: Bool = false
    ) async -> LaunchAppOutcome {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        let query = trimmed.lowercased().hasSuffix(".app")
            ? String(trimmed.dropLast(4)).trimmingCharacters(in: .whitespacesAndNewlines)
            : trimmed
        guard !query.isEmpty else {
            return .failure("app name cannot be empty")
        }
        guard let matched = resolveApplicationBundle(named: query) else {
            return .failure("application not found: \(trimmed)")
        }
        do {
            let bundle = Bundle(url: matched.url)
            let bundleID = bundle?.bundleIdentifier ?? ""
            let alreadyRunning = !bundleID.isEmpty && !NSRunningApplication.runningApplications(withBundleIdentifier: bundleID).isEmpty
            let chromiumArgs = Self.chromiumLaunchArguments(
                virtualDisplayID: virtualDisplayID,
                isVirtual: isVirtual
            )
            if Self.supportsChromiumNewWindowFlag(bundleID: bundleID) {
                if alreadyRunning, let execURL = bundle?.executableURL {
                    try Self.spawnNewWindowProcess(executableURL: execURL, arguments: chromiumArgs)
                } else {
                    try await Self.openAppBundle(
                        at: matched.url,
                        activates: alreadyRunning,
                        arguments: chromiumArgs
                    )
                }
            } else {
                try await Self.openAppBundle(at: matched.url, activates: alreadyRunning)
            }
            return .success(matched.displayName)
        } catch {
            return .failure("failed to launch \(matched.displayName): \(error.localizedDescription)")
        }
    }

    private static let chromiumBundleIDs: Set<String> = [
        "com.google.Chrome",
        "com.google.Chrome.canary",
        "com.google.Chrome.beta",
        "com.microsoft.edgemac",
        "com.brave.Browser",
        "org.chromium.Chromium",
        "company.thebrowser.Browser",
    ]

    private static func supportsChromiumNewWindowFlag(bundleID: String) -> Bool {
        chromiumBundleIDs.contains(bundleID)
    }

    private static func chromiumLaunchArguments(
        virtualDisplayID: CGDirectDisplayID,
        isVirtual: Bool
    ) -> [String] {
        var args = ["--new-window"]
        guard isVirtual, virtualDisplayID != 0 else {
            return args
        }
        let bounds = CGDisplayBounds(virtualDisplayID)
        guard !bounds.isEmpty else {
            return args
        }
        let padX = 24
        let menuH = 28
        let maxW = max(640, Int(bounds.width) - padX * 2)
        let maxH = max(480, Int(bounds.height) - menuH - 24)
        let winW = min(1440, maxW)
        let winH = min(960, maxH)
        let posX = Int(bounds.origin.x) + max(0, (Int(bounds.width) - winW) / 2)
        let posY = Int(bounds.origin.y) + menuH + max(0, (Int(bounds.height) - menuH - winH) / 2)
        args.append("--window-position=\(posX),\(posY)")
        args.append("--window-size=\(winW),\(winH)")
        return args
    }

    private static func spawnNewWindowProcess(executableURL: URL, arguments: [String]) throws {
        let proc = Process()
        proc.executableURL = executableURL
        proc.arguments = arguments
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try proc.run()
    }

    @MainActor
    private static func openAppBundle(
        at url: URL,
        activates: Bool = false,
        arguments: [String] = []
    ) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            let config = NSWorkspace.OpenConfiguration()
            config.activates = activates
            if !arguments.isEmpty {
                config.arguments = arguments
            }
            NSWorkspace.shared.openApplication(at: url, configuration: config) { _, error in
                if let error {
                    continuation.resume(throwing: error)
                } else {
                    continuation.resume()
                }
            }
        }
    }

    private func resolveApplicationBundle(named query: String) -> (url: URL, displayName: String)? {
        let q = query.lowercased()
        let fm = FileManager.default
        let roots = fm.urls(
            for: .applicationDirectory,
            in: [.localDomainMask, .systemDomainMask, .userDomainMask]
        )

        var seenDirs = Set<String>()
        var appURLs: [URL] = []
        let resourceKeys: [URLResourceKey] = [.isDirectoryKey, .isPackageKey]
        let resourceKeySet = Set(resourceKeys)

        func collectApps(in dir: URL, depth: Int) {
            let dirPath = dir.standardizedFileURL.path
            guard seenDirs.insert(dirPath).inserted else { return }
            guard let items = try? fm.contentsOfDirectory(
                at: dir,
                includingPropertiesForKeys: resourceKeys,
                options: [.skipsHiddenFiles]
            ) else {
                return
            }
            for item in items {
                if item.pathExtension.lowercased() == "app" {
                    appURLs.append(item)
                } else if depth == 0 {
                    let values = try? item.resourceValues(forKeys: resourceKeySet)
                    if values?.isDirectory == true && values?.isPackage != true {
                        collectApps(in: item, depth: 1)
                    }
                }
            }
        }

        for root in roots {
            collectApps(in: root, depth: 0)
            collectApps(in: root.appendingPathComponent("Utilities", isDirectory: true), depth: 1)
        }

        var best: (url: URL, displayName: String, score: Int, matchedLength: Int)?
        var seenApps = Set<String>()

        for url in appURLs {
            let appPath = url.standardizedFileURL.path
            guard seenApps.insert(appPath).inserted else { continue }

            let baseName = url.deletingPathExtension().lastPathComponent
            let rawDisplay = fm.displayName(atPath: url.path)
            let displayName = rawDisplay.lowercased().hasSuffix(".app")
                ? String(rawDisplay.dropLast(4))
                : rawDisplay

            var candidates: [String] = [baseName, displayName]
            if let bundle = Bundle(url: url) {
                if let localizedDisplay = bundle.object(forInfoDictionaryKey: "CFBundleDisplayName") as? String {
                    candidates.append(localizedDisplay)
                }
                if let localizedName = bundle.object(forInfoDictionaryKey: "CFBundleName") as? String {
                    candidates.append(localizedName)
                }
                if let infoDisplay = bundle.infoDictionary?["CFBundleDisplayName"] as? String {
                    candidates.append(infoDisplay)
                }
                if let infoName = bundle.infoDictionary?["CFBundleName"] as? String {
                    candidates.append(infoName)
                }
            }

            var appBestScore = 0
            var appBestLen = Int.max
            for rawCandidate in candidates {
                var candidate = rawCandidate.trimmingCharacters(in: .whitespacesAndNewlines)
                if candidate.lowercased().hasSuffix(".app") {
                    candidate = String(candidate.dropLast(4))
                }
                let lower = candidate.lowercased()
                guard !lower.isEmpty else { continue }

                let score: Int
                if lower == q {
                    score = 100
                } else if lower.hasPrefix(q) {
                    score = 70
                } else if lower.contains(q) {
                    score = 40
                } else {
                    continue
                }

                if score > appBestScore || (score == appBestScore && lower.count < appBestLen) {
                    appBestScore = score
                    appBestLen = lower.count
                }
            }

            if appBestScore > 0 {
                let resolvedDisplay = displayName.isEmpty ? baseName : displayName
                if let current = best {
                    if appBestScore > current.score
                        || (appBestScore == current.score && appBestLen < current.matchedLength) {
                        best = (url, resolvedDisplay, appBestScore, appBestLen)
                    }
                } else {
                    best = (url, resolvedDisplay, appBestScore, appBestLen)
                }
            }
        }

        return best.map { ($0.url, $0.displayName) }
    }

    public func windowInfoAt(displayPoint: CGPoint) -> WindowHit? {
        guard let rawList = CGWindowListCopyWindowInfo(
            [.optionOnScreenOnly, .excludeDesktopElements],
            kCGNullWindowID
        ) as? [[String: Any]] else {
            return nil
        }

        for dict in rawList {
            guard let layer = dict[kCGWindowLayer as String] as? Int, layer == 0,
                  let widNum = dict[kCGWindowNumber as String] as? UInt32,
                  let pidNum = dict[kCGWindowOwnerPID as String] as? Int32 else {
                continue
            }
            let alpha = (dict[kCGWindowAlpha as String] as? Double) ?? 1.0
            guard alpha > 0.01 else {
                continue
            }
            let appName = (dict[kCGWindowOwnerName as String] as? String) ?? ""
            guard WindowFilter.shouldInclude(
                appName: appName,
                pid: pidNum,
                selfPID: selfPID,
                parentPID: parentPID
            ) else {
                continue
            }
            guard let boundsDict = dict[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict),
                  bounds.width >= 50,
                  bounds.height >= 50,
                  bounds.contains(displayPoint) else {
                continue
            }
            let title = (dict[kCGWindowName as String] as? String) ?? ""
            return WindowHit(windowID: widNum, pid: pidNum, bounds: bounds, title: title)
        }
        return nil
    }

    public func frontmostWindow(onDisplay displayID: CGDirectDisplayID) -> WindowHit? {
        let displayBounds = CGDisplayBounds(displayID)
        guard !displayBounds.isEmpty,
              let rawList = CGWindowListCopyWindowInfo(
                [.optionOnScreenOnly, .excludeDesktopElements],
                kCGNullWindowID
              ) as? [[String: Any]] else {
            return nil
        }

        for dict in rawList {
            guard let layer = dict[kCGWindowLayer as String] as? Int, layer == 0,
                  let widNum = dict[kCGWindowNumber as String] as? UInt32,
                  let pidNum = dict[kCGWindowOwnerPID as String] as? Int32 else {
                continue
            }
            let alpha = (dict[kCGWindowAlpha as String] as? Double) ?? 1.0
            guard alpha > 0.01 else {
                continue
            }
            let appName = (dict[kCGWindowOwnerName as String] as? String) ?? ""
            guard WindowFilter.shouldInclude(
                appName: appName,
                pid: pidNum,
                selfPID: selfPID,
                parentPID: parentPID
            ) else {
                continue
            }
            guard let boundsDict = dict[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict),
                  bounds.width >= 50,
                  bounds.height >= 50,
                  displayBounds.contains(CGPoint(x: bounds.midX, y: bounds.midY)) else {
                continue
            }
            let title = (dict[kCGWindowName as String] as? String) ?? ""
            return WindowHit(windowID: widNum, pid: pidNum, bounds: bounds, title: title)
        }
        return nil
    }

    public func frontmostAXWindow(onDisplay displayID: CGDirectDisplayID) -> (AXUIElement, pid_t)? {
        guard let hit = frontmostWindow(onDisplay: displayID) else {
            return nil
        }
        enableManualAccessibility(pid: hit.pid)
        let appElement = AXUIElementCreateApplication(hit.pid)
        if let axWin = findAXWindow(appElement: appElement, target: hit) {
            return (axWin, hit.pid)
        }
        var focusedRef: CFTypeRef?
        if AXUIElementCopyAttributeValue(appElement, kAXFocusedWindowAttribute as CFString, &focusedRef) == .success,
           let ref = focusedRef,
           CFGetTypeID(ref) == AXUIElementGetTypeID() {
            return (unsafeDowncast(ref, to: AXUIElement.self), hit.pid)
        }
        return nil
    }

    public func raiseWindow(_ hit: WindowHit) {
        _ = focusWindow(hit)
    }

    public func raiseFrontWindow(pid: pid_t) {
        let appElement = AXUIElementCreateApplication(pid)
        _ = AXUIElementSetAttributeValue(appElement, kAXFrontmostAttribute as CFString, kCFBooleanTrue)

        if let win = resolveFrontAXWindow(appElement: appElement) {
            _ = AXUIElementSetAttributeValue(win, kAXMainAttribute as CFString, kCFBooleanTrue)
            _ = AXUIElementPerformAction(win, kAXRaiseAction as CFString)
        }
    }

    private func resolveFrontAXWindow(appElement: AXUIElement) -> AXUIElement? {
        for attr in [kAXMainWindowAttribute, kAXFocusedWindowAttribute] {
            var ref: CFTypeRef?
            if AXUIElementCopyAttributeValue(appElement, attr as CFString, &ref) == .success,
               let obj = ref,
               CFGetTypeID(obj) == AXUIElementGetTypeID() {
                return unsafeDowncast(obj, to: AXUIElement.self)
            }
        }
        var windowsRef: CFTypeRef?
        if AXUIElementCopyAttributeValue(appElement, kAXWindowsAttribute as CFString, &windowsRef) == .success,
           let windows = windowsRef as? [AXUIElement],
           let first = windows.first {
            return first
        }
        return nil
    }

    @discardableResult
    public func focusWindow(_ hit: WindowHit) -> Bool {
        enableManualAccessibility(pid: hit.pid)
        let appElement = AXUIElementCreateApplication(hit.pid)
        guard let axWindow = findAXWindow(appElement: appElement, target: hit) else {
            return false
        }
        let wasMain = (readAXBool(axWindow, attribute: kAXMainAttribute) == true)
        let wasFocused = (readAXBool(axWindow, attribute: kAXFocusedAttribute) == true)
        if wasMain && wasFocused {
            return false
        }
        _ = AXUIElementSetAttributeValue(axWindow, kAXMainAttribute as CFString, kCFBooleanTrue)
        _ = AXUIElementSetAttributeValue(axWindow, kAXFocusedAttribute as CFString, kCFBooleanTrue)
        _ = AXUIElementSetAttributeValue(appElement, kAXFocusedWindowAttribute as CFString, axWindow)
        _ = AXUIElementPerformAction(axWindow, kAXRaiseAction as CFString)
        return true
    }

    private func findWindowInfo(windowID: UInt32) -> WindowHit? {
        guard let rawList = CGWindowListCopyWindowInfo(
            [.optionAll, .excludeDesktopElements],
            kCGNullWindowID
        ) as? [[String: Any]] else {
            return nil
        }

        for dict in rawList {
            guard let widNum = dict[kCGWindowNumber as String] as? UInt32,
                  widNum == windowID,
                  let pidNum = dict[kCGWindowOwnerPID as String] as? Int32,
                  let boundsDict = dict[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: boundsDict) else {
                continue
            }
            let title = (dict[kCGWindowName as String] as? String) ?? ""
            return WindowHit(windowID: widNum, pid: pidNum, bounds: bounds, title: title)
        }
        return nil
    }

    private func findAXWindow(appElement: AXUIElement, target: WindowHit) -> AXUIElement? {
        var windowsRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(appElement, kAXWindowsAttribute as CFString, &windowsRef) == .success,
              let windows = windowsRef as? [AXUIElement],
              !windows.isEmpty else {
            return nil
        }

        let hasBridge = (AXWindowBridge.getWindowID != nil)
        var fallbackCandidates: [AXUIElement] = []
        fallbackCandidates.reserveCapacity(windows.count)

        for win in windows {
            if let wid = AXWindowBridge.windowID(of: win) {
                if wid == target.windowID {
                    return win
                }
                continue
            }
            fallbackCandidates.append(win)
        }

        guard !fallbackCandidates.isEmpty else {
            return nil
        }

        var bestMatch: AXUIElement?
        var bestDist = Double.greatestFiniteMagnitude
        for win in fallbackCandidates {
            if !target.title.isEmpty,
               let axTitle = readAXString(win, attribute: kAXTitleAttribute),
               axTitle == target.title {
                return win
            }
            if let pos = readAXPosition(win), let size = readAXSize(win) {
                let dx = abs(pos.x - target.bounds.origin.x) + abs(pos.y - target.bounds.origin.y)
                let ds = abs(size.width - target.bounds.width) + abs(size.height - target.bounds.height)
                let dist = dx + ds
                if dist < bestDist {
                    bestDist = dist
                    bestMatch = win
                }
            }
        }
        return bestMatch ?? (hasBridge ? nil : fallbackCandidates.first)
    }

    private func usableFrame(for displayID: CGDirectDisplayID) async -> CGRect {
        let primaryHeight = CGDisplayBounds(CGMainDisplayID()).height
        let matched: CGRect? = await MainActor.run {
            for screen in NSScreen.screens {
                if let screenNum = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber,
                   screenNum.uint32Value == displayID {
                    let vf = screen.visibleFrame
                    let cgY = primaryHeight - (vf.origin.y + vf.size.height)
                    return CGRect(x: vf.origin.x, y: cgY, width: vf.size.width, height: vf.size.height)
                }
            }
            return nil
        }
        if let matched, !matched.isEmpty {
            return matched
        }
        let bounds = CGDisplayBounds(displayID)
        guard !bounds.isEmpty else { return .zero }
        let topInset = min(28.0, bounds.height * 0.25)
        return CGRect(
            x: bounds.origin.x,
            y: bounds.origin.y + topInset,
            width: bounds.width,
            height: max(1.0, bounds.height - topInset)
        )
    }

    private func displayIDContaining(_ point: CGPoint) -> CGDirectDisplayID {
        var displayCount: UInt32 = 0
        if CGGetActiveDisplayList(0, nil, &displayCount) == .success, displayCount > 0 {
            var displays = [CGDirectDisplayID](repeating: 0, count: Int(displayCount))
            if CGGetActiveDisplayList(displayCount, &displays, &displayCount) == .success {
                for displayID in displays {
                    if CGDisplayBounds(displayID).contains(point) {
                        return displayID
                    }
                }
            }
        }
        return CGMainDisplayID()
    }

    private func pressFullScreenButton(_ axWindow: AXUIElement) -> Bool {
        var btnRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(axWindow, "AXFullScreenButton" as CFString, &btnRef) == .success,
              let btn = btnRef,
              CFGetTypeID(btn) == AXUIElementGetTypeID() else {
            return false
        }
        let btnEl = btn as! AXUIElement
        return AXUIElementPerformAction(btnEl, kAXPressAction as CFString) == .success
    }

    private func readAXBool(_ element: AXUIElement, attribute: String) -> Bool? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        if let b = ref as? Bool {
            return b
        }
        if let num = ref as? NSNumber {
            return num.boolValue
        }
        return nil
    }

    private func readAXString(_ element: AXUIElement, attribute: String) -> String? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        return ref as? String
    }

    private func readAXPosition(_ element: AXUIElement) -> CGPoint? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXPositionAttribute as CFString, &ref) == .success,
              let val = ref,
              CFGetTypeID(val) == AXValueGetTypeID() else {
            return nil
        }
        var pt = CGPoint.zero
        let axVal = val as! AXValue
        return AXValueGetValue(axVal, .cgPoint, &pt) ? pt : nil
    }

    private func readAXSize(_ element: AXUIElement) -> CGSize? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXSizeAttribute as CFString, &ref) == .success,
              let val = ref,
              CFGetTypeID(val) == AXValueGetTypeID() else {
            return nil
        }
        var sz = CGSize.zero
        let axVal = val as! AXValue
        return AXValueGetValue(axVal, .cgSize, &sz) ? sz : nil
    }

    @discardableResult
    private func writeAXPosition(_ element: AXUIElement, point: CGPoint) -> AXError {
        var pt = point
        guard let axVal = AXValueCreate(.cgPoint, &pt) else { return .failure }
        return AXUIElementSetAttributeValue(element, kAXPositionAttribute as CFString, axVal)
    }

    @discardableResult
    private func writeAXSize(_ element: AXUIElement, size: CGSize) -> AXError {
        var sz = size
        guard let axVal = AXValueCreate(.cgSize, &sz) else { return .failure }
        return AXUIElementSetAttributeValue(element, kAXSizeAttribute as CFString, axVal)
    }
}
