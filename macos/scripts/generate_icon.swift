// [INPUT]: 依赖 macOS AppKit、CoreGraphics 与 Foundation 矢量绘图框架
// [OUTPUT]: 在指定输出目录生成全尺寸 AppIcon.iconset PNG 图标序列
// [POS]: macos/scripts 的纯代码程序化应用图标生成器，供 macos/build_app.sh 转换为 AppIcon.icns
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import AppKit
import CoreGraphics
import Foundation

guard CommandLine.arguments.count > 1 else {
    fputs("Usage: swift generate_icon.swift <output_iconset_dir>\n", stderr)
    exit(1)
}

let outDir = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
try FileManager.default.createDirectory(at: outDir, withIntermediateDirectories: true)

func renderIcon(size: Int) -> Data? {
    let s = CGFloat(size)
    guard let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: size,
        pixelsHigh: size,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else { return nil }

    NSGraphicsContext.saveGraphicsState()
    guard let ctx = NSGraphicsContext(bitmapImageRep: rep) else { return nil }
    NSGraphicsContext.current = ctx
    let cg = ctx.cgContext

    cg.clear(CGRect(x: 0, y: 0, width: s, height: s))

    // Nova obsidian squircle
    let inset = s * 0.08
    let rect = CGRect(x: inset, y: inset, width: s - inset * 2, height: s - inset * 2)
    let corner = rect.width * 0.225
    let bgPath = CGPath(roundedRect: rect, cornerWidth: corner, cornerHeight: corner, transform: nil)

    cg.saveGState()
    cg.setShadow(offset: CGSize(width: 0, height: -s * 0.02), blur: s * 0.04, color: NSColor.black.withAlphaComponent(0.35).cgColor)
    cg.addPath(bgPath)
    cg.setFillColor(NSColor(calibratedRed: 0.05, green: 0.05, blue: 0.07, alpha: 1.0).cgColor)
    cg.fillPath()
    cg.restoreGState()

    cg.saveGState()
    cg.addPath(bgPath)
    cg.clip()
    let colors = [
        NSColor(calibratedRed: 0.11, green: 0.11, blue: 0.14, alpha: 1.0).cgColor,
        NSColor(calibratedRed: 0.04, green: 0.04, blue: 0.05, alpha: 1.0).cgColor
    ] as CFArray
    if let grad = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(), colors: colors, locations: [0, 1]) {
        cg.drawLinearGradient(grad, start: CGPoint(x: s / 2, y: s - inset), end: CGPoint(x: s / 2, y: inset), options: [])
    }

    // Ensemble triad connection edges (Lead -> 2 Peer Debaters -> Converged Decision)
    let topPt = CGPoint(x: s * 0.50, y: s * 0.69)
    let leftPt = CGPoint(x: s * 0.31, y: s * 0.38)
    let rightPt = CGPoint(x: s * 0.69, y: s * 0.38)
    let centerPt = CGPoint(x: s * 0.50, y: s * 0.49)

    cg.setStrokeColor(NSColor.white.withAlphaComponent(0.24).cgColor)
    cg.setLineWidth(max(1.2, s * 0.028))
    cg.setLineCap(.round)
    for (a, b) in [(topPt, leftPt), (topPt, rightPt), (leftPt, rightPt), (topPt, centerPt), (leftPt, centerPt), (rightPt, centerPt)] {
        cg.move(to: a)
        cg.addLine(to: b)
    }
    cg.strokePath()

    // Draw nodes: Top (White Lead), Left (Blue Advocate A), Right (Purple Advocate B), Center (Emerald Decision)
    func drawNode(_ pt: CGPoint, radius: CGFloat, color: NSColor) {
        let r = CGRect(x: pt.x - radius, y: pt.y - radius, width: radius * 2, height: radius * 2)
        cg.setFillColor(color.cgColor)
        cg.fillEllipse(in: r)
    }

    drawNode(topPt, radius: s * 0.072, color: NSColor(calibratedRed: 0.98, green: 0.98, blue: 0.99, alpha: 1.0))
    drawNode(leftPt, radius: s * 0.066, color: NSColor(calibratedRed: 0.38, green: 0.65, blue: 0.98, alpha: 1.0))
    drawNode(rightPt, radius: s * 0.066, color: NSColor(calibratedRed: 0.75, green: 0.52, blue: 0.99, alpha: 1.0))
    drawNode(centerPt, radius: s * 0.082, color: NSColor(calibratedRed: 0.20, green: 0.83, blue: 0.60, alpha: 1.0))

    // Crisp Nova inner border
    cg.addPath(bgPath)
    cg.setStrokeColor(NSColor.white.withAlphaComponent(0.14).cgColor)
    cg.setLineWidth(max(1.0, s * 0.014))
    cg.strokePath()
    cg.restoreGState()

    NSGraphicsContext.restoreGraphicsState()
    return rep.representation(using: .png, properties: [:])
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
    ("icon_512x512@2x.png", 1024)
]

for (name, px) in specs {
    if let data = renderIcon(size: px) {
        try data.write(to: outDir.appendingPathComponent(name))
    }
}
print("Generated iconset at \(outDir.path)")
