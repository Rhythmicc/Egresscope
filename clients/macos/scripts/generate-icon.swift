#!/usr/bin/env swift
import AppKit
import CoreGraphics
import Foundation
import ImageIO

guard CommandLine.arguments.count >= 3 else {
    fputs("Usage: generate-icon.swift <input.png> <output.icns> [output-appicon-256.png]\n", stderr)
    exit(2)
}

let inputURL = URL(fileURLWithPath: CommandLine.arguments[1])
let outputICNS = URL(fileURLWithPath: CommandLine.arguments[2])
let outputPreviewPNG: URL? = CommandLine.arguments.count >= 4
    ? URL(fileURLWithPath: CommandLine.arguments[3])
    : nil

guard let src = CGImageSourceCreateWithURL(inputURL as CFURL, nil),
      let sourceImage = CGImageSourceCreateImageAtIndex(src, 0, nil) else {
    fputs("Failed to load source icon image at \(inputURL.path)\n", stderr)
    exit(1)
}

let tmpDir = FileManager.default.temporaryDirectory
    .appendingPathComponent("egresscope-icon-\(UUID().uuidString)")
let iconsetDir = tmpDir.appendingPathComponent("Egresscope.iconset")

try FileManager.default.createDirectory(at: iconsetDir, withIntermediateDirectories: true)
defer { try? FileManager.default.removeItem(at: tmpDir) }

func aspectFillRect(for image: CGImage, in target: CGRect) -> CGRect {
    let imgW = CGFloat(image.width)
    let imgH = CGFloat(image.height)
    let scale = max(target.width / imgW, target.height / imgH)
    let drawW = imgW * scale
    let drawH = imgH * scale
    return CGRect(
        x: target.midX - drawW * 0.5,
        y: target.midY - drawH * 0.5,
        width: drawW,
        height: drawH
    )
}

func writePNG(_ cgImage: CGImage, pixelSize: Int, to url: URL) throws {
    let bitmap = NSBitmapImageRep(cgImage: cgImage)
    bitmap.size = NSSize(width: pixelSize, height: pixelSize)
    guard let pngData = bitmap.representation(using: .png, properties: [:]) else {
        throw NSError(domain: "IconGen", code: 3, userInfo: [NSLocalizedDescriptionKey: "Failed to encode PNG"])
    }
    try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
    try pngData.write(to: url)
}

func renderSquircleIcon(pixelSize: Int, to url: URL) throws {
    let s = CGFloat(pixelSize)
    guard let colorSpace = CGColorSpace(name: CGColorSpace.sRGB),
          let ctx = CGContext(
            data: nil,
            width: pixelSize,
            height: pixelSize,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: colorSpace,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
          ) else {
        throw NSError(domain: "IconGen", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to create bitmap context"])
    }

    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)
    ctx.interpolationQuality = .high

    // Apple macOS HIG icon safe inset & continuous rounded squircle geometry
    let pad = s * 0.085
    let box = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let cornerRadius = box.width * 0.225
    let squircle = CGPath(roundedRect: box, cornerWidth: cornerRadius, cornerHeight: cornerRadius, transform: nil)

    // Outer ambient shadow on larger sizes
    ctx.saveGState()
    if pixelSize >= 64 {
        ctx.setShadow(
            offset: CGSize(width: 0, height: -s * 0.016),
            blur: s * 0.032,
            color: CGColor(red: 0, green: 0, blue: 0, alpha: 0.30)
        )
    }
    ctx.addPath(squircle)
    ctx.setFillColor(CGColor(red: 0.05, green: 0.06, blue: 0.075, alpha: 1.0))
    ctx.fillPath()
    ctx.restoreGState()

    // Clip to squircle and draw source artwork aspect-fill
    ctx.saveGState()
    ctx.addPath(squircle)
    ctx.clip()

    ctx.draw(sourceImage, in: aspectFillRect(for: sourceImage, in: box))

    // Crisp neutral architectural inner hairline rim
    ctx.addPath(squircle)
    ctx.setStrokeColor(CGColor(red: 1.0, green: 1.0, blue: 1.0, alpha: 0.14))
    ctx.setLineWidth(max(1.0, s * 0.010))
    ctx.strokePath()

    ctx.restoreGState()

    guard let cgImage = ctx.makeImage() else {
        throw NSError(domain: "IconGen", code: 2, userInfo: [NSLocalizedDescriptionKey: "Failed to build CGImage"])
    }
    try writePNG(cgImage, pixelSize: pixelSize, to: url)
}

func renderFullBleedIcon(pixelSize: Int, to url: URL) throws {
    let s = CGFloat(pixelSize)
    guard let colorSpace = CGColorSpace(name: CGColorSpace.sRGB),
          let ctx = CGContext(
            data: nil,
            width: pixelSize,
            height: pixelSize,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: colorSpace,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
          ) else {
        throw NSError(domain: "IconGen", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to create bitmap context"])
    }

    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)
    ctx.interpolationQuality = .high

    let fullRect = CGRect(x: 0, y: 0, width: s, height: s)
    ctx.draw(sourceImage, in: aspectFillRect(for: sourceImage, in: fullRect))

    guard let cgImage = ctx.makeImage() else {
        throw NSError(domain: "IconGen", code: 2, userInfo: [NSLocalizedDescriptionKey: "Failed to build CGImage"])
    }
    try writePNG(cgImage, pixelSize: pixelSize, to: url)
}

let specs: [(String, Int)] = [
    ("icon_16x16.png", 16),
    ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32),
    ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128),
    ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256),
    ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512),
    ("icon_512x512@2x.png", 1024),
]

for (filename, size) in specs {
    try renderSquircleIcon(pixelSize: size, to: iconsetDir.appendingPathComponent(filename))
}

try FileManager.default.createDirectory(at: outputICNS.deletingLastPathComponent(), withIntermediateDirectories: true)

let iconutil = Process()
iconutil.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
iconutil.arguments = ["-c", "icns", iconsetDir.path, "-o", outputICNS.path]
try iconutil.run()
iconutil.waitUntilExit()
if iconutil.terminationStatus != 0 {
    throw NSError(domain: "IconGen", code: Int(iconutil.terminationStatus), userInfo: [NSLocalizedDescriptionKey: "iconutil failed"])
}

if let outputPreviewPNG {
    try renderFullBleedIcon(pixelSize: 256, to: outputPreviewPNG)
    print("Generated AppIcon PNG: \(outputPreviewPNG.path)")
}

print("Generated AppIcon: \(outputICNS.path)")
