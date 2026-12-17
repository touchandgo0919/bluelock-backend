// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "BlueLockMacHelper",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "BlueLockMacHelper", targets: ["BlueLockMacHelper"])
    ],
    targets: [
        .executableTarget(
            name: "BlueLockMacHelper",
            path: "Sources/BlueLockMacHelper",
            linkerSettings: [
                .linkedFramework("CoreBluetooth"),
                .linkedFramework("IOBluetooth"),
                .linkedFramework("AppKit"),
                .linkedFramework("SwiftUI"),
                .linkedFramework("Combine"),
                .linkedFramework("Foundation")
            ]
        )
    ]
)
