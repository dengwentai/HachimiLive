import DisplayMacCore
import Foundation
import Testing

@Suite("WireCodec and FrameStateClassifier")
struct FrameClassifierTests {
    private func makeGrid(fill: UInt8 = 100, edits: [(Int, UInt8)] = []) -> [UInt8] {
        var grid = [UInt8](repeating: fill, count: FrameStateClassifier.cellCount)
        for (idx, val) in edits {
            grid[idx] = val
        }
        return grid
    }

    private func makeBlockEdits(start: Int, count: Int, value: UInt8) -> [(Int, UInt8)] {
        (start..<(start + count)).map { ($0, value) }
    }

    private func makeFrame(seq: UInt64, ts: Int64, grid: [UInt8]) -> FrameRecord<UInt64> {
        FrameRecord(seq: seq, timestampMs: ts, width: 1280, height: 800, grid: grid, payload: seq)
    }

    @Test("WireCodec round-trip with 1 PNG frame")
    func wireCodecSingleFrameRoundTrip() throws {
        let png1 = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x01, 0x02, 0x03])
        let res = CaptureResult(
            seq: 42,
            width: 1280,
            height: 800,
            status: FrameStatus.static.rawValue,
            diffRatio: 0.04,
            timestampsMs: [1_700_000_000_000]
        )
        let header = WireHeader(
            kind: "resp",
            id: 7,
            method: "capture",
            result: try JSONValue.from(res)
        )
        let encoded = try WireCodec.encode(header: header, frames: [png1])

        let totalLen = encoded.prefix(4).reduce(UInt32(0)) { ($0 << 8) | UInt32($1) }
        #expect(Int(totalLen) == encoded.count - 4)

        let decoded = try WireCodec.decode(from: encoded)
        #expect(decoded.header.kind == "resp")
        #expect(decoded.header.id == 7)
        #expect(decoded.header.method == "capture")
        #expect(decoded.header.frameLengths == [png1.count])
        #expect(decoded.frames.count == 1)
        #expect(decoded.frames[0] == png1)

        let decodedRes = try #require(decoded.header.result).decode(CaptureResult.self)
        #expect(decodedRes == res)
    }

    @Test("WireCodec round-trip with 2 concatenated PNG frames")
    func wireCodecTwoFramesRoundTrip() throws {
        let png1 = Data([0x89, 0x50, 0x4E, 0x47, 0xAA, 0xBB])
        let png2 = Data([0x89, 0x50, 0x4E, 0x47, 0xCC, 0xDD, 0xEE, 0xFF])
        let res = ExecuteChunkResult(
            chunkID: 99,
            executedCount: 2,
            abortedReason: nil,
            layerUsed: "AX",
            seq: 105,
            width: 1280,
            height: 800,
            status: FrameStatus.dynamic.rawValue,
            diffRatio: 0.025,
            timestampsMs: [1000, 1300]
        )
        let header = WireHeader(
            kind: "resp",
            id: 12,
            method: "execute_chunk",
            result: try JSONValue.from(res)
        )
        let encoded = try WireCodec.encode(header: header, frames: [png1, png2])
        let decoded = try WireCodec.decode(from: encoded)

        #expect(decoded.header.frameLengths == [png1.count, png2.count])
        #expect(decoded.frames.count == 2)
        #expect(decoded.frames[0] == png1)
        #expect(decoded.frames[1] == png2)
        #expect(decoded.payload == png1 + png2)

        let decodedRes = try #require(decoded.header.result).decode(ExecuteChunkResult.self)
        #expect(decodedRes == res)
    }

    @Test("FrameStateClassifier classifies STATIC after change onset + 2 stable frames")
    func classifierStatic() {
        #expect(FrameStateClassifier.stableFrameCount == 2)
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 50)
        let changedGrid = makeGrid(fill: 50, edits: makeBlockEdits(start: 200, count: 60, value: 220))

        let baseline = makeFrame(seq: 1, ts: 1000, grid: baseGrid)
        let window = [
            makeFrame(seq: 2, ts: 1033, grid: changedGrid),
            makeFrame(seq: 3, ts: 1066, grid: changedGrid),
            makeFrame(seq: 4, ts: 1100, grid: changedGrid),
        ]

        #expect(classifier.shouldSettleEarly(baseline: baseline, window: window))
        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .static)
        #expect(result.selectedFrames.count == 1)
        #expect(result.selectedFrames[0].seq == 4)
        #expect(result.timestampsMs == [1100])
        #expect(result.diffRatio > 0.02)
    }

    @Test("FrameStateClassifier classifies DYNAMIC on continuous motion at 450ms and picks [t-400ms, t-0ms]")
    func classifierDynamic() {
        let classifier = FrameStateClassifier()
        let baseline = makeFrame(seq: 1, ts: 1000, grid: makeGrid(fill: 40))

        var window: [FrameRecord<UInt64>] = []
        for i in 1...14 {
            let ts = Int64(1000 + i * 33)
            let start = (i * 25) % 2000
            let grid = makeGrid(fill: 40, edits: makeBlockEdits(start: start, count: 25, value: 230))
            window.append(makeFrame(seq: UInt64(1 + i), ts: ts, grid: grid))
        }

        #expect(!classifier.shouldSettleEarly(baseline: baseline, window: window))
        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .dynamic)
        #expect(result.selectedFrames.count == 2)
        #expect(result.selectedFrames[1].seq == 15)
        #expect(result.selectedFrames[0].seq == 3)
        #expect(result.timestampsMs == [1066, 1462])
    }

    @Test("FrameStateClassifier classifies mid-window spike-and-revert as STATIC with 1 frame")
    func classifierSpikeAndRevertStatic() {
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 80)
        let toastGrid = makeGrid(fill: 80, edits: makeBlockEdits(start: 500, count: 80, value: 240))

        let baseline = makeFrame(seq: 1, ts: 2000, grid: baseGrid)
        let window = [
            makeFrame(seq: 2, ts: 2033, grid: baseGrid),
            makeFrame(seq: 3, ts: 2100, grid: toastGrid),
            makeFrame(seq: 4, ts: 2166, grid: baseGrid),
            makeFrame(seq: 5, ts: 2200, grid: baseGrid),
            makeFrame(seq: 6, ts: 2233, grid: baseGrid),
            makeFrame(seq: 7, ts: 2266, grid: baseGrid),
        ]

        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .static)
        #expect(result.selectedFrames.count == 1)
        #expect(result.selectedFrames[0].seq == 7)
        #expect(result.timestampsMs == [2266])
        #expect(result.diffRatio == 0.0)
    }

    @Test("FrameStateClassifier classifies flat frames as STATIC with 1 frame")
    func classifierFlatFramesStatic() {
        let classifier = FrameStateClassifier()
        let flat = makeGrid(fill: 120)
        let baseline = makeFrame(seq: 1, ts: 3000, grid: flat)
        let window = [
            makeFrame(seq: 2, ts: 3100, grid: flat),
            makeFrame(seq: 3, ts: 3200, grid: flat),
            makeFrame(seq: 4, ts: 3300, grid: flat),
            makeFrame(seq: 5, ts: 3450, grid: flat),
        ]

        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .static)
        #expect(result.selectedFrames.count == 1)
        #expect(result.selectedFrames[0].seq == 5)
        #expect(result.diffRatio == 0.0)
    }

    @Test("FrameStateClassifier filters periodic <0.15% cursor blink as STATIC instead of DYNAMIC")
    func classifierCursorBlinkNoiseFilter() {
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 60)
        let pageEdits = makeBlockEdits(start: 300, count: 100, value: 210)
        let cursorOff = makeGrid(fill: 60, edits: pageEdits)
        let cursorOn = makeGrid(fill: 60, edits: pageEdits + [(42, 250), (43, 250)])

        let baseline = makeFrame(seq: 1, ts: 4000, grid: baseGrid)
        let window = [
            makeFrame(seq: 2, ts: 4033, grid: cursorOff),
            makeFrame(seq: 3, ts: 4066, grid: cursorOn),
            makeFrame(seq: 4, ts: 4100, grid: cursorOff),
            makeFrame(seq: 5, ts: 4133, grid: cursorOn),
            makeFrame(seq: 6, ts: 4166, grid: cursorOff),
            makeFrame(seq: 7, ts: 4200, grid: cursorOn),
        ]

        let mask = classifier.detectPeriodicNoiseMask(baseline: baseline, window: window)
        #expect(mask == Set([42, 43]))
        #expect(classifier.shouldSettleEarly(baseline: baseline, window: window))

        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .static)
        #expect(result.selectedFrames.count == 1)
        #expect(result.selectedFrames[0].seq == 7)
    }

    @Test("FrameRingBuffer retains at most 2 seconds and 60 frames")
    func ringBufferEviction() {
        var ring = FrameRingBuffer<UInt64>(maxCapacity: 60, maxAgeMs: 2_000)
        let grid = makeGrid(fill: 10)
        for i in 0..<80 {
            let ts = Int64(i * 40)
            ring.append(makeFrame(seq: UInt64(i + 1), ts: ts, grid: grid))
        }
        #expect(ring.count <= 60)
        #expect(ring.latest?.seq == 80)
        if let first = ring.allFrames.first, let last = ring.latest {
            #expect(last.timestampMs - first.timestampMs <= 2_000)
        }
    }

    @Test("WindowFilter excludes self, parent, hachimi, and macOS system UI owners while keeping user apps")
    func windowFilterExcludesSelfAndSystemUI() {
        let selfPID: Int32 = 1001
        let parentPID: Int32 = 1000

        #expect(!WindowFilter.shouldInclude(appName: "Google Chrome", pid: selfPID, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Google Chrome", pid: parentPID, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "hachimi", pid: 2001, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "HachimiLive", pid: 2002, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "universalAccessAuthWarn", pid: 2003, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Control Center", pid: 2004, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "WindowManager", pid: 2005, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Notification Center", pid: 2006, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Spotlight", pid: 2007, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Dock", pid: 2008, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "Wallpaper", pid: 2009, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "ScreenCapture", pid: 2010, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "UserNotificationCenter", pid: 2011, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "SystemUIServer", pid: 2012, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "loginwindow", pid: 2013, selfPID: selfPID, parentPID: parentPID))
        #expect(!WindowFilter.shouldInclude(appName: "CoreServicesUIAgent", pid: 2014, selfPID: selfPID, parentPID: parentPID))

        #expect(WindowFilter.shouldInclude(appName: "Google Chrome", pid: 3001, selfPID: selfPID, parentPID: parentPID))
        #expect(WindowFilter.shouldInclude(appName: "Citrix Viewer", pid: 3002, selfPID: selfPID, parentPID: parentPID))
    }

    @Test("InitDisplayResult and PermissionStatusResult encode screen_capture_granted and ax_trusted")
    func permissionWireTypesEncoding() throws {
        let initRes = InitDisplayResult(
            displayID: 0,
            width: 1280,
            height: 800,
            virtual: false,
            axTrusted: true,
            screenCaptureGranted: false
        )
        let initData = try JSONEncoder().encode(initRes)
        let initVal = try JSONDecoder().decode(JSONValue.self, from: initData)
        guard case .object(let initObj) = initVal else {
            Issue.record("Expected JSON object for InitDisplayResult")
            return
        }
        #expect(initObj["screen_capture_granted"] == .bool(false))
        #expect(initObj["ax_trusted"] == .bool(true))
        #expect(initObj["virtual"] == .bool(false))
        #expect(try JSONDecoder().decode(InitDisplayResult.self, from: initData) == initRes)

        let reqParams = RequestPermissionParams(kind: "accessibility")
        let reqData = try JSONEncoder().encode(reqParams)
        #expect(try JSONDecoder().decode(RequestPermissionParams.self, from: reqData) == reqParams)

        let permRes = PermissionStatusResult(screenCaptureGranted: true, axTrusted: false)
        let permData = try JSONEncoder().encode(permRes)
        let permVal = try JSONDecoder().decode(JSONValue.self, from: permData)
        guard case .object(let permObj) = permVal else {
            Issue.record("Expected JSON object for PermissionStatusResult")
            return
        }
        #expect(permObj["screen_capture_granted"] == .bool(true))
        #expect(permObj["ax_trusted"] == .bool(false))
        #expect(try JSONDecoder().decode(PermissionStatusResult.self, from: permData) == permRes)
    }

    @Test("WindowEntry thumbnail_b64, ListWindowsParams, and InjectInputParams round-trip")
    func windowThumbnailAndInjectInputWireTypes() throws {
        let withThumb = WindowEntry(
            windowID: 42,
            pid: 9001,
            appName: "Safari",
            title: "Docs",
            onVirtual: true,
            thumbnailB64: "/9j/4AAQSkZJRg=="
        )
        let withThumbData = try JSONEncoder().encode(withThumb)
        let withThumbVal = try JSONDecoder().decode(JSONValue.self, from: withThumbData)
        guard case .object(let withThumbObj) = withThumbVal else {
            Issue.record("Expected JSON object for WindowEntry")
            return
        }
        #expect(withThumbObj["thumbnail_b64"] == .string("/9j/4AAQSkZJRg=="))
        #expect(try JSONDecoder().decode(WindowEntry.self, from: withThumbData) == withThumb)

        let withoutThumb = WindowEntry(
            windowID: 43,
            pid: 9002,
            appName: "Notes",
            title: "Scratch",
            onVirtual: false
        )
        let withoutThumbData = try JSONEncoder().encode(withoutThumb)
        let withoutThumbVal = try JSONDecoder().decode(JSONValue.self, from: withoutThumbData)
        guard case .object(let withoutThumbObj) = withoutThumbVal else {
            Issue.record("Expected JSON object for WindowEntry without thumbnail")
            return
        }
        #expect(withoutThumbObj["thumbnail_b64"] == nil)
        #expect(try JSONDecoder().decode(WindowEntry.self, from: withoutThumbData) == withoutThumb)

        let defaultListParams = try JSONDecoder().decode(ListWindowsParams.self, from: Data("{}".utf8))
        #expect(defaultListParams == ListWindowsParams(includeThumbnails: true))
        let explicitListParams = try JSONDecoder().decode(
            ListWindowsParams.self,
            from: Data("{\"include_thumbnails\":false}".utf8)
        )
        #expect(explicitListParams == ListWindowsParams(includeThumbnails: false))

        let clickInput = InjectInputParams(
            kind: "mouse_down",
            x: 640.5,
            y: 320.25,
            button: "right",
            clickCount: 2,
            dy: -120.0,
            key: "cmd+c",
            text: "hello"
        )
        let clickData = try JSONEncoder().encode(clickInput)
        let clickVal = try JSONDecoder().decode(JSONValue.self, from: clickData)
        guard case .object(let clickObj) = clickVal else {
            Issue.record("Expected JSON object for InjectInputParams")
            return
        }
        #expect(clickObj["kind"] == .string("mouse_down"))
        #expect(clickObj["click_count"] == .int(2))
        #expect(clickObj["button"] == .string("right"))
        #expect(clickObj["key"] == .string("cmd+c"))
        #expect(clickObj["text"] == .string("hello"))
        #expect(try JSONDecoder().decode(InjectInputParams.self, from: clickData) == clickInput)
    }

    @Test("InjectInputParams drag with x2/y2 round-trips through JSON")
    func injectInputParamsDragRoundTrip() throws {
        let dragInput = InjectInputParams(
            kind: "drag",
            x: 100,
            y: 200,
            x2: 340,
            y2: 480,
            button: "left"
        )
        let dragData = try JSONEncoder().encode(dragInput)
        let dragVal = try JSONDecoder().decode(JSONValue.self, from: dragData)
        guard case .object(let dragObj) = dragVal else {
            Issue.record("Expected JSON object for InjectInputParams drag")
            return
        }
        #expect(dragObj["kind"] == .string("drag"))
        #expect(dragObj["x"] == .int(100) || dragObj["x"] == .double(100))
        #expect(dragObj["y"] == .int(200) || dragObj["y"] == .double(200))
        #expect(dragObj["x2"] == .int(340) || dragObj["x2"] == .double(340))
        #expect(dragObj["y2"] == .int(480) || dragObj["y2"] == .double(480))
        #expect(dragObj["button"] == .string("left"))
        #expect(try JSONDecoder().decode(InjectInputParams.self, from: dragData) == dragInput)
    }

    @Test("PortalCursorEvent round-trips through JSON with and without input_kind")
    func portalCursorEventRoundTrip() throws {
        let withKind = PortalCursorEvent(
            active: true,
            x: 412.5,
            y: 256.25,
            pressed: true,
            inputKind: "click"
        )
        let withKindData = try JSONEncoder().encode(withKind)
        let withKindVal = try JSONDecoder().decode(JSONValue.self, from: withKindData)
        guard case .object(let withKindObj) = withKindVal else {
            Issue.record("Expected JSON object for PortalCursorEvent with input_kind")
            return
        }
        #expect(withKindObj["active"] == .bool(true))
        #expect(withKindObj["x"] == .double(412.5))
        #expect(withKindObj["y"] == .double(256.25))
        #expect(withKindObj["pressed"] == .bool(true))
        #expect(withKindObj["input_kind"] == .string("click"))
        #expect(try JSONDecoder().decode(PortalCursorEvent.self, from: withKindData) == withKind)

        let withoutKind = PortalCursorEvent(
            active: false,
            x: 0.0,
            y: 0.0,
            pressed: false
        )
        let withoutKindData = try JSONEncoder().encode(withoutKind)
        let withoutKindVal = try JSONDecoder().decode(JSONValue.self, from: withoutKindData)
        guard case .object(let withoutKindObj) = withoutKindVal else {
            Issue.record("Expected JSON object for PortalCursorEvent without input_kind")
            return
        }
        #expect(withoutKindObj["active"] == .bool(false))
        #expect(withoutKindObj["pressed"] == .bool(false))
        #expect(withoutKindObj["input_kind"] == nil)
        #expect(try JSONDecoder().decode(PortalCursorEvent.self, from: withoutKindData) == withoutKind)
    }

    @Test("AgentCursorEvent round-trips through JSON for click and drag")
    func agentCursorEventJSONRoundTrip() throws {
        let click = AgentCursorEvent(kind: "click", x: 173, y: 1026)
        let clickData = try JSONEncoder().encode(click)
        let clickVal = try JSONDecoder().decode(JSONValue.self, from: clickData)
        guard case .object(let clickObj) = clickVal else {
            Issue.record("Expected JSON object for AgentCursorEvent click")
            return
        }
        #expect(clickObj["kind"] == .string("click"))
        #expect(clickObj["x"] == .int(173))
        #expect(clickObj["y"] == .int(1026))
        #expect(clickObj["x2"] == nil)
        #expect(clickObj["y2"] == nil)
        #expect(try JSONDecoder().decode(AgentCursorEvent.self, from: clickData) == click)

        let drag = AgentCursorEvent(kind: "drag", x: 499, y: 1026, x2: 614, y2: 1026)
        let dragData = try JSONEncoder().encode(drag)
        #expect(try JSONDecoder().decode(AgentCursorEvent.self, from: dragData) == drag)
    }

    @Test("WireCodec rejects negative frame_lengths without crashing")
    func wireCodecRejectsNegativeFrameLengths() throws {
        let header = WireHeader(
            kind: "resp",
            id: 1,
            method: "capture",
            frameLengths: [-4, 4]
        )
        let encoded = try WireCodec.encode(header: header, payload: Data())
        #expect(throws: WireCodecError.frameLengthMismatch(expected: -1, actual: 0)) {
            _ = try WireCodec.decode(from: encoded)
        }
    }

    @Test("ExecuteChunkParams decodes approved flag with false default")
    func executeChunkParamsApprovedDecoding() throws {
        let defaultParams = try JSONDecoder().decode(
            ExecuteChunkParams.self,
            from: Data("{\"chunk_id\":7,\"actions\":[]}".utf8)
        )
        #expect(defaultParams.chunkID == 7)
        #expect(defaultParams.approved == false)

        let approvedParams = try JSONDecoder().decode(
            ExecuteChunkParams.self,
            from: Data("{\"chunk_id\":8,\"actions\":[],\"approved\":true}".utf8)
        )
        #expect(approvedParams.chunkID == 8)
        #expect(approvedParams.approved == true)
    }

    @Test("LaunchAppParams and LaunchAppResult round-trip through JSON")
    func launchAppWireTypesRoundTrip() throws {
        let params = LaunchAppParams(app: "Notes")
        let paramsData = try JSONEncoder().encode(params)
        let paramsVal = try JSONDecoder().decode(JSONValue.self, from: paramsData)
        guard case .object(let paramsObj) = paramsVal else {
            Issue.record("Expected JSON object for LaunchAppParams")
            return
        }
        #expect(paramsObj["app"] == .string("Notes"))
        #expect(try JSONDecoder().decode(LaunchAppParams.self, from: paramsData) == params)

        let res = LaunchAppResult(ok: true, launched: "备忘录")
        let resData = try JSONEncoder().encode(res)
        let resVal = try JSONDecoder().decode(JSONValue.self, from: resData)
        guard case .object(let resObj) = resVal else {
            Issue.record("Expected JSON object for LaunchAppResult")
            return
        }
        #expect(resObj["ok"] == .bool(true))
        #expect(resObj["launched"] == .string("备忘录"))
        #expect(try JSONDecoder().decode(LaunchAppResult.self, from: resData) == res)
    }

    @Test("WindowFilter.deduplicate collapses same-PID overlapping backing windows while preserving distinct windows")
    func windowFilterDeduplicateOverlappingBackingWindows() {
        let feishuFront = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74239, pid: 72646, appName: "飞书", title: "飞书", onVirtual: false),
            x: 24, y: 54, width: 2512, height: 1272
        )
        let feishuBackingSameTitle = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74229, pid: 72646, appName: "飞书", title: "飞书", onVirtual: false),
            x: 24, y: 55, width: 2512, height: 1271
        )
        let untitledFront = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 80001, pid: 72650, appName: "ElectronApp", title: "", onVirtual: false),
            x: 0, y: 25, width: 1280, height: 775
        )
        let titledBacking = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 80002, pid: 72650, appName: "ElectronApp", title: "Workspace", onVirtual: false),
            x: 0, y: 25, width: 1280, height: 775
        )
        let chromeMaxA = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 90001, pid: 1049, appName: "Google Chrome", title: "GitHub", onVirtual: false),
            x: 0, y: 25, width: 1440, height: 875
        )
        let chromeMaxB = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 90002, pid: 1049, appName: "Google Chrome", title: "Gmail", onVirtual: false),
            x: 0, y: 25, width: 1440, height: 875
        )
        let chromeSecondPos = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 90003, pid: 1049, appName: "Google Chrome", title: "GitHub", onVirtual: false),
            x: 100, y: 80, width: 1000, height: 700
        )
        let otherAppSameBounds = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 95001, pid: 2050, appName: "Notes", title: "GitHub", onVirtual: false),
            x: 0, y: 25, width: 1440, height: 875
        )
        let duplicateID = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74239, pid: 72646, appName: "飞书", title: "飞书", onVirtual: false),
            x: 500, y: 500, width: 800, height: 600
        )

        let result = WindowFilter.deduplicate([
            feishuFront,
            feishuBackingSameTitle,
            untitledFront,
            titledBacking,
            chromeMaxA,
            chromeMaxB,
            chromeSecondPos,
            otherAppSameBounds,
            duplicateID,
        ])

        #expect(result.map(\.windowID) == [74239, 80002, 90001, 90002, 90003, 95001])
        #expect(result[1].title == "Workspace")
    }

    @Test("FrameStateClassifier.isWaitSettled exits immediately at t=0 when change already settled during RTT")
    func classifierWaitSettledImmediateAndStreaming() {
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 50)
        let movedGrid = makeGrid(fill: 50, edits: makeBlockEdits(start: 300, count: 80, value: 210))
        let baseline = makeFrame(seq: 1, ts: 1000, grid: baseGrid)

        // Change happened at t=1500ms; at t=2500ms it has already been stable for 1000ms >= 280ms.
        let alreadySettledWindow = [
            makeFrame(seq: 2, ts: 1500, grid: movedGrid),
            makeFrame(seq: 3, ts: 1700, grid: movedGrid),
            makeFrame(seq: 4, ts: 2500, grid: movedGrid),
        ]
        #expect(classifier.isWaitSettled(baseline: baseline, window: alreadySettledWindow, nowMs: 2500, settleHoldMs: 280))

        // Chunked stream updated 150ms ago (< 280ms): must NOT settle prematurely.
        let chunk2 = makeGrid(fill: 50, edits: makeBlockEdits(start: 300, count: 140, value: 210))
        let streamingWindow = [
            makeFrame(seq: 2, ts: 1500, grid: movedGrid),
            makeFrame(seq: 3, ts: 1750, grid: chunk2),
        ]
        #expect(!classifier.isWaitSettled(baseline: baseline, window: streamingWindow, nowMs: 1900, settleHoldMs: 280))
        #expect(classifier.isWaitSettled(baseline: baseline, window: streamingWindow, nowMs: 2050, settleHoldMs: 280))
        #expect(classifier.isActivelyMoving(baseline: baseline, window: streamingWindow, nowMs: 1850, recencyMs: 120))
        #expect(!classifier.isActivelyMoving(baseline: baseline, window: streamingWindow, nowMs: 2050, recencyMs: 120))

        // Single static click (1 transition then identical frames) must NOT trigger Dynamic Auto-Settle.
        let staticClickWindow = [
            makeFrame(seq: 2, ts: 1050, grid: movedGrid),
            makeFrame(seq: 3, ts: 1120, grid: movedGrid),
            makeFrame(seq: 4, ts: 1190, grid: movedGrid),
        ]
        #expect(!classifier.isActivelyMoving(baseline: baseline, window: staticClickWindow, nowMs: 1220, recencyMs: 120))

        // Flat window never triggers wait settle or active motion.
        let flatWindow = [
            makeFrame(seq: 2, ts: 1200, grid: baseGrid),
            makeFrame(seq: 3, ts: 1500, grid: baseGrid),
        ]
        #expect(!classifier.isWaitSettled(baseline: baseline, window: flatWindow, nowMs: 2000, settleHoldMs: 280))
        #expect(!classifier.isActivelyMoving(baseline: baseline, window: flatWindow, nowMs: 1550, recencyMs: 120))
    }

    @Test("ExecuteChunkParams decodes skip_settle flag with false default")
    func executeChunkParamsSkipSettleDecoding() throws {
        let defaultParams = try JSONDecoder().decode(
            ExecuteChunkParams.self,
            from: Data("{\"chunk_id\":1,\"actions\":[]}".utf8)
        )
        #expect(defaultParams.skipSettle == false)

        let streamParams = try JSONDecoder().decode(
            ExecuteChunkParams.self,
            from: Data("{\"chunk_id\":2,\"actions\":[],\"skip_settle\":true}".utf8)
        )
        #expect(streamParams.skipSettle == true)
    }

    @Test("AXSnapshotFormatter normalizes, deduplicates, truncates, sorts, and round-trips wire JSON")
    func axSnapshotFormatterAndWireRoundTrip() throws {
        let longLabel = String(repeating: "A", count: 55)
        let controls = [
            RawAXControl(role: "AXButton", label: "Save Changes", x: 900, y: 400),
            RawAXControl(role: "AXButton", label: "Duplicate Near Save", x: 901, y: 401),
            RawAXControl(role: "AXGroup", label: "Ignored Container", x: 100, y: 100),
            RawAXControl(role: "AXTextField", label: longLabel, value: "ops@trice.dev", x: 300, y: 120),
            RawAXControl(role: "AXCheckBox", label: "Notify", checked: true, x: 500, y: 122),
        ]
        let result = AXSnapshotFormatter.format(controls: controls, moreBelow: true, moreRight: false)
        #expect(result.items.count == 3)
        #expect(result.moreBelow == true)
        #expect(result.moreRight == false)
        // Sorted top-to-bottom, left-to-right: input (300,120), checkbox (500,122), button (900,400)
        #expect(result.items[0].line.hasPrefix("input \"\(String(repeating: "A", count: 40))…\" [val=\"ops@trice.dev\"] (300,120)"))
        #expect(result.items[1].line == "checkbox \"Notify\" [checked] (500,122)")
        #expect(result.items[2].line == "button \"Save Changes\" (900,400)")

        let encoded = try JSONEncoder().encode(result)
        let decoded = try JSONDecoder().decode(CaptureAXSnapshotResult.self, from: encoded)
        #expect(decoded == result)
    }

    @Test("WindowFilter.deduplicate collapses untitled same-PID toolbar/overlay strips contained inside main window")
    func windowFilterDeduplicateContainedHelperStrip() {
        let stripTop = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74900, pid: 72646, appName: "Feishu", title: "", onVirtual: false),
            x: 2560, y: 0, width: 2560, height: 149
        )
        let stripBottom = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74901, pid: 72646, appName: "Feishu", title: "", onVirtual: false),
            x: 2560, y: 1300, width: 2560, height: 140
        )
        let mainWin = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74239, pid: 72646, appName: "Feishu", title: "", onVirtual: false),
            x: 2560, y: 0, width: 2560, height: 1440
        )
        let titledChild = WindowFilter.Candidate(
            entry: WindowEntry(windowID: 74999, pid: 72646, appName: "Feishu", title: "Settings", onVirtual: false),
            x: 2800, y: 200, width: 600, height: 500
        )

        let deduped = WindowFilter.deduplicate([stripTop, stripBottom, mainWin, titledChild])
        #expect(deduped.count == 2)
        #expect(deduped[0].windowID == 74239)
        #expect(deduped[1].windowID == 74999)
    }

    @Test("WatchFrameEvent round-trips through WireCodec with exact JSON keys and 32 MiB frame limit")
    func watchFrameEventWireCodecRoundTrip() throws {
        #expect(WireCodec.maxFrameBytes == 32 * 1024 * 1024)
        let jpeg = Data([0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0xFF, 0xD9])
        let ev = WatchFrameEvent(
            seq: 77,
            width: 1920,
            height: 1080,
            status: FrameStatus.static.rawValue,
            diffRatio: 0.042
        )
        let evVal = try JSONValue.from(ev)
        guard case .object(let evObj) = evVal else {
            Issue.record("Expected JSON object for WatchFrameEvent")
            return
        }
        #expect(evObj["seq"] == .int(77))
        #expect(evObj["width"] == .int(1920))
        #expect(evObj["height"] == .int(1080))
        #expect(evObj["status"] == .string("STATIC"))
        #expect(evObj["diff_ratio"] == .double(0.042))

        let header = WireHeader(
            kind: "event",
            id: 0,
            method: "watch_event",
            params: evVal,
            result: evVal
        )
        let encoded = try WireCodec.encode(header: header, frames: [jpeg])
        let decoded = try WireCodec.decode(from: encoded)
        #expect(decoded.header.kind == "event")
        #expect(decoded.header.method == "watch_event")
        #expect(decoded.frames == [jpeg])
        let decodedEv = try #require(decoded.header.result).decode(WatchFrameEvent.self)
        #expect(decodedEv == ev)
    }

    @Test("FrameStateClassifier settles early after 2 consecutive stable frames (3 frames min)")
    func classifierTwoFrameEarlySettle() {
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 100)
        let changedGrid = makeGrid(fill: 180)
        let baseline = makeFrame(seq: 1, ts: 1000, grid: baseGrid)

        let oneStable = [
            makeFrame(seq: 2, ts: 1030, grid: changedGrid),
            makeFrame(seq: 3, ts: 1060, grid: changedGrid),
        ]
        #expect(!classifier.shouldSettleEarly(baseline: baseline, window: oneStable))

        let twoStable = [
            makeFrame(seq: 2, ts: 1030, grid: changedGrid),
            makeFrame(seq: 3, ts: 1060, grid: changedGrid),
            makeFrame(seq: 4, ts: 1090, grid: changedGrid),
        ]
        #expect(classifier.shouldSettleEarly(baseline: baseline, window: twoStable))
    }

    @Test("FrameStateClassifier classifies mid-window flicker reverting below activeThreshold as STATIC")
    func classifierStaticRevertOnFlicker() {
        let classifier = FrameStateClassifier()
        let baseGrid = makeGrid(fill: 200)
        let flickerGrid = makeGrid(fill: 200, edits: makeBlockEdits(start: 0, count: 6, value: 100))
        let baseline = makeFrame(seq: 1, ts: 1000, grid: baseGrid)
        let window = [
            makeFrame(seq: 2, ts: 1030, grid: flickerGrid),
            makeFrame(seq: 3, ts: 1060, grid: baseGrid),
            makeFrame(seq: 4, ts: 1090, grid: baseGrid),
            makeFrame(seq: 5, ts: 1120, grid: baseGrid),
        ]

        let result = classifier.classify(baseline: baseline, window: window)
        #expect(result.status == .static)
        #expect(result.selectedFrames.count == 1)
        #expect(result.selectedFrames[0].seq == 5)
        #expect(result.diffRatio == 0.0)
    }

    private func rectsIntersect(_ a: DisplayRect, _ b: DisplayRect) -> Bool {
        a.minX < b.maxX && a.maxX > b.minX && a.minY < b.maxY && a.maxY > b.minY
    }

    private func sharesEdgeWithAny(virtualRect: DisplayRect, physicalBounds: [DisplayRect]) -> Bool {
        for r in physicalBounds {
            if rectsIntersect(virtualRect, r) {
                return true
            }
            let touchX = virtualRect.minX == r.maxX || virtualRect.maxX == r.minX
            let overlapY = max(virtualRect.minY, r.minY) < min(virtualRect.maxY, r.maxY)
            if touchX && overlapY {
                return true
            }
            let touchY = virtualRect.minY == r.maxY || virtualRect.maxY == r.minY
            let overlapX = max(virtualRect.minX, r.minX) < min(virtualRect.maxX, r.maxX)
            if touchY && overlapX {
                return true
            }
        }
        return false
    }

    @Test("VirtualDisplayGeometry computes diagonal parking origin, edge sharing, and physical clamping")
    func virtualDisplayGeometryOperations() {
        #expect(VirtualDisplayGeometry.computeDiagonalParkingOrigin(physicalBounds: []) == (0, 0))

        let single = [DisplayRect(x: 0, y: 0, width: 1920, height: 1080)]
        let singleOrigin = VirtualDisplayGeometry.computeDiagonalParkingOrigin(physicalBounds: single)
        #expect(singleOrigin == (1920, 1080))
        let singleVirtual = DisplayRect(x: Double(singleOrigin.x), y: Double(singleOrigin.y), width: 1280, height: 800)
        #expect(!sharesEdgeWithAny(virtualRect: singleVirtual, physicalBounds: single))

        let adjacentRight = DisplayRect(x: 1920, y: 0, width: 1280, height: 800)
        #expect(sharesEdgeWithAny(virtualRect: adjacentRight, physicalBounds: single))
        let adjacentBottom = DisplayRect(x: 0, y: 1080, width: 1280, height: 800)
        #expect(sharesEdgeWithAny(virtualRect: adjacentBottom, physicalBounds: single))
        let overlapping = DisplayRect(x: 1800, y: 900, width: 1280, height: 800)
        #expect(sharesEdgeWithAny(virtualRect: overlapping, physicalBounds: single))

        let dual = [
            DisplayRect(x: 0, y: 0, width: 1920, height: 1080),
            DisplayRect(x: 1920, y: -200, width: 2560, height: 1440),
        ]
        let dualOrigin = VirtualDisplayGeometry.computeDiagonalParkingOrigin(physicalBounds: dual)
        #expect(dualOrigin == (4480, 1240))
        let dualVirtual = DisplayRect(x: Double(dualOrigin.x), y: Double(dualOrigin.y), width: 1280, height: 800)
        #expect(!sharesEdgeWithAny(virtualRect: dualVirtual, physicalBounds: dual))

        let inside = VirtualDisplayGeometry.clampToNearestPhysical(x: 500, y: 400, physicalBounds: dual)
        #expect(inside == (500, 400))

        let escaped = VirtualDisplayGeometry.clampToNearestPhysical(x: 4520, y: 1300, physicalBounds: dual)
        #expect(escaped == (4479, 1239))
        #expect(dual[1].contains(x: escaped.x, y: escaped.y))

        let belowFirst = VirtualDisplayGeometry.clampToNearestPhysical(x: 400, y: 1200, physicalBounds: dual)
        #expect(belowFirst == (400, 1079))
        #expect(dual[0].contains(x: belowFirst.x, y: belowFirst.y))

        #expect(VirtualDisplayGeometry.clampToNearestPhysical(x: 12, y: 34, physicalBounds: []) == (12, 34))
    }

    @Test("FrameStateClassifier matches all shared replay cases in bench/replay/classifier_cases.json")
    func sharedReplayClassifierCases() throws {
        struct ReplayPatch: Decodable {
            let start: Int
            let len: Int
            let value: UInt8
        }
        struct ReplayFrame: Decodable {
            let timestamp_ms: Int64
            let fill: UInt8
            let patches: [ReplayPatch]?
        }
        struct ReplayCase: Decodable {
            let name: String
            let baseline_fill: UInt8
            let frames: [ReplayFrame]
            let expected_status: String
            let expected_frame_count: Int
        }
        struct ReplaySuite: Decodable {
            let cases: [ReplayCase]
        }

        let repoRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
        let fixtureURL = repoRoot
            .appendingPathComponent("bench")
            .appendingPathComponent("replay")
            .appendingPathComponent("classifier_cases.json")

        let data = try Data(contentsOf: fixtureURL)
        let suite = try JSONDecoder().decode(ReplaySuite.self, from: data)
        #expect(!suite.cases.isEmpty)

        let classifier = FrameStateClassifier()
        for tc in suite.cases {
            let baseline = makeFrame(seq: 0, ts: 900, grid: makeGrid(fill: tc.baseline_fill))
            var window: [FrameRecord<UInt64>] = []
            window.reserveCapacity(tc.frames.count)
            for (idx, fs) in tc.frames.enumerated() {
                var grid = makeGrid(fill: fs.fill)
                for patch in fs.patches ?? [] {
                    let end = min(patch.start + patch.len, FrameStateClassifier.cellCount)
                    if patch.start < end {
                        for cellIdx in patch.start..<end {
                            grid[cellIdx] = patch.value
                        }
                    }
                }
                window.append(makeFrame(seq: UInt64(idx + 1), ts: fs.timestamp_ms, grid: grid))
            }
            let result = classifier.classify(baseline: baseline, window: window)
            #expect(result.status.rawValue == tc.expected_status, "Case \(tc.name) status mismatch")
            #expect(result.selectedFrames.count == tc.expected_frame_count, "Case \(tc.name) frame count mismatch")
        }
    }

    @Test("HumanInputPolicy suppresses synthetic/post-warp events and separates passive motion from focus actions")
    func humanInputPolicyForegroundAndCursorRestore() {
        #expect(HumanInputPolicy.isSyntheticSuppressed(depth: 1, nowMs: 1_000, suppressionUntilMs: 0))
        #expect(HumanInputPolicy.isSyntheticSuppressed(depth: 0, nowMs: 1_020, suppressionUntilMs: 1_045))
        #expect(!HumanInputPolicy.isSyntheticSuppressed(depth: 0, nowMs: 1_045, suppressionUntilMs: 1_045))
        #expect(!HumanInputPolicy.isSyntheticSuppressed(depth: 0, nowMs: 1_046, suppressionUntilMs: 1_045))
        #expect(!HumanInputPolicy.isSyntheticSuppressed(depth: 0, nowMs: 0, suppressionUntilMs: 0))

        let chunkStartMs: Int64 = 2_000

        #expect(HumanInputPolicy.shouldRestoreCursor(chunkStartMs: chunkStartMs, lastHumanEventMs: 1_950))
        #expect(HumanInputPolicy.shouldRestoreForeground(chunkStartMs: chunkStartMs, lastHumanFocusActionMs: 1_950))

        #expect(!HumanInputPolicy.shouldRestoreCursor(chunkStartMs: chunkStartMs, lastHumanEventMs: 2_010))
        #expect(HumanInputPolicy.shouldRestoreForeground(chunkStartMs: chunkStartMs, lastHumanFocusActionMs: 1_950))

        #expect(!HumanInputPolicy.shouldRestoreForeground(chunkStartMs: chunkStartMs, lastHumanFocusActionMs: 2_000))
        #expect(!HumanInputPolicy.shouldRestoreForeground(chunkStartMs: chunkStartMs, lastHumanFocusActionMs: 2_025))
    }
}
