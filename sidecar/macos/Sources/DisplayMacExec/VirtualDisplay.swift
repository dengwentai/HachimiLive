import ApplicationServices
import CoreGraphics
import DisplayMacCore
import Foundation
import ObjectiveC.runtime

public struct DisplayInfo: Sendable, Equatable {
    public let displayID: CGDirectDisplayID
    public let width: Int
    public let height: Int
    public let isVirtual: Bool
    public let axTrusted: Bool
    public let screenCaptureGranted: Bool
}

public final class VirtualDisplayManager: @unchecked Sendable {
    private let lock = NSLock()
    private var displayObject: AnyObject?
    private var currentInfo: DisplayInfo?

    public init() {}

    deinit {
        teardown()
    }

    public static func hasScreenCaptureAccess() -> Bool {
        CGPreflightScreenCaptureAccess()
    }

    @discardableResult
    public static func requestScreenCaptureAccess() -> Bool {
        CGRequestScreenCaptureAccess()
    }

    @discardableResult
    public static func requestAccessibilityAccess() -> Bool {
        let options = ["AXTrustedCheckOptionPrompt": true] as CFDictionary
        return AXIsProcessTrustedWithOptions(options)
    }

    public var activeDisplayID: CGDirectDisplayID {
        lock.withLock { currentInfo?.displayID ?? CGMainDisplayID() }
    }

    public var isVirtualActive: Bool {
        lock.withLock { currentInfo?.isVirtual ?? false }
    }

    public var activeInfo: DisplayInfo? {
        lock.withLock { currentInfo }
    }

    public func initialize(width: Int, height: Int) -> DisplayInfo {
        let targetW = max(320, width)
        let targetH = max(240, height)
        let axTrusted = AXIsProcessTrusted()

        if !Self.hasScreenCaptureAccess() {
            Self.requestScreenCaptureAccess()
            teardown()
            return DisplayInfo(
                displayID: 0,
                width: targetW,
                height: targetH,
                isVirtual: false,
                axTrusted: axTrusted,
                screenCaptureGranted: false
            )
        }

        if let existing = lock.withLock({ currentInfo }),
           existing.width == targetW,
           existing.height == targetH,
           existing.isVirtual {
            return DisplayInfo(
                displayID: existing.displayID,
                width: existing.width,
                height: existing.height,
                isVirtual: true,
                axTrusted: axTrusted,
                screenCaptureGranted: true
            )
        }

        teardown()

        if let (obj, displayID) = createVirtualDisplay(width: UInt32(targetW), height: UInt32(targetH)) {
            waitForDisplayBounds(displayID)
            parkDisplayDiagonally(displayID)
            let info = DisplayInfo(
                displayID: displayID,
                width: targetW,
                height: targetH,
                isVirtual: true,
                axTrusted: axTrusted,
                screenCaptureGranted: true
            )
            lock.withLock {
                self.displayObject = obj
                self.currentInfo = info
            }
            return info
        }

        let mainID = CGMainDisplayID()
        let bounds = CGDisplayBounds(mainID)
        let fallbackW = bounds.width > 0 ? Int(bounds.width) : targetW
        let fallbackH = bounds.height > 0 ? Int(bounds.height) : targetH
        let info = DisplayInfo(
            displayID: mainID,
            width: fallbackW,
            height: fallbackH,
            isVirtual: false,
            axTrusted: axTrusted,
            screenCaptureGranted: true
        )
        lock.withLock {
            self.displayObject = nil
            self.currentInfo = info
        }
        return info
    }

    public func teardown() {
        let oldObj: AnyObject? = lock.withLock {
            let prev = self.displayObject
            self.displayObject = nil
            self.currentInfo = nil
            return prev
        }
        _ = oldObj
    }

    private func createVirtualDisplay(width: UInt32, height: UInt32) -> (AnyObject, CGDirectDisplayID)? {
        guard let descriptorCls = NSClassFromString("CGVirtualDisplayDescriptor") as? NSObject.Type,
              let displayCls: AnyClass = NSClassFromString("CGVirtualDisplay"),
              let modeCls: AnyClass = NSClassFromString("CGVirtualDisplayMode"),
              let settingsCls = NSClassFromString("CGVirtualDisplaySettings") as? NSObject.Type else {
            return nil
        }

        let descriptor = descriptorCls.init()
        setObjectProperty(descriptor, selector: "setQueue:", value: DispatchQueue.main)
        setObjectProperty(descriptor, selector: "setName:", value: "Hachimi Virtual Display" as NSString)
        setUInt32Property(descriptor, selector: "setMaxPixelsWide:", value: width)
        setUInt32Property(descriptor, selector: "setMaxPixelsHigh:", value: height)
        setSizeProperty(
            descriptor,
            selector: "setSizeInMillimeters:",
            value: CGSize(width: Double(width) * 0.25, height: Double(height) * 0.25)
        )
        setUInt32Property(descriptor, selector: "setProductID:", value: 0x5452)
        setUInt32Property(descriptor, selector: "setVendorID:", value: 0x5452)
        setUInt32Property(descriptor, selector: "setSerialNum:", value: 0x0001)
        setPointProperty(descriptor, selector: "setRedPrimary:", value: CGPoint(x: 0.64, y: 0.33))
        setPointProperty(descriptor, selector: "setGreenPrimary:", value: CGPoint(x: 0.30, y: 0.60))
        setPointProperty(descriptor, selector: "setBluePrimary:", value: CGPoint(x: 0.15, y: 0.06))
        setPointProperty(descriptor, selector: "setWhitePoint:", value: CGPoint(x: 0.3127, y: 0.3290))

        guard let mode = allocInitMode(modeCls, width: width, height: height, refreshRate: 60.0) else {
            return nil
        }

        let settings = settingsCls.init()
        setUInt32Property(settings, selector: "setHiDPI:", value: 0)
        setObjectProperty(settings, selector: "setModes:", value: [mode] as NSArray)

        guard let display = allocInitDisplay(displayCls, descriptor: descriptor) else {
            return nil
        }

        guard callApplySettings(display, settings: settings) else {
            return nil
        }

        let displayID = callDisplayID(display)
        guard displayID != 0 else {
            return nil
        }
        return (display, displayID)
    }

    private func waitForDisplayBounds(_ displayID: CGDirectDisplayID) {
        for _ in 0..<15 {
            let bounds = CGDisplayBounds(displayID)
            if bounds.width > 0 && bounds.height > 0 {
                return
            }
            Thread.sleep(forTimeInterval: 0.02)
        }
    }

    public static func physicalDisplayRects(excluding displayID: CGDirectDisplayID) -> [DisplayRect] {
        var displayCount: UInt32 = 0
        guard CGGetActiveDisplayList(0, nil, &displayCount) == .success, displayCount > 0 else {
            return []
        }
        var displays = [CGDirectDisplayID](repeating: 0, count: Int(displayCount))
        guard CGGetActiveDisplayList(displayCount, &displays, &displayCount) == .success else {
            return []
        }
        var rects: [DisplayRect] = []
        rects.reserveCapacity(Int(displayCount))
        for otherID in displays where otherID != displayID {
            let b = CGDisplayBounds(otherID)
            if !b.isEmpty {
                rects.append(DisplayRect(
                    x: Double(b.origin.x),
                    y: Double(b.origin.y),
                    width: Double(b.size.width),
                    height: Double(b.size.height)
                ))
            }
        }
        return rects
    }

    private func parkDisplayDiagonally(_ displayID: CGDirectDisplayID) {
        let physicalBounds = Self.physicalDisplayRects(excluding: displayID)
        guard !physicalBounds.isEmpty else { return }

        let (parkX, parkY) = VirtualDisplayGeometry.computeDiagonalParkingOrigin(physicalBounds: physicalBounds)
        var config: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&config) == .success, let cfg = config else {
            return
        }
        if CGConfigureDisplayOrigin(cfg, displayID, parkX, parkY) == .success {
            if CGCompleteDisplayConfiguration(cfg, .forSession) == .success {
                waitForDisplayOrigin(displayID, expectedX: Double(parkX), expectedY: Double(parkY))
            }
        } else {
            CGCancelDisplayConfiguration(cfg)
        }
    }

    private func waitForDisplayOrigin(_ displayID: CGDirectDisplayID, expectedX: Double, expectedY: Double) {
        for _ in 0..<10 {
            let bounds = CGDisplayBounds(displayID)
            if abs(Double(bounds.origin.x) - expectedX) <= 1.0 && abs(Double(bounds.origin.y) - expectedY) <= 1.0 {
                return
            }
            Thread.sleep(forTimeInterval: 0.02)
        }
    }

    private func callAlloc(_ cls: AnyClass) -> Unmanaged<AnyObject>? {
        let sel = NSSelectorFromString("alloc")
        guard let method = class_getClassMethod(cls, sel) else { return nil }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        let clsPtr = Unmanaged.passUnretained(cls as AnyObject).toOpaque()
        return fn(clsPtr, sel)
    }

    private func allocInitMode(
        _ modeCls: AnyClass,
        width: UInt32,
        height: UInt32,
        refreshRate: Double
    ) -> AnyObject? {
        guard let allocated = callAlloc(modeCls) else { return nil }
        let sel = NSSelectorFromString("initWithWidth:height:refreshRate:")
        guard let method = class_getInstanceMethod(modeCls, sel) else {
            allocated.release()
            return nil
        }
        typealias Fn = @convention(c) (
            UnsafeMutableRawPointer,
            Selector,
            UInt32,
            UInt32,
            Double
        ) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        return fn(allocated.toOpaque(), sel, width, height, refreshRate)?.takeRetainedValue()
    }

    private func allocInitDisplay(_ displayCls: AnyClass, descriptor: AnyObject) -> AnyObject? {
        guard let allocated = callAlloc(displayCls) else { return nil }
        let sel = NSSelectorFromString("initWithDescriptor:")
        guard let method = class_getInstanceMethod(displayCls, sel) else {
            allocated.release()
            return nil
        }
        typealias Fn = @convention(c) (
            UnsafeMutableRawPointer,
            Selector,
            UnsafeMutableRawPointer
        ) -> Unmanaged<AnyObject>?
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        let descPtr = Unmanaged.passUnretained(descriptor).toOpaque()
        return fn(allocated.toOpaque(), sel, descPtr)?.takeRetainedValue()
    }

    private func callApplySettings(_ display: AnyObject, settings: AnyObject) -> Bool {
        let sel = NSSelectorFromString("applySettings:")
        guard let cls = object_getClass(display),
              let method = class_getInstanceMethod(cls, sel) else {
            return false
        }
        typealias Fn = @convention(c) (
            UnsafeMutableRawPointer,
            Selector,
            UnsafeMutableRawPointer
        ) -> ObjCBool
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        let dispPtr = Unmanaged.passUnretained(display).toOpaque()
        let setPtr = Unmanaged.passUnretained(settings).toOpaque()
        return fn(dispPtr, sel, setPtr).boolValue
    }

    private func callDisplayID(_ display: AnyObject) -> CGDirectDisplayID {
        let sel = NSSelectorFromString("displayID")
        guard let cls = object_getClass(display),
              let method = class_getInstanceMethod(cls, sel) else {
            return 0
        }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector) -> CGDirectDisplayID
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        return fn(Unmanaged.passUnretained(display).toOpaque(), sel)
    }

    private func setObjectProperty(_ obj: AnyObject, selector name: String, value: AnyObject) {
        let sel = NSSelectorFromString(name)
        guard let cls = object_getClass(obj),
              let method = class_getInstanceMethod(cls, sel) else {
            return
        }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector, UnsafeMutableRawPointer) -> Void
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        fn(Unmanaged.passUnretained(obj).toOpaque(), sel, Unmanaged.passUnretained(value).toOpaque())
    }

    private func setUInt32Property(_ obj: AnyObject, selector name: String, value: UInt32) {
        let sel = NSSelectorFromString(name)
        guard let cls = object_getClass(obj),
              let method = class_getInstanceMethod(cls, sel) else {
            return
        }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector, UInt32) -> Void
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        fn(Unmanaged.passUnretained(obj).toOpaque(), sel, value)
    }

    private func setSizeProperty(_ obj: AnyObject, selector name: String, value: CGSize) {
        let sel = NSSelectorFromString(name)
        guard let cls = object_getClass(obj),
              let method = class_getInstanceMethod(cls, sel) else {
            return
        }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector, CGSize) -> Void
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        fn(Unmanaged.passUnretained(obj).toOpaque(), sel, value)
    }

    private func setPointProperty(_ obj: AnyObject, selector name: String, value: CGPoint) {
        let sel = NSSelectorFromString(name)
        guard let cls = object_getClass(obj),
              let method = class_getInstanceMethod(cls, sel) else {
            return
        }
        typealias Fn = @convention(c) (UnsafeMutableRawPointer, Selector, CGPoint) -> Void
        let fn = unsafeBitCast(method_getImplementation(method), to: Fn.self)
        fn(Unmanaged.passUnretained(obj).toOpaque(), sel, value)
    }
}
