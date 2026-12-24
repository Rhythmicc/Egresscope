// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "EgresscopeApp",
    platforms: [
        .macOS(.v14)
    ],
    products: [
        .executable(name: "EgresscopeApp", targets: ["EgresscopeApp"])
    ],
    targets: [
        .executableTarget(
            name: "EgresscopeApp",
            path: "Sources/EgresscopeApp"
        ),
        .testTarget(
            name: "EgresscopeAppTests",
            dependencies: ["EgresscopeApp"],
            path: "Tests/EgresscopeAppTests"
        )
    ]
)
