// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "HachimiDisplayMac",
    platforms: [.macOS(.v15)],
    products: [
        .library(name: "DisplayMacCore", targets: ["DisplayMacCore"]),
        .executable(name: "hachimi-display-mac", targets: ["DisplayMacExec"]),
    ],
    targets: [
        .target(
            name: "DisplayMacCore",
            path: "Sources/DisplayMacCore"
        ),
        .executableTarget(
            name: "DisplayMacExec",
            dependencies: ["DisplayMacCore"],
            path: "Sources/DisplayMacExec",
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("ScreenCaptureKit"),
                .linkedFramework("ApplicationServices"),
                .linkedFramework("ImageIO"),
                .linkedFramework("UniformTypeIdentifiers"),
                .linkedFramework("CoreMedia"),
                .linkedFramework("CoreVideo"),
            ]
        ),
        .testTarget(
            name: "DisplayMacCoreTests",
            dependencies: ["DisplayMacCore"],
            path: "Tests/DisplayMacCoreTests"
        ),
    ]
)
