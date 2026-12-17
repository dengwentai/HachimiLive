import AppKit
import ApplicationServices
import Carbon.HIToolbox
import CoreGraphics
import Darwin
import DisplayMacCore
import Foundation

private let hachimiEventTag: Int64 = 0x48414348

private enum ExecutionLayer: Int {
    case ax = 0
    case cg = 1

    var wireName: String {
        switch self {
        case .ax: return "AX"
        case .cg: return "CG"
        }
    }
}

public final class HybridExecutor: @unchecked Sendable {
    public typealias HumanInterruptHandler = @Sendable (_ reason: String) -> Void
    public typealias PortalCursorHandler = @Sendable (_ event: PortalCursorEvent) -> Void
    public typealias AgentCursorHandler = @Sendable (_ event: AgentCursorEvent) -> Void

    private enum TapPointerAction {
        case none
        case exit(point: CGPoint, activateParent: Bool)
        case emit(warpTo: CGPoint?, event: PortalCursorEvent, handler: PortalCursorHandler?)
        case warpOnly(CGPoint)
    }

    private enum VirtualFocusStatus {
        case alreadyFront
        case activated
        case unavailable
    }

    private struct SingleActionOutcome {
        let layer: ExecutionLayer
        let keepForeground: Bool

        init(layer: ExecutionLayer, keepForeground: Bool = false) {
            self.layer = layer
            self.keepForeground = keepForeground
        }
    }

    private let lock = NSLock()
    private let windowManager: WindowManager
    private let frameStream: FrameStream
    private let classifier = FrameStateClassifier()
    private let parentPID: pid_t = getppid()

    private var virtualDisplayID: CGDirectDisplayID = 0
    private var isVirtualDisplayActive = false
    private var syntheticInjectionDepth = 0
    private var syntheticSuppressionUntilMs: Int64 = 0
    private var activeChunkID: UInt64?
    private var cancelledChunkIDs = Set<UInt64>()
    private var cancelled = false
    private var cancelReason: String?
    private var interruptEmitted = false
    private var lastHumanEventMs: Int64 = 0
    private var lastHumanFocusActionMs: Int64 = 0
    private var onHumanInterrupt: HumanInterruptHandler?
    private var onPortalCursor: PortalCursorHandler?
    private var onAgentCursor: AgentCursorHandler?
    private var savedHumanDragCursor: CGPoint?
    private var savedHumanDragFrontPID: pid_t?
    private var lastObservedFrame: CapturedFrame?
    private var pendingRestoreFrontPID: pid_t?
    private var pendingStreamBaseline: CapturedFrame?

    private var portalActive = false
    private var portalDisplayID: CGDirectDisplayID = 0
    private var portalHostRect: CGRect = .zero
    private var portalEnteredAtMs: Int64 = 0
    private var portalButtonsDown: Int = 0
    private var portalEdgePushX: Double = 0
    private var portalEdgePushY: Double = 0
    private var lastPortalEmitMs: Int64 = 0

    private var eventTap: CFMachPort?
    private var eventTapSource: CFRunLoopSource?

    public init(windowManager: WindowManager, frameStream: FrameStream) {
        self.windowManager = windowManager
        self.frameStream = frameStream
    }

    public func setVirtualDisplayID(_ displayID: CGDirectDisplayID, isVirtual: Bool = true) {
        let shouldExitPortal = lock.withLock { () -> Bool in
            self.virtualDisplayID = displayID
            self.isVirtualDisplayActive = isVirtual && displayID != 0
            return portalActive && (displayID == 0 || displayID != portalDisplayID)
        }
        if shouldExitPortal {
            exitPortalIfActive()
        }
    }

    public func setHumanInterruptHandler(_ handler: HumanInterruptHandler?) {
        lock.withLock { self.onHumanInterrupt = handler }
    }

    public func setPortalCursorHandler(_ handler: PortalCursorHandler?) {
        lock.withLock { self.onPortalCursor = handler }
    }

    public func setAgentCursorHandler(_ handler: AgentCursorHandler?) {
        lock.withLock { self.onAgentCursor = handler }
    }

    private func emitAgentCursor(_ event: AgentCursorEvent) {
        let handler = lock.withLock { onAgentCursor }
        handler?(event)
    }

    public func recordObservedFrame(_ frame: CapturedFrame) {
        lock.withLock { self.lastObservedFrame = frame }
    }

    public func withVirtualDisplayCursor<T>(
        displayID: CGDirectDisplayID,
        isVirtual: Bool,
        _ body: () async throws -> T
    ) async rethrows -> T {
        guard isVirtual, displayID != 0 else {
            return try await body()
        }
        let vBounds = CGDisplayBounds(displayID)
        guard !vBounds.isEmpty else {
            return try await body()
        }
        let saved = CGEvent(source: nil)?.location
        beginSyntheticInjection()
        warpCursorTo(CGPoint(x: vBounds.midX, y: vBounds.midY))
        defer {
            if let saved {
                warpCursorTo(sanitizePhysicalCursor(saved))
            }
            endSyntheticInjection()
        }
        return try await body()
    }

    public func installEventTapOnMainRunLoop() {
        let alreadyInstalled = lock.withLock { eventTap != nil }
        guard !alreadyInstalled else { return }

        let eventTypes: [CGEventType] = [
            .mouseMoved,
            .leftMouseDown,
            .leftMouseUp,
            .rightMouseDown,
            .rightMouseUp,
            .otherMouseDown,
            .otherMouseUp,
            .leftMouseDragged,
            .rightMouseDragged,
            .otherMouseDragged,
            .scrollWheel,
            .keyDown,
            .flagsChanged,
        ]
        let eventsMask: CGEventMask = eventTypes.reduce(0) { mask, eventType in
            mask | (CGEventMask(1) << CGEventMask(eventType.rawValue))
        }

        let callback: CGEventTapCallBack = { _, type, event, userInfo in
            guard let userInfo else { return Unmanaged.passUnretained(event) }
            let executor = Unmanaged<HybridExecutor>.fromOpaque(userInfo).takeUnretainedValue()
            executor.handleTapEvent(type: type, event: event)
            return Unmanaged.passUnretained(event)
        }

        guard let tap = CGEvent.tapCreate(
            tap: .cgSessionEventTap,
            place: .headInsertEventTap,
            options: .listenOnly,
            eventsOfInterest: eventsMask,
            callback: callback,
            userInfo: Unmanaged.passUnretained(self).toOpaque()
        ) else {
            let msg = "[hachimi-display-mac] CGEventTap unavailable (grant Accessibility permission)\n"
            _ = msg.withCString { Darwin.write(STDERR_FILENO, $0, strlen($0)) }
            return
        }

        let source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0)
        CFRunLoopAddSource(CFRunLoopGetMain(), source, .commonModes)
        CGEvent.tapEnable(tap: tap, enable: true)

        lock.withLock {
            self.eventTap = tap
            self.eventTapSource = source
        }
    }

    public func stopEventTap() {
        exitPortalIfActive()
        let (tap, source): (CFMachPort?, CFRunLoopSource?) = lock.withLock {
            let t = self.eventTap
            let s = self.eventTapSource
            self.eventTap = nil
            self.eventTapSource = nil
            return (t, s)
        }
        if let tap {
            CGEvent.tapEnable(tap: tap, enable: false)
            CFMachPortInvalidate(tap)
        }
        if let source {
            CFRunLoopRemoveSource(CFRunLoopGetMain(), source, .commonModes)
        }
    }

    public func exitPortalIfActive() {
        performExitPortal(to: nil, activateParent: false)
    }

    private func exitPortal(to targetPoint: CGPoint?, activateParent: Bool) async {
        performExitPortal(to: targetPoint, activateParent: activateParent)
    }

    private func performExitPortal(to targetPoint: CGPoint?, activateParent: Bool) {
        let snapshot: (hostRect: CGRect, displayID: CGDirectDisplayID, handler: PortalCursorHandler?)? = lock.withLock {
            guard portalActive else { return nil }
            let hr = portalHostRect
            let disp = portalDisplayID
            let handler = onPortalCursor
            portalActive = false
            portalDisplayID = 0
            portalHostRect = .zero
            portalEnteredAtMs = 0
            portalButtonsDown = 0
            portalEdgePushX = 0
            portalEdgePushY = 0
            lastPortalEmitMs = 0
            return (hr, disp, handler)
        }
        guard let snapshot else { return }

        let rawExit: CGPoint
        if let targetPoint {
            rawExit = targetPoint
        } else if !snapshot.hostRect.isEmpty {
            rawExit = CGPoint(x: snapshot.hostRect.midX, y: snapshot.hostRect.minY - 24.0)
        } else {
            let mainBounds = CGDisplayBounds(CGMainDisplayID())
            rawExit = CGPoint(x: mainBounds.midX, y: mainBounds.midY)
        }
        let exitPt = clampExitPoint(
            rawExit,
            hostRect: snapshot.hostRect,
            excludingDisplayID: snapshot.displayID
        )

        CGWarpMouseCursorPosition(exitPt)
        CGAssociateMouseAndMouseCursorPosition(1)

        if activateParent {
            let pid = parentPID
            Task { [weak self] in
                _ = await self?.ensureAppFrontmost(pid: pid, preferAX: true)
            }
        }

        snapshot.handler?(PortalCursorEvent(active: false, x: 0, y: 0, pressed: false))
    }

    private func clampExitPoint(
        _ point: CGPoint,
        hostRect: CGRect,
        excludingDisplayID: CGDirectDisplayID
    ) -> CGPoint {
        var displayCount: UInt32 = 0
        var nonPortalBounds: [CGRect] = []
        if CGGetActiveDisplayList(0, nil, &displayCount) == .success, displayCount > 0 {
            var displays = [CGDirectDisplayID](repeating: 0, count: Int(displayCount))
            if CGGetActiveDisplayList(displayCount, &displays, &displayCount) == .success {
                for displayID in displays where displayID != excludingDisplayID {
                    let b = CGDisplayBounds(displayID)
                    if !b.isEmpty {
                        nonPortalBounds.append(b)
                    }
                }
            }
        }

        for b in nonPortalBounds where b.contains(point) {
            return point
        }

        let hostCenter = CGPoint(x: hostRect.midX, y: hostRect.midY)
        let targetBounds = nonPortalBounds.first(where: { !hostRect.isEmpty && $0.contains(hostCenter) })
            ?? nonPortalBounds.first
            ?? CGDisplayBounds(CGMainDisplayID())

        guard !targetBounds.isEmpty else {
            return CGPoint(x: max(2.0, point.x), y: max(2.0, point.y))
        }
        return CGPoint(
            x: max(targetBounds.minX + 2.0, min(targetBounds.maxX - 2.0, point.x)),
            y: max(targetBounds.minY + 12.0, min(targetBounds.maxY - 2.0, point.y))
        )
    }

    public func cancelChunk(chunkID: UInt64) {
        lock.withLock {
            if chunkID != 0 {
                cancelledChunkIDs.insert(chunkID)
                if cancelledChunkIDs.count > 64, let oldest = cancelledChunkIDs.min() {
                    cancelledChunkIDs.remove(oldest)
                }
            }
            if activeChunkID == nil || activeChunkID == chunkID || chunkID == 0 {
                cancelled = true
                if cancelReason == nil {
                    cancelReason = "cancelled"
                }
            }
        }
        releaseHeldModifiers()
    }

    private func releaseHeldModifiers() {
        let modCodes: [CGKeyCode] = [0x37, 0x36, 0x38, 0x3C, 0x3B, 0x3E, 0x3A, 0x3D]
        let source = CGEventSource(stateID: .hidSystemState)
        for code in modCodes {
            guard let ev = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: false) else {
                continue
            }
            ev.flags = []
            ev.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
            ev.post(tap: .cghidEventTap)
        }
    }

    public func captureAXSnapshot(displayID: CGDirectDisplayID) -> CaptureAXSnapshotResult {
        guard AXIsProcessTrusted() else {
            return CaptureAXSnapshotResult()
        }
        let displayBounds = CGDisplayBounds(displayID)
        guard !displayBounds.isEmpty,
              let (rootWin, _) = windowManager.frontmostAXWindow(onDisplay: displayID) else {
            return CaptureAXSnapshotResult()
        }

        let maxDepth = 14
        let maxVisited = 650
        let deadlineMs = FrameStream.nowMs() + 150

        var controls: [RawAXControl] = []
        controls.reserveCapacity(AXSnapshotFormatter.maxItems)
        var moreBelow = false
        var moreRight = false
        var visited = 0

        var queue: [(AXUIElement, Int)] = [(rootWin, 0)]
        var head = 0

        while head < queue.count && visited < maxVisited && FrameStream.nowMs() < deadlineMs {
            let (el, depth) = queue[head]
            head += 1
            visited += 1

            let role = axStringAttribute(el, kAXRoleAttribute) ?? ""
            if role == "AXScrollArea" {
                var sbRef: CFTypeRef?
                if AXUIElementCopyAttributeValue(el, kAXVerticalScrollBarAttribute as CFString, &sbRef) == .success,
                   let ref = sbRef,
                   CFGetTypeID(ref) == AXUIElementGetTypeID() {
                    let sb = unsafeDowncast(ref, to: AXUIElement.self)
                    if let pos = axDoubleAttribute(sb, kAXValueAttribute), pos < 0.98 {
                        moreBelow = true
                    }
                }
                sbRef = nil
                if AXUIElementCopyAttributeValue(el, kAXHorizontalScrollBarAttribute as CFString, &sbRef) == .success,
                   let ref = sbRef,
                   CFGetTypeID(ref) == AXUIElementGetTypeID() {
                    let sb = unsafeDowncast(ref, to: AXUIElement.self)
                    if let pos = axDoubleAttribute(sb, kAXValueAttribute), pos < 0.98 {
                        moreRight = true
                    }
                }
            }

            if AXSnapshotFormatter.normalizeRole(role) != nil,
               let rect = axFrame(el),
               rect.width >= 4, rect.height >= 4,
               rect.intersects(displayBounds) {
                let cx = Int(max(0.0, min(displayBounds.width - 1.0, (rect.midX - displayBounds.origin.x).rounded())))
                let cy = Int(max(0.0, min(displayBounds.height - 1.0, (rect.midY - displayBounds.origin.y).rounded())))
                let label = axStringAttribute(el, kAXTitleAttribute)
                    ?? axStringAttribute(el, kAXDescriptionAttribute)
                    ?? axStringAttribute(el, kAXPlaceholderValueAttribute)
                    ?? axStringAttribute(el, kAXHelpAttribute)
                    ?? ""
                let disabled = (axBoolAttribute(el, kAXEnabledAttribute) == false)
                let selected = (axBoolAttribute(el, kAXSelectedAttribute) == true)
                let expanded = (axBoolAttribute(el, kAXExpandedAttribute) == true)
                var checked: Bool?
                var valStr: String?
                if role == "AXCheckBox" || role == "AXRadioButton" || role == "AXSwitch" {
                    if let num = axIntAttribute(el, kAXValueAttribute) {
                        checked = (num != 0)
                    }
                } else if isTextInputRole(role) || role == "AXPopUpButton" {
                    if let s = axStringAttribute(el, kAXValueAttribute), !s.isEmpty {
                        valStr = s
                    }
                }
                controls.append(RawAXControl(
                    role: role,
                    label: label,
                    value: valStr,
                    disabled: disabled,
                    checked: checked,
                    selected: selected,
                    expanded: expanded,
                    x: cx,
                    y: cy
                ))
            }

            if depth < maxDepth {
                var childrenRef: CFTypeRef?
                if AXUIElementCopyAttributeValue(el, kAXVisibleChildrenAttribute as CFString, &childrenRef) != .success || childrenRef == nil {
                    _ = AXUIElementCopyAttributeValue(el, kAXChildrenAttribute as CFString, &childrenRef)
                }
                if let children = childrenRef as? [AXUIElement] {
                    let limit = min(children.count, 40)
                    for i in 0..<limit {
                        queue.append((children[i], depth + 1))
                    }
                }
            }
        }

        return AXSnapshotFormatter.format(controls: controls, moreBelow: moreBelow, moreRight: moreRight)
    }

    private func axFrame(_ element: AXUIElement) -> CGRect? {
        var posRef: CFTypeRef?
        var sizeRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXPositionAttribute as CFString, &posRef) == .success,
              AXUIElementCopyAttributeValue(element, kAXSizeAttribute as CFString, &sizeRef) == .success,
              let posVal = posRef, CFGetTypeID(posVal) == AXValueGetTypeID(),
              let sizeVal = sizeRef, CFGetTypeID(sizeVal) == AXValueGetTypeID() else {
            return nil
        }
        var pt = CGPoint.zero
        var sz = CGSize.zero
        guard AXValueGetValue(unsafeDowncast(posVal, to: AXValue.self), .cgPoint, &pt),
              AXValueGetValue(unsafeDowncast(sizeVal, to: AXValue.self), .cgSize, &sz) else {
            return nil
        }
        return CGRect(origin: pt, size: sz)
    }

    private func axBoolAttribute(_ element: AXUIElement, _ attribute: String) -> Bool? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        if let b = ref as? Bool { return b }
        if let n = ref as? NSNumber { return n.boolValue }
        return nil
    }

    private func axIntAttribute(_ element: AXUIElement, _ attribute: String) -> Int? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        if let n = ref as? NSNumber { return n.intValue }
        return nil
    }

    private func axDoubleAttribute(_ element: AXUIElement, _ attribute: String) -> Double? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        if let n = ref as? NSNumber { return n.doubleValue }
        return nil
    }

    public func getElementAt(x: Double, y: Double, displayID: CGDirectDisplayID) -> GetElementAtResult {
        let pt = resolvePoint(nx: x, ny: y, displayID: displayID)
        guard let (element, pid) = lookupAXElement(at: pt) else {
            return GetElementAtResult(found: false)
        }
        let info = inspectAXElement(element, fallbackPID: pid)
        return GetElementAtResult(
            found: true,
            role: info.role,
            title: info.title,
            description: info.description,
            pid: info.pid,
            supportsPress: info.supportsPress,
            supportsSetValue: info.supportsSetValue
        )
    }

    public func executeChunk(
        params: ExecuteChunkParams,
        displayID: CGDirectDisplayID
    ) async throws -> (ExecuteChunkResult, [Data]) {
        let preCancelled = lock.withLock { () -> Bool in
            if displayID != 0 {
                virtualDisplayID = displayID
            }
            if params.chunkID != 0, cancelledChunkIDs.remove(params.chunkID) != nil {
                return true
            }
            activeChunkID = params.chunkID
            cancelled = false
            cancelReason = nil
            interruptEmitted = false
            return false
        }
        if preCancelled {
            lock.withLock {
                pendingRestoreFrontPID = nil
                pendingStreamBaseline = nil
            }
            let latest = frameStream.latestFrame()
            var encodedFrames: [Data] = []
            if let latest, let jpeg = FrameStream.encodeAgentJPEG(latest.payload.cgImage) {
                encodedFrames.append(jpeg)
            }
            let result = ExecuteChunkResult(
                chunkID: params.chunkID,
                executedCount: 0,
                abortedReason: "cancelled",
                layerUsed: ExecutionLayer.ax.wireName,
                seq: latest?.seq ?? 0,
                width: latest?.width ?? 0,
                height: latest?.height ?? 0,
                status: FrameStatus.noChange.rawValue,
                diffRatio: 0.0,
                timestampsMs: latest.map { [$0.timestampMs] } ?? []
            )
            return (result, encodedFrames)
        }
        var usedKeyboardAction = false
        var abortedReason: String?
        defer {
            if usedKeyboardAction && (abortedReason != nil || currentCancelReason() != nil) {
                releaseModifierKeys(
                    [.maskCommand, .maskShift, .maskAlternate, .maskControl],
                    source: makePrivateKeyboardSource()
                )
            }
            lock.withLock {
                if activeChunkID == params.chunkID {
                    activeChunkID = nil
                    cancelled = false
                    cancelReason = nil
                }
                if params.chunkID != 0 {
                    cancelledChunkIDs.remove(params.chunkID)
                }
            }
        }
        exitPortalIfActive()

        let chunkStartMs = FrameStream.nowMs()
        let currentFrontPID: pid_t? = await MainActor.run {
            NSWorkspace.shared.frontmostApplication?.processIdentifier
        }
        let savedFrontPID: pid_t? = lock.withLock { () -> pid_t? in
            if params.skipSettle {
                if pendingRestoreFrontPID == nil {
                    pendingRestoreFrontPID = currentFrontPID
                }
                return pendingRestoreFrontPID
            }
            let pending = pendingRestoreFrontPID
            pendingRestoreFrontPID = nil
            return pending ?? currentFrontPID
        }
        let savedChunkCursor = CGEvent(source: nil)?.location
        var usedForegroundCG = false
        var usedPointerCG = false
        var cursorRestored = false
        var lastActionWasHover = false
        var keepForegroundForMenu = false
        defer {
            if usedPointerCG && !cursorRestored && !lastActionWasHover, let savedChunkCursor {
                beginSyntheticInjection()
                warpCursorTo(sanitizePhysicalCursor(savedChunkCursor))
                endSyntheticInjection()
            }
        }

        let baseline = try await frameStream.captureLatestOrScreenshot()
        let isStandaloneWait = params.actions.count == 1
            && params.actions[0].a.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "wait"
        let effectiveBaseline: CapturedFrame = lock.withLock { () -> CapturedFrame in
            if isStandaloneWait {
                pendingStreamBaseline = nil
                return lastObservedFrame ?? baseline
            }
            if params.skipSettle {
                if pendingStreamBaseline == nil {
                    pendingStreamBaseline = baseline
                }
                return pendingStreamBaseline ?? baseline
            }
            let prior = pendingStreamBaseline
            pendingStreamBaseline = nil
            return prior ?? baseline
        }
        let waitBaseline = effectiveBaseline

        var executedCount = 0
        var highestLayer: ExecutionLayer = .ax

        if isStandaloneWait {
            let maxWaitMs = Int64(min(max(params.actions[0].ms ?? 1_000, 100), 3_000))
            let waitStartMs = FrameStream.nowMs()
            let waitDeadlineMs = waitStartMs + maxWaitMs
            while true {
                if let reason = currentCancelReason() {
                    abortedReason = reason
                    break
                }
                frameStream.recordHeartbeatIfIdle()
                let nowMs = FrameStream.nowMs()
                var window = frameStream.frames(sinceMs: waitBaseline.timestampMs)
                if window.isEmpty, let latest = frameStream.latestFrame() {
                    window = [latest]
                }
                if classifier.isWaitSettled(
                    baseline: waitBaseline,
                    window: window,
                    nowMs: nowMs,
                    settleHoldMs: 280
                ) {
                    break
                }
                if nowMs >= waitDeadlineMs {
                    break
                }
                let remaining = Int(min(30, max(1, waitDeadlineMs - nowMs)))
                try? await Task.sleep(for: .milliseconds(remaining))
            }
            executedCount = 1
        } else {
            var idx = 0
            while idx < params.actions.count {
                if let reason = currentCancelReason() {
                    abortedReason = reason
                    break
                }

                let action = params.actions[idx]
                let actionVerb = action.a.lowercased()
                let isKeyboardOrWait = (actionVerb == "type" || actionVerb == "key" || actionVerb == "wait")
                if idx > 0 && !isKeyboardOrWait && params.abortDiffThreshold > 0.0,
                   let latest = frameStream.latestFrame() {
                    let d = classifier.diffRatio(baseline.grid, latest.grid)
                    if d > params.abortDiffThreshold {
                        abortedReason = "diff_threshold_exceeded"
                        break
                    }
                }

                if actionVerb == "key" || actionVerb == "type" {
                    usedKeyboardAction = true
                }

                let hasSubsequentKeyboard = params.skipSettle || params.actions.dropFirst(idx + 1).contains { next in
                    let nextVerb = next.a.lowercased()
                    return nextVerb == "type" || nextVerb == "key"
                }
                let outcome = await executeSingleAction(
                    action,
                    displayID: displayID,
                    humanIdleMs: params.humanIdleMs,
                    hasSubsequentKeyboard: hasSubsequentKeyboard
                )
                if let outcome {
                    if outcome.layer == .cg {
                        usedForegroundCG = true
                        if !isKeyboardOrWait {
                            usedPointerCG = true
                        }
                    }
                    if outcome.keepForeground {
                        keepForegroundForMenu = true
                    }
                    if outcome.layer.rawValue > highestLayer.rawValue {
                        highestLayer = outcome.layer
                    }
                    if actionVerb == "hover" {
                        lastActionWasHover = true
                    } else if actionVerb != "wait" {
                        lastActionWasHover = false
                    }
                    executedCount += 1
                } else if let reason = currentCancelReason() {
                    abortedReason = reason
                    break
                }
                idx += 1
                if idx < params.actions.count {
                    try? await Task.sleep(for: .milliseconds(100))
                }
            }
        }

        if abortedReason == nil, let reason = currentCancelReason() {
            abortedReason = reason
        }

        if params.skipSettle && !isStandaloneWait {
            if usedPointerCG && !lastActionWasHover, let savedChunkCursor {
                cursorRestored = true
                beginSyntheticInjection()
                warpCursorTo(sanitizePhysicalCursor(savedChunkCursor))
                endSyntheticInjection()
            }
            let latest = frameStream.latestFrame() ?? baseline
            let d = classifier.diffRatio(effectiveBaseline.grid, latest.grid)
            if abortedReason == nil && params.abortDiffThreshold > 0.0 && d > params.abortDiffThreshold {
                abortedReason = "diff_threshold_exceeded"
            }
            let result = ExecuteChunkResult(
                chunkID: params.chunkID,
                executedCount: executedCount,
                abortedReason: abortedReason,
                layerUsed: highestLayer.wireName,
                seq: latest.seq,
                width: latest.width,
                height: latest.height,
                status: FrameStatus.static.rawValue,
                diffRatio: d,
                timestampsMs: [latest.timestampMs]
            )
            return (result, [])
        }

        let deferRestoreForHover = usedForegroundCG && lastActionWasHover
        let usedCursorCG = deferRestoreForHover
        let restoreCursor: CGPoint? = (usedPointerCG && !deferRestoreForHover) ? savedChunkCursor : nil
        let hadPendingRestore = (!params.skipSettle && savedFrontPID != nil && savedFrontPID != currentFrontPID)
        if (usedForegroundCG || hadPendingRestore || restoreCursor != nil) && !deferRestoreForHover && !keepForegroundForMenu {
            let (_, lastFocusMs) = lock.withLock { (lastHumanEventMs, lastHumanFocusActionMs) }
            let restoreFront = HumanInputPolicy.shouldRestoreForeground(
                chunkStartMs: chunkStartMs,
                lastHumanFocusActionMs: lastFocusMs
            )
            if restoreCursor != nil {
                cursorRestored = true
            }
            await restoreForegroundState(
                cursor: restoreCursor,
                frontPID: restoreFront ? savedFrontPID : nil,
                drainUsec: 0,
                waitForFocusSettle: restoreFront && savedFrontPID != nil
            )
        } else if let restoreCursor {
            cursorRestored = true
            beginSyntheticInjection()
            warpCursorTo(sanitizePhysicalCursor(restoreCursor))
            endSyntheticInjection()
        }

        var finalWindow: [CapturedFrame]
        if isStandaloneWait {
            frameStream.recordHeartbeatIfIdle()
            finalWindow = frameStream.frames(sinceMs: waitBaseline.timestampMs)
            if finalWindow.isEmpty {
                finalWindow = [try await frameStream.captureLatestOrScreenshot()]
            }
        } else {
            let settleStartMs = FrameStream.nowMs()
            let baseDeadlineMs = settleStartMs + 130
            var settledEarly = false

            while FrameStream.nowMs() < baseDeadlineMs {
                if currentCancelReason() != nil {
                    break
                }
                try? await Task.sleep(for: .milliseconds(15))
                frameStream.recordHeartbeatIfIdle()
                let window = frameStream.frames(sinceMs: settleStartMs)
                if classifier.shouldSettleEarly(baseline: baseline, window: window) {
                    settledEarly = true
                    break
                }
            }

            frameStream.recordHeartbeatIfIdle()
            finalWindow = frameStream.frames(sinceMs: settleStartMs)

            if !settledEarly && currentCancelReason() == nil
                && classifier.isActivelyMoving(
                    baseline: baseline,
                    window: finalWindow,
                    nowMs: FrameStream.nowMs(),
                    recencyMs: 120
                ) {
                let dynamicDeadlineMs = settleStartMs + 450
                while FrameStream.nowMs() < dynamicDeadlineMs {
                    if currentCancelReason() != nil {
                        break
                    }
                    try? await Task.sleep(for: .milliseconds(30))
                    frameStream.recordHeartbeatIfIdle()
                    let nowMs = FrameStream.nowMs()
                    finalWindow = frameStream.frames(sinceMs: settleStartMs)
                    if classifier.isWaitSettled(
                        baseline: baseline,
                        window: finalWindow,
                        nowMs: nowMs,
                        settleHoldMs: 180
                    ) {
                        break
                    }
                }
            }

            if finalWindow.isEmpty {
                do {
                    let fallback = try await frameStream.captureLatestOrScreenshot()
                    finalWindow = [fallback]
                } catch {
                    if usedCursorCG {
                        let (lastEventMs, lastFocusMs) = lock.withLock { (lastHumanEventMs, lastHumanFocusActionMs) }
                        let restoreCursor = HumanInputPolicy.shouldRestoreCursor(
                            chunkStartMs: chunkStartMs,
                            lastHumanEventMs: lastEventMs
                        )
                        let restoreFront = HumanInputPolicy.shouldRestoreForeground(
                            chunkStartMs: chunkStartMs,
                            lastHumanFocusActionMs: lastFocusMs
                        )
                        if restoreCursor {
                            cursorRestored = true
                        }
                        await restoreForegroundState(
                            cursor: restoreCursor ? savedChunkCursor : nil,
                            frontPID: (restoreFront && !keepForegroundForMenu) ? savedFrontPID : nil,
                            drainUsec: 0
                        )
                    }
                    throw error
                }
            }
        }

        if usedCursorCG {
            let (lastEventMs, lastFocusMs) = lock.withLock { (lastHumanEventMs, lastHumanFocusActionMs) }
            let restoreCursor = HumanInputPolicy.shouldRestoreCursor(
                chunkStartMs: chunkStartMs,
                lastHumanEventMs: lastEventMs
            )
            let restoreFront = HumanInputPolicy.shouldRestoreForeground(
                chunkStartMs: chunkStartMs,
                lastHumanFocusActionMs: lastFocusMs
            )
            if restoreCursor {
                cursorRestored = true
            }
            await restoreForegroundState(
                cursor: restoreCursor ? savedChunkCursor : nil,
                frontPID: (restoreFront && !keepForegroundForMenu) ? savedFrontPID : nil,
                drainUsec: 0
            )
        }

        let classified = classifier.classify(baseline: waitBaseline, window: finalWindow)
        var encodedFrames: [Data] = []
        encodedFrames.reserveCapacity(classified.selectedFrames.count)
        for frame in classified.selectedFrames {
            if let jpeg = FrameStream.encodeAgentJPEG(frame.payload.cgImage) {
                encodedFrames.append(jpeg)
            }
        }

        let refFrame = classified.selectedFrames.last ?? waitBaseline
        recordObservedFrame(refFrame)
        let result = ExecuteChunkResult(
            chunkID: params.chunkID,
            executedCount: executedCount,
            abortedReason: abortedReason,
            layerUsed: highestLayer.wireName,
            seq: refFrame.seq,
            width: refFrame.width,
            height: refFrame.height,
            status: classified.status.rawValue,
            diffRatio: classified.diffRatio,
            timestampsMs: classified.timestampsMs
        )
        return (result, encodedFrames)
    }

    private func handleTapEvent(type: CGEventType, event: CGEvent) {
        if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
            let tap = lock.withLock { eventTap }
            if let tap {
                CGEvent.tapEnable(tap: tap, enable: true)
            }
            return
        }

        if event.getIntegerValueField(.eventSourceUserData) == hachimiEventTag {
            return
        }

        switch type {
        case .mouseMoved,
             .leftMouseDown, .leftMouseUp,
             .rightMouseDown, .rightMouseUp,
             .otherMouseDown, .otherMouseUp,
             .leftMouseDragged, .rightMouseDragged, .otherMouseDragged,
             .scrollWheel,
             .keyDown,
             .flagsChanged:
            break
        default:
            return
        }

        let now = FrameStream.nowMs()
        let isFocusAction: Bool
        switch type {
        case .leftMouseDown, .rightMouseDown, .otherMouseDown, .keyDown:
            isFocusAction = true
        default:
            isFocusAction = false
        }
        let tapState: (
            active: Bool,
            displayID: CGDirectDisplayID,
            hostRect: CGRect,
            virtualID: CGDirectDisplayID,
            isVirtual: Bool,
            isInjecting: Bool
        ) = lock.withLock {
            let isSynthetic = HumanInputPolicy.isSyntheticSuppressed(
                depth: syntheticInjectionDepth,
                nowMs: now,
                suppressionUntilMs: syntheticSuppressionUntilMs
            )
            if !isSynthetic {
                lastHumanEventMs = now
                if isFocusAction {
                    lastHumanFocusActionMs = now
                }
            }
            return (
                portalActive,
                portalDisplayID,
                portalHostRect,
                virtualDisplayID,
                isVirtualDisplayActive,
                isSynthetic
            )
        }

        if type == .flagsChanged {
            return
        }

        if !tapState.active {
            if !tapState.isInjecting,
               tapState.isVirtual,
               isPointerMoveOrDrag(type),
               let clamped = clampedPhysicalPointIfOnVirtual(event.location, virtualDisplayID: tapState.virtualID) {
                CGWarpMouseCursorPosition(clamped)
            }
            return
        }

        guard tapState.displayID != 0 else { return }

        if type == .keyDown {
            let keyCode = event.getIntegerValueField(.keyboardEventKeycode)
            if keyCode == 0x35 && event.flags.contains([.maskControl, .maskAlternate]) {
                let exitPt = CGPoint(
                    x: tapState.hostRect.midX,
                    y: tapState.hostRect.minY - 24.0
                )
                performExitPortal(to: exitPt, activateParent: true)
                return
            }
            let vBounds = CGDisplayBounds(tapState.displayID)
            let loc = event.location
            let relX = vBounds.isEmpty ? 0.0 : Double(max(0.0, min(vBounds.width, loc.x - vBounds.minX)))
            let relY = vBounds.isEmpty ? 0.0 : Double(max(0.0, min(vBounds.height, loc.y - vBounds.minY)))
            let (pressed, handler): (Bool, PortalCursorHandler?) = lock.withLock {
                guard portalActive else { return (false, nil) }
                lastPortalEmitMs = now
                return (portalButtonsDown > 0, onPortalCursor)
            }
            handler?(PortalCursorEvent(active: true, x: relX, y: relY, pressed: pressed, inputKind: "key_down"))
            return
        }

        if type == .scrollWheel {
            let vBounds = CGDisplayBounds(tapState.displayID)
            let loc = event.location
            let relX = vBounds.isEmpty ? 0.0 : Double(max(0.0, min(vBounds.width, loc.x - vBounds.minX)))
            let relY = vBounds.isEmpty ? 0.0 : Double(max(0.0, min(vBounds.height, loc.y - vBounds.minY)))
            let (pressed, handler): (Bool, PortalCursorHandler?) = lock.withLock {
                guard portalActive else { return (false, nil) }
                lastPortalEmitMs = now
                return (portalButtonsDown > 0, onPortalCursor)
            }
            handler?(PortalCursorEvent(active: true, x: relX, y: relY, pressed: pressed, inputKind: "scroll"))
            return
        }

        let vBounds = CGDisplayBounds(tapState.displayID)
        guard !vBounds.isEmpty else { return }
        let loc = event.location
        let dx = event.getDoubleValueField(.mouseEventDeltaX)
        let dy = event.getDoubleValueField(.mouseEventDeltaY)

        let action: TapPointerAction = lock.withLock {
            guard portalActive else { return .none }

            var inputKind: String?
            var forceEmit = false
            switch type {
            case .leftMouseDown, .rightMouseDown, .otherMouseDown:
                portalButtonsDown += 1
                inputKind = "click"
                forceEmit = true
            case .leftMouseUp, .rightMouseUp, .otherMouseUp:
                portalButtonsDown = max(0, portalButtonsDown - 1)
                forceEmit = true
            case .mouseMoved:
                portalButtonsDown = 0
            default:
                break
            }

            let isDragged = (type == .leftMouseDragged || type == .rightMouseDragged || type == .otherMouseDragged)
            let isButtonDown = (portalButtonsDown > 0) || isDragged
            var effectiveLoc = loc
            var warpTo: CGPoint?

            if isButtonDown {
                portalEdgePushX = 0
                portalEdgePushY = 0
                if !vBounds.contains(loc) {
                    let clamped = CGPoint(
                        x: max(vBounds.minX + 1.0, min(vBounds.maxX - 1.0, loc.x)),
                        y: max(vBounds.minY + 1.0, min(vBounds.maxY - 1.0, loc.y))
                    )
                    effectiveLoc = clamped
                    warpTo = clamped
                }
            } else if now - portalEnteredAtMs >= 100 {
                let nx = max(0.0, min(1.0, (loc.x - vBounds.minX) / max(1.0, vBounds.width)))
                let ny = max(0.0, min(1.0, (loc.y - vBounds.minY) / max(1.0, vBounds.height)))
                let hr = portalHostRect

                if loc.x > vBounds.minX + 4.0 && loc.x < vBounds.maxX - 5.0 {
                    portalEdgePushX = 0
                }
                if loc.y > vBounds.minY + 4.0 && loc.y < vBounds.maxY - 5.0 {
                    portalEdgePushY = 0
                }

                if loc.x < vBounds.minX {
                    return .exit(
                        point: CGPoint(x: hr.minX - 10.0, y: hr.minY + ny * hr.height),
                        activateParent: false
                    )
                }
                if loc.x <= vBounds.minX + 2.0 {
                    if dx < 0 {
                        portalEdgePushX += dx
                        if portalEdgePushX <= -6.0 {
                            return .exit(
                                point: CGPoint(x: hr.minX - 10.0, y: hr.minY + ny * hr.height),
                                activateParent: false
                            )
                        }
                    } else if dx > 0 {
                        portalEdgePushX = 0
                    }
                }

                if loc.x >= vBounds.maxX {
                    return .exit(
                        point: CGPoint(x: hr.maxX + 10.0, y: hr.minY + ny * hr.height),
                        activateParent: false
                    )
                }
                if loc.x >= vBounds.maxX - 3.0 {
                    if dx > 0 {
                        portalEdgePushX += dx
                        if portalEdgePushX >= 6.0 {
                            return .exit(
                                point: CGPoint(x: hr.maxX + 10.0, y: hr.minY + ny * hr.height),
                                activateParent: false
                            )
                        }
                    } else if dx < 0 {
                        portalEdgePushX = 0
                    }
                }

                if loc.y < vBounds.minY {
                    return .exit(
                        point: CGPoint(x: hr.minX + nx * hr.width, y: hr.minY - 12.0),
                        activateParent: true
                    )
                }
                if loc.y <= vBounds.minY + 2.0 {
                    if dy < 0 {
                        portalEdgePushY += dy
                        if portalEdgePushY <= -6.0 {
                            return .exit(
                                point: CGPoint(x: hr.minX + nx * hr.width, y: hr.minY - 12.0),
                                activateParent: true
                            )
                        }
                    } else if dy > 0 {
                        portalEdgePushY = 0
                    }
                }

                if loc.y >= vBounds.maxY {
                    return .exit(
                        point: CGPoint(x: hr.minX + nx * hr.width, y: hr.maxY + 10.0),
                        activateParent: true
                    )
                }
                if loc.y >= vBounds.maxY - 3.0 {
                    if dy > 0 {
                        portalEdgePushY += dy
                        if portalEdgePushY >= 6.0 {
                            return .exit(
                                point: CGPoint(x: hr.minX + nx * hr.width, y: hr.maxY + 10.0),
                                activateParent: true
                            )
                        }
                    } else if dy < 0 {
                        portalEdgePushY = 0
                    }
                }
            }

            let shouldEmit = forceEmit || inputKind != nil || (now - lastPortalEmitMs >= 16) || (now < lastPortalEmitMs)
            if shouldEmit {
                lastPortalEmitMs = now
                let relX = Double(max(0.0, min(vBounds.width, effectiveLoc.x - vBounds.minX)))
                let relY = Double(max(0.0, min(vBounds.height, effectiveLoc.y - vBounds.minY)))
                let cursorEvent = PortalCursorEvent(
                    active: true,
                    x: relX,
                    y: relY,
                    pressed: isButtonDown,
                    inputKind: inputKind
                )
                return .emit(warpTo: warpTo, event: cursorEvent, handler: onPortalCursor)
            }
            if let warpTo {
                return .warpOnly(warpTo)
            }
            return .none
        }

        switch action {
        case .none:
            break
        case let .exit(point, activateParent):
            performExitPortal(to: point, activateParent: activateParent)
        case let .warpOnly(pt):
            CGWarpMouseCursorPosition(pt)
        case let .emit(warpTo, cursorEvent, handler):
            if let warpTo {
                CGWarpMouseCursorPosition(warpTo)
            }
            handler?(cursorEvent)
        }
    }

    public func injectHumanInput(_ params: InjectInputParams, displayID: CGDirectDisplayID) async -> Bool {
        let kind = params.kind.lowercased()
        let pt = resolvePoint(nx: params.x ?? 0, ny: params.y ?? 0, displayID: displayID)
        let btnName = params.button?.lowercased() ?? "left"
        let button: CGMouseButton
        let downType: CGEventType
        let upType: CGEventType
        let dragType: CGEventType
        let otherButtonNumber: Int64?
        switch btnName {
        case "right":
            button = .right
            downType = .rightMouseDown
            upType = .rightMouseUp
            dragType = .rightMouseDragged
            otherButtonNumber = nil
        case "middle":
            button = .center
            downType = .otherMouseDown
            upType = .otherMouseUp
            dragType = .otherMouseDragged
            otherButtonNumber = 2
        default:
            button = .left
            downType = .leftMouseDown
            upType = .leftMouseUp
            dragType = .leftMouseDragged
            otherButtonNumber = nil
        }
        let clickCount = max(1, min(3, params.clickCount ?? 1))

        switch kind {
        case "enter_portal":
            let hasTap = lock.withLock { eventTap != nil }
            guard displayID != 0, hasTap else { return false }
            let vBounds = CGDisplayBounds(displayID)
            guard !vBounds.isEmpty else { return false }

            let physicalCursor = CGEvent(source: nil)?.location ?? CGPoint(x: 200, y: 200)
            let vWidth = Double(vBounds.width)
            let vHeight = Double(vBounds.height)
            let rawX = params.x ?? (vWidth / 2.0)
            let rawY = params.y ?? (vHeight / 2.0)
            let nx = max(0.0, min(1.0, rawX / max(1.0, vWidth)))
            let ny = max(0.0, min(1.0, rawY / max(1.0, vHeight)))
            let hostW = max(100.0, params.x2 ?? vWidth)
            let hostH = max(100.0, params.y2 ?? vHeight)
            let hostRect = CGRect(
                x: Double(physicalCursor.x) - nx * hostW,
                y: Double(physicalCursor.y) - ny * hostH,
                width: hostW,
                height: hostH
            )

            let insetX = min(6.0, vBounds.width / 4.0)
            let insetY = min(6.0, vBounds.height / 4.0)
            let entryPt = CGPoint(
                x: max(vBounds.minX + insetX, min(vBounds.maxX - insetX, vBounds.minX + CGFloat(nx) * vBounds.width)),
                y: max(vBounds.minY + insetY, min(vBounds.maxY - insetY, vBounds.minY + CGFloat(ny) * vBounds.height))
            )

            let handler: PortalCursorHandler? = lock.withLock {
                if !portalActive || portalHostRect.isEmpty {
                    portalHostRect = hostRect
                }
                portalActive = true
                portalDisplayID = displayID
                portalEnteredAtMs = FrameStream.nowMs()
                portalButtonsDown = 0
                portalEdgePushX = 0
                portalEdgePushY = 0
                lastPortalEmitMs = 0
                return onPortalCursor
            }

            CGWarpMouseCursorPosition(entryPt)
            CGAssociateMouseAndMouseCursorPosition(1)
            _ = await activateAppAt(point: entryPt)
            handler?(PortalCursorEvent(
                active: true,
                x: Double(entryPt.x - vBounds.minX),
                y: Double(entryPt.y - vBounds.minY),
                pressed: false
            ))
            return true

        case "exit_portal":
            await exitPortal(to: nil, activateParent: true)
            return true
        case "mouse_down":
            let savedCursor = CGEvent(source: nil)?.location
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            lock.withLock {
                savedHumanDragCursor = savedCursor
                savedHumanDragFrontPID = savedFrontPID
            }
            if await activateAppAt(point: pt) > 0 {
                try? await Task.sleep(for: .milliseconds(25))
            }
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            warpCursorTo(pt)
            if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
                move.post(tap: .cghidEventTap)
            }
            usleep(4_000)
            if let down = makeTaggedMouseEvent(
                type: downType,
                point: pt,
                button: button,
                clickState: Int64(clickCount),
                buttonNumber: otherButtonNumber
            ) {
                down.post(tap: .cghidEventTap)
            }
            return true

        case "mouse_up":
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            if let up = makeTaggedMouseEvent(
                type: upType,
                point: pt,
                button: button,
                clickState: Int64(clickCount),
                buttonNumber: otherButtonNumber
            ) {
                up.post(tap: .cghidEventTap)
            }
            let (savedCursor, savedFrontPID): (CGPoint?, pid_t?) = lock.withLock {
                let c = savedHumanDragCursor
                let p = savedHumanDragFrontPID
                savedHumanDragCursor = nil
                savedHumanDragFrontPID = nil
                return (c, p)
            }
            await restoreForegroundState(cursor: savedCursor, frontPID: savedFrontPID, drainUsec: 12_000)
            return true

        case "mouse_drag":
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            if let drag = makeTaggedMouseEvent(
                type: dragType,
                point: pt,
                button: button,
                buttonNumber: otherButtonNumber
            ) {
                drag.post(tap: .cghidEventTap)
            }
            return true

        case "mouse_move":
            if let hit = windowManager.windowInfoAt(displayPoint: pt),
               let ev = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
                stampWindow(ev, windowID: hit.windowID)
                ev.postToPid(hit.pid)
            }
            return true

        case "click":
            let savedCursor = CGEvent(source: nil)?.location
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            let onPopupMenu = windowManager.isPopupMenuAt(displayPoint: pt)
            let hittingMenu = onPopupMenu || isMenuOrBarTarget(at: pt)
            let isRightClick = (button == .right)

            if onPopupMenu && button == .left && clickCount == 1 {
                if performAXMenuItemPress(at: pt) {
                    return true
                }
            }

            if !hittingMenu {
                let settleMs = await activateAppAt(point: pt, fallbackToFinderOnDesktop: isRightClick)
                if settleMs > 0 {
                    try? await Task.sleep(for: .milliseconds(min(settleMs, 40)))
                }
            }
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            warpCursorTo(pt)
            if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
                move.post(tap: .cghidEventTap)
            }
            usleep(onPopupMenu ? 20_000 : 10_000)
            for clickIdx in 1...clickCount {
                if let down = makeTaggedMouseEvent(
                    type: downType,
                    point: pt,
                    button: button,
                    clickState: Int64(clickIdx),
                    buttonNumber: otherButtonNumber
                ) {
                    down.post(tap: .cghidEventTap)
                }
                usleep(onPopupMenu ? 32_000 : 28_000)
                if let up = makeTaggedMouseEvent(
                    type: upType,
                    point: pt,
                    button: button,
                    clickState: Int64(clickIdx),
                    buttonNumber: otherButtonNumber
                ) {
                    up.post(tap: .cghidEventTap)
                }
                if clickIdx < clickCount {
                    usleep(12_000)
                }
            }
            let keepForeground = isRightClick || hittingMenu
            await restoreForegroundState(
                cursor: savedCursor,
                frontPID: keepForeground ? nil : savedFrontPID,
                drainUsec: onPopupMenu ? 35_000 : 20_000
            )
            return true

        case "drag":
            guard let x2 = params.x2, let y2 = params.y2 else { return false }
            let end = resolvePoint(nx: x2, ny: y2, displayID: displayID)
            let savedCursor = CGEvent(source: nil)?.location
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            if await activateAppAt(point: pt) > 0 {
                try? await Task.sleep(for: .milliseconds(25))
            }
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            warpCursorTo(pt)
            if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
                move.post(tap: .cghidEventTap)
            }
            usleep(4_000)
            if let down = makeTaggedMouseEvent(
                type: downType,
                point: pt,
                button: button,
                buttonNumber: otherButtonNumber
            ) {
                down.post(tap: .cghidEventTap)
            }
            let steps = 8
            for step in 1...steps {
                let frac = Double(step) / Double(steps)
                let p = CGPoint(
                    x: pt.x + (end.x - pt.x) * frac,
                    y: pt.y + (end.y - pt.y) * frac
                )
                if let drag = makeTaggedMouseEvent(
                    type: dragType,
                    point: p,
                    button: button,
                    buttonNumber: otherButtonNumber
                ) {
                    drag.post(tap: .cghidEventTap)
                }
                usleep(8_000)
            }
            if let up = makeTaggedMouseEvent(
                type: upType,
                point: end,
                button: button,
                buttonNumber: otherButtonNumber
            ) {
                up.post(tap: .cghidEventTap)
            }
            await restoreForegroundState(cursor: savedCursor, frontPID: savedFrontPID, drainUsec: 20_000)
            return true

        case "scroll":
            let rawDy = params.dy ?? 0.0
            let rawDx = params.dx ?? 0.0
            let dyVal = (rawDy.isFinite ? rawDy : 0.0).rounded()
            let dxVal = (rawDx.isFinite ? rawDx : 0.0).rounded()
            let clampedY = Int32(max(-10_000.0, min(10_000.0, dyVal)))
            let clampedX = Int32(max(-10_000.0, min(10_000.0, dxVal)))
            let savedCursor = CGEvent(source: nil)?.location
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
                move.post(tap: .cghidEventTap)
            }
            if let ev = makeTaggedScrollEvent(at: pt, dy: -clampedY, dx: -clampedX) {
                ev.post(tap: .cghidEventTap)
            }
            await restoreForegroundState(cursor: savedCursor, frontPID: savedFrontPID, drainUsec: 16_000)
            return true

        case "key_down":
            guard let combo = params.key, !combo.isEmpty else { return false }
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            switch await activateVirtualAppIfNeeded(displayID: displayID) {
            case .unavailable:
                return false
            case .activated:
                try? await Task.sleep(for: .milliseconds(15))
            case .alreadyFront:
                break
            }
            let posted = performCGKey(combo: combo)
            try? await Task.sleep(for: .milliseconds(15))
            await restoreForegroundState(cursor: nil, frontPID: savedFrontPID, drainUsec: 0)
            return posted

        case "text":
            guard let text = params.text, !text.isEmpty else { return false }
            let savedFrontPID: pid_t? = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier
            }
            switch await activateVirtualAppIfNeeded(displayID: displayID) {
            case .unavailable:
                return false
            case .activated:
                try? await Task.sleep(for: .milliseconds(15))
            case .alreadyFront:
                break
            }
            await performTypeText(text, stopOnCancel: false)
            try? await Task.sleep(for: .milliseconds(15))
            await restoreForegroundState(cursor: nil, frontPID: savedFrontPID, drainUsec: 0)
            return true

        default:
            return false
        }
    }

    private func currentCancelReason() -> String? {
        lock.withLock { cancelled ? (cancelReason ?? "cancelled") : nil }
    }

    private func resolvePoint(nx: Double, ny: Double, displayID: CGDirectDisplayID) -> CGPoint {
        let bounds = CGDisplayBounds(displayID)
        let px = max(0.0, min(bounds.width - 1.0, nx))
        let py = max(0.0, min(bounds.height - 1.0, ny))
        return CGPoint(x: bounds.origin.x + px, y: bounds.origin.y + py)
    }

    private func lookupAXElement(at pt: CGPoint) -> (AXUIElement, pid_t)? {
        if let hit = windowManager.windowInfoAt(displayPoint: pt) {
            windowManager.enableManualAccessibility(pid: hit.pid)
            let appEl = AXUIElementCreateApplication(hit.pid)
            var found: AXUIElement?
            if AXUIElementCopyElementAtPosition(appEl, Float(pt.x), Float(pt.y), &found) == .success,
               let el = found {
                return (el, hit.pid)
            }
        }

        let systemWide = AXUIElementCreateSystemWide()
        var found: AXUIElement?
        if AXUIElementCopyElementAtPosition(systemWide, Float(pt.x), Float(pt.y), &found) == .success,
           let el = found {
            var elPid: pid_t = 0
            AXUIElementGetPid(el, &elPid)
            return (el, elPid)
        }
        return nil
    }

    private struct AXInspection {
        let role: String
        let title: String
        let description: String
        let pid: Int32
        let supportsPress: Bool
        let supportsSetValue: Bool
    }

    private func inspectAXElement(_ element: AXUIElement, fallbackPID: pid_t) -> AXInspection {
        var pid: pid_t = fallbackPID
        AXUIElementGetPid(element, &pid)

        let role = axStringAttribute(element, kAXRoleAttribute) ?? ""
        let title = axStringAttribute(element, kAXTitleAttribute) ?? ""
        let desc = axStringAttribute(element, kAXDescriptionAttribute)
            ?? axStringAttribute(element, kAXHelpAttribute)
            ?? ""

        var actionsRef: CFArray?
        var supportsPress = false
        if AXUIElementCopyActionNames(element, &actionsRef) == .success,
           let actions = actionsRef as? [String] {
            supportsPress = actions.contains(kAXPressAction)
        }

        var settable: DarwinBoolean = false
        var supportsSetValue = false
        if AXUIElementIsAttributeSettable(element, kAXValueAttribute as CFString, &settable) == .success {
            supportsSetValue = settable.boolValue && isTextInputRole(role)
        }

        return AXInspection(
            role: role,
            title: title,
            description: desc,
            pid: pid,
            supportsPress: supportsPress,
            supportsSetValue: supportsSetValue
        )
    }

    private func isTextInputRole(_ role: String) -> Bool {
        switch role {
        case "AXTextField", "AXTextArea", "AXComboBox", "AXSearchField":
            return true
        default:
            return false
        }
    }

    private func axStringAttribute(_ element: AXUIElement, _ attribute: String) -> String? {
        var ref: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &ref) == .success else {
            return nil
        }
        return ref as? String
    }

    private func isSafeAXPressRole(_ role: String) -> Bool {
        switch role {
        case "AXButton", "AXCheckBox", "AXRadioButton", "AXMenuItem",
             "AXPopUpButton", "AXTab", "AXDisclosureTriangle":
            return true
        default:
            return false
        }
    }

    private func isMenuOrBarTarget(at pt: CGPoint) -> Bool {
        if windowManager.isPopupMenuAt(displayPoint: pt) {
            return true
        }
        guard let (element, _) = lookupAXElement(at: pt),
              let role = axStringAttribute(element, kAXRoleAttribute) else {
            return false
        }
        switch role {
        case "AXMenuItem", "AXMenu", "AXMenuBarItem", "AXMenuBar", "AXMenuButton":
            return true
        default:
            return false
        }
    }

    private func performAXClick(at pt: CGPoint) -> Bool {
        guard let (element, pid) = lookupAXElement(at: pt) else { return false }
        let info = inspectAXElement(element, fallbackPID: pid)
        guard info.supportsPress, isSafeAXPressRole(info.role) else { return false }
        return AXUIElementPerformAction(element, kAXPressAction as CFString) == .success
    }

    private func performAXMenuItemPress(at pt: CGPoint) -> Bool {
        let systemWide = AXUIElementCreateSystemWide()
        var found: AXUIElement?
        guard AXUIElementCopyElementAtPosition(systemWide, Float(pt.x), Float(pt.y), &found) == .success,
              let el = found,
              let role = axStringAttribute(el, kAXRoleAttribute),
              role == "AXMenuItem" else {
            return false
        }
        return AXUIElementPerformAction(el, kAXPressAction as CFString) == .success
    }

    private func ensureAppFrontmost(pid: pid_t, preferAX: Bool = true) async -> Bool {
        let alreadyFront = await MainActor.run {
            NSWorkspace.shared.frontmostApplication?.processIdentifier == pid
        }
        if alreadyFront {
            return true
        }

        let bundleURL: URL? = await MainActor.run {
            guard let app = NSRunningApplication(processIdentifier: pid) else { return nil }
            if app.isHidden {
                _ = app.unhide()
            }
            return app.bundleURL
        }

        // Prefer kAXFrontmostAttribute first: unlike LaunchServices activation, it does not
        // pull windows from other physical/fullscreen Spaces.
        if preferAX {
            let appEl = AXUIElementCreateApplication(pid)
            _ = AXUIElementSetAttributeValue(appEl, kAXFrontmostAttribute as CFString, kCFBooleanTrue)
            for _ in 0..<5 {
                try? await Task.sleep(for: .milliseconds(10))
                let isFront = await MainActor.run {
                    NSWorkspace.shared.frontmostApplication?.processIdentifier == pid
                }
                if isFront {
                    return true
                }
            }
        }

        // Fallback via LaunchServices openApplication(activates: true): unlike cooperative
        // NSRunningApplication.activate(), this succeeds from a .prohibited background sidecar on macOS 14+.
        if let bundleURL {
            await Self.activateAppViaWorkspace(bundleURL: bundleURL)
        } else {
            await MainActor.run {
                _ = NSRunningApplication(processIdentifier: pid)?.activate()
            }
        }
        let appEl = AXUIElementCreateApplication(pid)
        _ = AXUIElementSetAttributeValue(appEl, kAXFrontmostAttribute as CFString, kCFBooleanTrue)

        for step in 0..<6 {
            try? await Task.sleep(for: .milliseconds(10))
            let isFront = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier == pid
            }
            if isFront {
                return true
            }
            if step == 2 {
                _ = AXUIElementSetAttributeValue(appEl, kAXFrontmostAttribute as CFString, kCFBooleanTrue)
            }
        }
        return await MainActor.run {
            NSWorkspace.shared.frontmostApplication?.processIdentifier == pid
        }
    }

    @MainActor
    private static func activateAppViaWorkspace(bundleURL: URL) async {
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            let config = NSWorkspace.OpenConfiguration()
            config.activates = true
            NSWorkspace.shared.openApplication(at: bundleURL, configuration: config) { _, _ in
                continuation.resume()
            }
        }
    }

    private func activateAppAt(point: CGPoint, fallbackToFinderOnDesktop: Bool = false) async -> Int {
        guard let hit = windowManager.windowInfoAt(displayPoint: point) else {
            guard fallbackToFinderOnDesktop,
                  let finderPID = await MainActor.run(body: {
                      NSRunningApplication.runningApplications(withBundleIdentifier: "com.apple.finder").first?.processIdentifier
                  }) else {
                return 0
            }
            let wasFront = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier == finderPID
            }
            if !wasFront {
                _ = await ensureAppFrontmost(pid: finderPID, preferAX: true)
                return 35
            }
            return 0
        }
        let targetPID = hit.pid
        let wasFront = await MainActor.run {
            NSWorkspace.shared.frontmostApplication?.processIdentifier == targetPID
        }
        let preChanged = windowManager.focusWindow(hit)
        if !wasFront {
            _ = await ensureAppFrontmost(pid: targetPID, preferAX: true)
            _ = windowManager.focusWindow(hit)
            return 50
        }
        return preChanged ? 30 : 0
    }

    private func activateVirtualAppIfNeeded(displayID: CGDirectDisplayID) async -> VirtualFocusStatus {
        guard let win = windowManager.frontmostWindow(onDisplay: displayID) else {
            return .unavailable
        }
        let targetPID = win.pid
        let wasFront = await MainActor.run {
            NSWorkspace.shared.frontmostApplication?.processIdentifier == targetPID
        }
        let preChanged = windowManager.focusWindow(win)
        if !wasFront {
            guard await ensureAppFrontmost(pid: targetPID, preferAX: true) else {
                return .unavailable
            }
            _ = windowManager.focusWindow(win)
        }
        return (!wasFront || preChanged) ? .activated : .alreadyFront
    }

    private func executeSingleAction(
        _ action: ChunkAction,
        displayID: CGDirectDisplayID,
        humanIdleMs: Int,
        hasSubsequentKeyboard: Bool
    ) async -> SingleActionOutcome? {
        let verb = action.a.lowercased()
        let idleLimitMs = min(humanIdleMs, 120)

        switch verb {
        case "click":
            guard let x = action.x, let y = action.y else { return nil }
            let pt = resolvePoint(nx: x, ny: y, displayID: displayID)
            let onPopupMenu = windowManager.isPopupMenuAt(displayPoint: pt)
            if onPopupMenu && !hasSubsequentKeyboard {
                if performAXMenuItemPress(at: pt) {
                    emitAgentCursor(AgentCursorEvent(kind: "click", x: x, y: y))
                    return SingleActionOutcome(layer: .ax)
                }
            } else if !onPopupMenu && !hasSubsequentKeyboard {
                if performAXClick(at: pt) {
                    emitAgentCursor(AgentCursorEvent(kind: "click", x: x, y: y))
                    return SingleActionOutcome(layer: .ax)
                }
            }
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            let hittingMenu = onPopupMenu || isMenuOrBarTarget(at: pt)
            if !hittingMenu {
                let settleMs = await activateAppAt(point: pt)
                if settleMs > 0 {
                    try? await Task.sleep(for: .milliseconds(settleMs))
                }
            }
            emitAgentCursor(AgentCursorEvent(kind: "click", x: x, y: y))
            performCGMouseClick(at: pt, rightButton: false, clickCount: 1)
            return SingleActionOutcome(layer: .cg, keepForeground: hittingMenu)

        case "dbl", "double_click":
            guard let x = action.x, let y = action.y else { return nil }
            let pt = resolvePoint(nx: x, ny: y, displayID: displayID)
            let onPopupMenu = windowManager.isPopupMenuAt(displayPoint: pt)
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            let hittingMenu = onPopupMenu || isMenuOrBarTarget(at: pt)
            if !hittingMenu {
                let settleMs = await activateAppAt(point: pt)
                if settleMs > 0 {
                    try? await Task.sleep(for: .milliseconds(settleMs))
                }
            }
            emitAgentCursor(AgentCursorEvent(kind: "click", x: x, y: y))
            performCGMouseClick(at: pt, rightButton: false, clickCount: 2)
            return SingleActionOutcome(layer: .cg, keepForeground: hittingMenu)

        case "rclick", "right_click":
            guard let x = action.x, let y = action.y else { return nil }
            let pt = resolvePoint(nx: x, ny: y, displayID: displayID)
            let onPopupMenu = windowManager.isPopupMenuAt(displayPoint: pt)
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            let hittingMenu = onPopupMenu || isMenuOrBarTarget(at: pt)
            if !hittingMenu {
                let settleMs = await activateAppAt(point: pt)
                if settleMs > 0 {
                    try? await Task.sleep(for: .milliseconds(settleMs))
                }
            }
            emitAgentCursor(AgentCursorEvent(kind: "click", x: x, y: y))
            performCGMouseClick(at: pt, rightButton: true, clickCount: 1)
            return SingleActionOutcome(layer: .cg, keepForeground: true)

        case "hover":
            guard let x = action.x, let y = action.y else { return nil }
            let pt = resolvePoint(nx: x, ny: y, displayID: displayID)
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            emitAgentCursor(AgentCursorEvent(kind: "hover", x: x, y: y))
            performCGHover(at: pt)
            return SingleActionOutcome(layer: .cg)

        case "drag":
            guard let x1 = action.x, let y1 = action.y, let x2 = action.x2, let y2 = action.y2 else { return nil }
            let start = resolvePoint(nx: x1, ny: y1, displayID: displayID)
            let end = resolvePoint(nx: x2, ny: y2, displayID: displayID)
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            let dragSettleMs = await activateAppAt(point: start)
            if dragSettleMs > 0 {
                try? await Task.sleep(for: .milliseconds(dragSettleMs))
            }
            emitAgentCursor(AgentCursorEvent(kind: "drag", x: x1, y: y1, x2: x2, y2: y2))
            performCGDrag(from: start, to: end)
            return SingleActionOutcome(layer: .cg)

        case "scroll":
            let bounds = CGDisplayBounds(displayID)
            let localX = action.x ?? (bounds.width / 2.0)
            let localY = action.y ?? (bounds.height / 2.0)
            let pt = resolvePoint(
                nx: localX,
                ny: localY,
                displayID: displayID
            )
            let dxVal = (action.dx?.isFinite == true ? action.dx! : 0.0).rounded()
            let defaultDy = dxVal == 0.0 ? 120.0 : 0.0
            let dyVal = (action.dy?.isFinite == true ? action.dy! : defaultDy).rounded()
            let dy = Int32(max(-10_000.0, min(10_000.0, dyVal)))
            let dx = Int32(max(-10_000.0, min(10_000.0, dxVal)))
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            emitAgentCursor(AgentCursorEvent(kind: "scroll", x: localX, y: localY))
            performCGScroll(at: pt, dy: -dy, dx: -dx)
            return SingleActionOutcome(layer: .cg)

        case "type":
            guard let text = action.t else { return nil }
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            if IsSecureEventInputEnabled() {
                lock.withLock {
                    cancelled = true
                    cancelReason = "secure_input_active"
                }
                return nil
            }
            switch await activateVirtualAppIfNeeded(displayID: displayID) {
            case .unavailable:
                return nil
            case .activated:
                try? await Task.sleep(for: .milliseconds(25))
            case .alreadyFront:
                break
            }
            await performTypeText(text, stopOnCancel: true)
            return SingleActionOutcome(layer: .cg)

        case "key":
            guard let combo = action.k else { return nil }
            guard await waitForHumanIdle(humanIdleMs: idleLimitMs) else { return nil }
            if IsSecureEventInputEnabled() {
                lock.withLock {
                    cancelled = true
                    cancelReason = "secure_input_active"
                }
                return nil
            }
            switch await activateVirtualAppIfNeeded(displayID: displayID) {
            case .unavailable:
                return nil
            case .activated:
                try? await Task.sleep(for: .milliseconds(25))
            case .alreadyFront:
                break
            }
            guard performCGKey(combo: combo) else { return nil }
            return SingleActionOutcome(layer: .cg)

        case "wait":
            let waitMs = min(max(action.ms ?? 1_000, 100), 5_000)
            let deadline = FrameStream.nowMs() + Int64(waitMs)
            while FrameStream.nowMs() < deadline {
                if currentCancelReason() != nil {
                    return nil
                }
                let remaining = Int(min(100, max(1, deadline - FrameStream.nowMs())))
                try? await Task.sleep(for: .milliseconds(remaining))
            }
            return SingleActionOutcome(layer: .ax)

        default:
            return nil
        }
    }

    private func waitForHumanIdle(humanIdleMs: Int) async -> Bool {
        let requiredMs = Int64(max(0, humanIdleMs))
        guard requiredMs > 0 else { return currentCancelReason() == nil }

        let maxWaitDeadline = FrameStream.nowMs() + max(requiredMs * 4, 1_500)
        while FrameStream.nowMs() < maxWaitDeadline {
            if currentCancelReason() != nil {
                return false
            }
            let lastHuman = lock.withLock { lastHumanEventMs }
            if FrameStream.nowMs() - lastHuman >= requiredMs {
                return true
            }
            try? await Task.sleep(for: .milliseconds(15))
        }
        return currentCancelReason() == nil
    }

    private func stampWindow(_ ev: CGEvent, windowID: UInt32) {
        guard windowID != 0 else { return }
        let wid = Int64(windowID)
        for raw in [51, 91, 92] {
            if let field = CGEventField(rawValue: UInt32(raw)) {
                ev.setIntegerValueField(field, value: wid)
            }
        }
    }

    private func performCGHover(at pt: CGPoint) {
        beginSyntheticInjection()
        defer { endSyntheticInjection() }
        warpCursorTo(pt)
        if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
            move.post(tap: .cghidEventTap)
        }
    }

    private func beginSyntheticInjection() {
        lock.withLock { syntheticInjectionDepth += 1 }
    }

    private func endSyntheticInjection() {
        lock.withLock {
            if syntheticInjectionDepth > 0 {
                syntheticInjectionDepth -= 1
            }
            if syntheticInjectionDepth == 0 {
                syntheticSuppressionUntilMs = FrameStream.nowMs() + HumanInputPolicy.postWarpSuppressionMs
            }
        }
    }

    private func isPointerMoveOrDrag(_ type: CGEventType) -> Bool {
        switch type {
        case .mouseMoved, .leftMouseDragged, .rightMouseDragged, .otherMouseDragged:
            return true
        default:
            return false
        }
    }

    private func clampedPhysicalPointIfOnVirtual(
        _ point: CGPoint,
        virtualDisplayID: CGDirectDisplayID
    ) -> CGPoint? {
        guard virtualDisplayID != 0, virtualDisplayID != CGMainDisplayID() else {
            return nil
        }
        let vBounds = CGDisplayBounds(virtualDisplayID)
        guard !vBounds.isEmpty, vBounds.contains(point) else {
            return nil
        }
        let physical = VirtualDisplayManager.physicalDisplayRects(excluding: virtualDisplayID)
        guard !physical.isEmpty else {
            return nil
        }
        let clamped = VirtualDisplayGeometry.clampToNearestPhysical(
            x: Double(point.x),
            y: Double(point.y),
            physicalBounds: physical
        )
        return CGPoint(x: clamped.x, y: clamped.y)
    }

    private func sanitizePhysicalCursor(_ point: CGPoint) -> CGPoint {
        let (vID, isVirtual) = lock.withLock { (virtualDisplayID, isVirtualDisplayActive) }
        guard isVirtual,
              let clamped = clampedPhysicalPointIfOnVirtual(point, virtualDisplayID: vID) else {
            return point
        }
        return clamped
    }

    private func restoreForegroundState(
        cursor: CGPoint?,
        frontPID: pid_t?,
        drainUsec: useconds_t = 20_000,
        waitForFocusSettle: Bool = false
    ) async {
        if drainUsec > 0 {
            try? await Task.sleep(for: .milliseconds(max(1, Int(drainUsec / 1_000))))
        }
        if let cursor {
            beginSyntheticInjection()
            defer { endSyntheticInjection() }
            CGWarpMouseCursorPosition(sanitizePhysicalCursor(cursor))
            CGAssociateMouseAndMouseCursorPosition(1)
        }
        if let prevPID = frontPID {
            let alreadyFront = await MainActor.run {
                NSWorkspace.shared.frontmostApplication?.processIdentifier == prevPID
            }
            if !alreadyFront {
                _ = await ensureAppFrontmost(pid: prevPID, preferAX: true)
                windowManager.raiseFrontWindow(pid: prevPID)
                if waitForFocusSettle {
                    let switchedAtMs = FrameStream.nowMs()
                    let targetFrameMs = switchedAtMs + 45
                    let deadlineMs = switchedAtMs + 95
                    while FrameStream.nowMs() < deadlineMs {
                        if let latest = frameStream.latestFrame(), latest.timestampMs >= targetFrameMs {
                            break
                        }
                        let remaining = Int(min(15, max(1, deadlineMs - FrameStream.nowMs())))
                        try? await Task.sleep(for: .milliseconds(remaining))
                    }
                }
            }
        }
    }

    private func makePrivateMouseSource() -> CGEventSource? {
        let source = CGEventSource(stateID: .privateState)
        source?.localEventsSuppressionInterval = 0.0
        return source
    }

    private func warpCursorTo(_ pt: CGPoint) {
        CGWarpMouseCursorPosition(pt)
        CGAssociateMouseAndMouseCursorPosition(1)
    }

    private func makeTaggedMouseEvent(
        type: CGEventType,
        point: CGPoint,
        button: CGMouseButton,
        clickState: Int64 = 1,
        buttonNumber: Int64? = nil
    ) -> CGEvent? {
        let source = makePrivateMouseSource()
        guard let ev = CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: point, mouseButton: button) else {
            return nil
        }
        ev.flags = []
        ev.setIntegerValueField(.mouseEventClickState, value: clickState)
        if let buttonNumber {
            ev.setIntegerValueField(.mouseEventButtonNumber, value: buttonNumber)
        }
        ev.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        return ev
    }

    private func makeTaggedScrollEvent(at point: CGPoint, dy: Int32, dx: Int32 = 0) -> CGEvent? {
        let source = makePrivateMouseSource()
        guard let ev = CGEvent(
            scrollWheelEvent2Source: source,
            units: .pixel,
            wheelCount: dx != 0 ? 2 : 1,
            wheel1: dy,
            wheel2: dx,
            wheel3: 0
        ) else {
            return nil
        }
        ev.flags = []
        ev.location = point
        ev.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        return ev
    }

    private func performCGMouseClick(at pt: CGPoint, rightButton: Bool, clickCount: Int) {
        let downType: CGEventType = rightButton ? .rightMouseDown : .leftMouseDown
        let upType: CGEventType = rightButton ? .rightMouseUp : .leftMouseUp
        let button: CGMouseButton = rightButton ? .right : .left

        beginSyntheticInjection()
        defer { endSyntheticInjection() }
        warpCursorTo(pt)
        if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
            move.post(tap: .cghidEventTap)
        }
        usleep(12_000)
        for clickIdx in 1...clickCount {
            if let down = makeTaggedMouseEvent(type: downType, point: pt, button: button, clickState: Int64(clickIdx)) {
                down.post(tap: .cghidEventTap)
            }
            usleep(32_000)
            if let up = makeTaggedMouseEvent(type: upType, point: pt, button: button, clickState: Int64(clickIdx)) {
                up.post(tap: .cghidEventTap)
            }
            if clickIdx < clickCount {
                usleep(12_000)
            }
        }
        usleep(18_000)
    }

    private func performCGDrag(from start: CGPoint, to end: CGPoint) {
        beginSyntheticInjection()
        defer { endSyntheticInjection() }
        warpCursorTo(start)
        if let move = makeTaggedMouseEvent(type: .mouseMoved, point: start, button: .left) {
            move.post(tap: .cghidEventTap)
        }
        usleep(12_000)
        if let down = makeTaggedMouseEvent(type: .leftMouseDown, point: start, button: .left) {
            down.post(tap: .cghidEventTap)
        }
        usleep(16_000)
        let steps = 8
        for step in 1...steps {
            let frac = Double(step) / Double(steps)
            let p = CGPoint(
                x: start.x + (end.x - start.x) * frac,
                y: start.y + (end.y - start.y) * frac
            )
            if let drag = makeTaggedMouseEvent(type: .leftMouseDragged, point: p, button: .left) {
                drag.post(tap: .cghidEventTap)
            }
            usleep(10_000)
        }
        if let up = makeTaggedMouseEvent(type: .leftMouseUp, point: end, button: .left) {
            up.post(tap: .cghidEventTap)
        }
        usleep(18_000)
    }

    private func performCGScroll(at pt: CGPoint, dy: Int32, dx: Int32 = 0, drainUsec: useconds_t = 18_000) {
        beginSyntheticInjection()
        defer { endSyntheticInjection() }
        warpCursorTo(pt)
        if let move = makeTaggedMouseEvent(type: .mouseMoved, point: pt, button: .left) {
            move.post(tap: .cghidEventTap)
        }
        if let ev = makeTaggedScrollEvent(at: pt, dy: dy, dx: dx) {
            ev.post(tap: .cghidEventTap)
        }
        if drainUsec > 0 {
            usleep(drainUsec)
        }
    }

    private func isPurePrintableASCII(_ s: String) -> Bool {
        s.unicodeScalars.allSatisfy { $0.value >= 0x20 && $0.value <= 0x7E }
    }

    private func makePrivateKeyboardSource() -> CGEventSource? {
        CGEventSource(stateID: .privateState)
    }

    private func releaseModifierKeys(_ flags: CGEventFlags, source: CGEventSource?) {
        let modKeys: [(CGEventFlags, CGKeyCode)] = [
            (.maskCommand, 0x37),
            (.maskShift, 0x38),
            (.maskAlternate, 0x3A),
            (.maskControl, 0x3B),
        ]
        var posted = false
        for (flag, code) in modKeys where flags.contains(flag) {
            if let up = CGEvent(keyboardEventSource: source, virtualKey: code, keyDown: false) {
                up.flags = []
                up.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
                up.post(tap: .cghidEventTap)
                posted = true
            }
        }
        if posted {
            usleep(5_000)
        }
    }

    private func performCGTypeASCII(_ text: String, stopOnCancel: Bool) {
        let source = makePrivateKeyboardSource()
        let units = Array(text.utf16)
        for (index, unit) in units.enumerated() {
            if stopOnCancel && currentCancelReason() != nil {
                break
            }
            var codeUnit = unit
            if let down = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: true),
               let up = CGEvent(keyboardEventSource: source, virtualKey: 0, keyDown: false) {
                down.flags = []
                up.flags = []
                down.keyboardSetUnicodeString(stringLength: 1, unicodeString: &codeUnit)
                up.keyboardSetUnicodeString(stringLength: 1, unicodeString: &codeUnit)
                down.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
                up.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
                down.post(tap: .cghidEventTap)
                up.post(tap: .cghidEventTap)
            }
            if index + 1 < units.count {
                usleep(3_000)
            }
        }
    }

    private func postCmdV() {
        let source = makePrivateKeyboardSource()
        guard let down = CGEvent(keyboardEventSource: source, virtualKey: 0x09, keyDown: true),
              let up = CGEvent(keyboardEventSource: source, virtualKey: 0x09, keyDown: false) else {
            return
        }
        down.flags = .maskCommand
        up.flags = .maskCommand
        down.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        up.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        down.post(tap: .cghidEventTap)
        usleep(8_000)
        up.post(tap: .cghidEventTap)
        releaseModifierKeys(.maskCommand, source: source)
    }

    @MainActor
    private static func snapshotAndSetPasteboard(_ text: String) -> ([[String: Data]], Int) {
        let pb = NSPasteboard.general
        var savedItems: [[String: Data]] = []
        if let items = pb.pasteboardItems {
            savedItems.reserveCapacity(items.count)
            for item in items {
                var typeMap: [String: Data] = [:]
                for type in item.types {
                    if let data = item.data(forType: type) {
                        typeMap[type.rawValue] = data
                    }
                }
                if !typeMap.isEmpty {
                    savedItems.append(typeMap)
                }
            }
        }
        _ = pb.clearContents()
        _ = pb.setString(text, forType: .string)
        return (savedItems, pb.changeCount)
    }

    @MainActor
    private static func restorePasteboard(_ savedItems: [[String: Data]], ifChangeCountEquals expected: Int) {
        let pb = NSPasteboard.general
        guard pb.changeCount == expected else { return }
        _ = pb.clearContents()
        guard !savedItems.isEmpty else { return }
        var items: [NSPasteboardItem] = []
        items.reserveCapacity(savedItems.count)
        for typeMap in savedItems {
            let item = NSPasteboardItem()
            for (rawType, data) in typeMap {
                _ = item.setData(data, forType: NSPasteboard.PasteboardType(rawValue: rawType))
            }
            items.append(item)
        }
        _ = pb.writeObjects(items)
    }

    private func performTypeText(_ text: String, stopOnCancel: Bool = false) async {
        guard !text.isEmpty else { return }
        if isPurePrintableASCII(text) {
            performCGTypeASCII(text, stopOnCancel: stopOnCancel)
            return
        }
        let (savedItems, expectedChangeCount) = await MainActor.run {
            Self.snapshotAndSetPasteboard(text)
        }
        postCmdV()
        try? await Task.sleep(for: .milliseconds(65))
        await MainActor.run {
            Self.restorePasteboard(savedItems, ifChangeCountEquals: expectedChangeCount)
        }
    }

    @discardableResult
    private func performCGKey(combo: String) -> Bool {
        let source = makePrivateKeyboardSource()
        guard let (keyCode, flags) = parseKeyCombo(combo),
              let down = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: true),
              let up = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: false) else {
            return false
        }
        down.flags = flags
        up.flags = flags
        down.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        up.setIntegerValueField(.eventSourceUserData, value: hachimiEventTag)
        down.post(tap: .cghidEventTap)
        usleep(8_000)
        up.post(tap: .cghidEventTap)
        if !flags.isEmpty {
            releaseModifierKeys(flags, source: source)
        }
        return true
    }

    private func parseKeyCombo(_ combo: String) -> (CGKeyCode, CGEventFlags)? {
        let normalized = combo.trimmingCharacters(in: .whitespaces).lowercased()
        guard !normalized.isEmpty else { return nil }

        var parts: [String]
        if normalized == "+" {
            parts = ["+"]
        } else if normalized.hasSuffix("++") {
            let prefix = String(normalized.dropLast(2))
            parts = prefix
                .split(separator: "+")
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .filter { !$0.isEmpty }
            parts.append("+")
        } else {
            parts = normalized
                .split(separator: "+")
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .filter { !$0.isEmpty }
            if normalized.hasSuffix("+") && normalized.dropLast().trimmingCharacters(in: .whitespaces).hasSuffix("+") {
                parts.append("+")
            }
        }
        guard !parts.isEmpty else { return nil }

        var flags: CGEventFlags = []
        var mainKey: String?
        for token in parts {
            switch token {
            case "cmd", "command", "meta", "super":
                flags.insert(.maskCommand)
            case "shift":
                flags.insert(.maskShift)
            case "alt", "opt", "option":
                flags.insert(.maskAlternate)
            case "ctrl", "control":
                flags.insert(.maskControl)
            case "+", "plus":
                flags.insert(.maskShift)
                mainKey = "="
            default:
                mainKey = token
            }
        }
        guard let key = mainKey, let code = macKeyCodeTable[key] else {
            return nil
        }
        return (code, flags)
    }
}

private let macKeyCodeTable: [String: CGKeyCode] = [
    "a": 0x00, "s": 0x01, "d": 0x02, "f": 0x03, "h": 0x04, "g": 0x05, "z": 0x06,
    "x": 0x07, "c": 0x08, "v": 0x09, "b": 0x0B, "q": 0x0C, "w": 0x0D, "e": 0x0E,
    "r": 0x0F, "y": 0x10, "t": 0x11, "1": 0x12, "2": 0x13, "3": 0x14, "4": 0x15,
    "6": 0x16, "5": 0x17, "=": 0x18, "9": 0x19, "7": 0x1A, "-": 0x1B, "8": 0x1C,
    "0": 0x1D, "]": 0x1E, "o": 0x1F, "u": 0x20, "[": 0x21, "i": 0x22, "p": 0x23,
    "l": 0x25, "j": 0x26, "'": 0x27, "k": 0x28, ";": 0x29, "\\": 0x2A, ",": 0x2B,
    "/": 0x2C, "n": 0x2D, "m": 0x2E, ".": 0x2F, "`": 0x32,
    "return": 0x24, "enter": 0x24,
    "tab": 0x30,
    "space": 0x31,
    "backspace": 0x33,
    "escape": 0x35, "esc": 0x35,
    "delete": 0x75, "forwarddelete": 0x75, "del": 0x75,
    "home": 0x73, "end": 0x77,
    "pageup": 0x74, "pagedown": 0x79,
    "left": 0x7B, "right": 0x7C, "down": 0x7D, "up": 0x7E,
    "f1": 0x7A, "f2": 0x78, "f3": 0x63, "f4": 0x76, "f5": 0x60, "f6": 0x61,
    "f7": 0x62, "f8": 0x64, "f9": 0x65, "f10": 0x6D, "f11": 0x67, "f12": 0x6F,
]
