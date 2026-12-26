// [INPUT]: 依赖 macOS AppKit、WebKit（WKWebView）、Foundation 及包内嵌的 Contents/MacOS/ensemble 二进制
// [OUTPUT]: 编译为 AgentEnsemble 原生桌面宿主进程，自动拉起本地守护进程并托管 http://127.0.0.1:7337 窗口与原生菜单栏（含外链系统浏览器跳转、守护进程恢复自动重载、Slim 探活与视图缩放持久化）
// [POS]: macos/Sources 的原生桌面壳入口，连接 macOS 窗口生命周期、暗色标题栏、缩放快捷键与本地 Web 控制平面
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import AppKit
import Foundation
import WebKit

private let daemonAddr = "127.0.0.1:7337"
private let daemonOrigin = "http://\(daemonAddr)"
private let daemonProbeURL = "\(daemonOrigin)/api/overview?slim=1"
private let zoomDefaultsKey = "ensemble.pageZoom"

struct OverviewProbe: Decodable {
    struct Stats: Decodable {
        let running_runs: Int?
        let pending_approvals: Int?
    }
    let stats: Stats?
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, WKScriptMessageHandler, WKUIDelegate, WKNavigationDelegate {
    private var window: NSWindow!
    private var webView: WKWebView!
    private var statusItem: NSStatusItem!
    private var statusLabelItem: NSMenuItem!
    private var pollTimer: Timer?
    private var childDaemon: Process?
    private var loadedDashboard = false
    private var daemonWasOffline = false
    private var zoomLevel: CGFloat = 1.0

    func applicationDidFinishLaunching(_ notification: Notification) {
        setupMainMenu()
        setupStatusBar()
        setupMainWindow()
        ensureDaemonAndLoad()

        pollTimer = Timer.scheduledTimer(withTimeInterval: 5.0, repeats: true) { [weak self] _ in
            self?.pollStatus()
        }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        showMainWindow()
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        pollTimer?.invalidate()
        if let proc = childDaemon, proc.isRunning {
            proc.terminate()
        }
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        // Keep app alive in Dock & Menu Bar when closing main window
        sender.orderOut(nil)
        return false
    }

    // MARK: - Window & WKWebView

    private func setupMainWindow() {
        let contentConfig = WKWebViewConfiguration()
        let controller = WKUserContentController()

        let macBridgeJS = """
        window.__ENSEMBLE_MACOS__ = true;
        document.documentElement.dataset.macos = "true";
        window.addEventListener("mousedown", function(e) {
          if (e.button !== 0) return;
          var bar = e.target && e.target.closest && e.target.closest(".nova-titlebar");
          if (!bar) return;
          var interactive = e.target.closest("button, a, input, select, textarea, [role='button']");
          if (interactive) return;
          if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.windowDrag) {
            window.webkit.messageHandlers.windowDrag.postMessage({});
          }
        }, true);
        """
        controller.addUserScript(
            WKUserScript(source: macBridgeJS, injectionTime: .atDocumentStart, forMainFrameOnly: true)
        )
        controller.add(self, name: "windowDrag")
        contentConfig.userContentController = controller

        let rect = NSRect(x: 0, y: 0, width: 1380, height: 860)
        webView = WKWebView(frame: rect, configuration: contentConfig)
        webView.autoresizingMask = [.width, .height]
        webView.customUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) AgentEnsembleMac/1.0"
        webView.uiDelegate = self
        webView.navigationDelegate = self
        let savedZoom = UserDefaults.standard.double(forKey: zoomDefaultsKey)
        zoomLevel = savedZoom > 0 ? min(2.5, max(0.5, CGFloat(savedZoom))) : 1.0
        webView.pageZoom = zoomLevel
        webView.setValue(false, forKey: "drawsBackground")

        let style: NSWindow.StyleMask = [
            .titled,
            .closable,
            .miniaturizable,
            .resizable,
            .fullSizeContentView
        ]
        window = NSWindow(
            contentRect: rect,
            styleMask: style,
            backing: .buffered,
            defer: false
        )
        window.title = "Agent Ensemble"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.isMovableByWindowBackground = false
        window.backgroundColor = NSColor(calibratedRed: 0.035, green: 0.035, blue: 0.043, alpha: 1.0)
        window.minSize = NSSize(width: 960, height: 620)
        window.delegate = self
        window.contentView = webView
        if !window.setFrameUsingName("AgentEnsembleMainWindow") {
            window.center()
        }
        window.setFrameAutosaveName("AgentEnsembleMainWindow")
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)

        loadBootSplash("正在连接本地 Agent Ensemble 守护服务...")
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        if message.name == "windowDrag", let event = NSApp.currentEvent {
            window.performDrag(with: event)
        }
    }

    // Native macOS file picker bridge for `<input type="file">` inside WKWebView
    func webView(
        _ webView: WKWebView,
        runOpenPanelWith parameters: WKOpenPanelParameters,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping ([URL]?) -> Void
    ) {
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.resolvesAliases = true
        panel.beginSheetModal(for: window) { response in
            if response == .OK {
                completionHandler(panel.urls)
            } else {
                completionHandler(nil)
            }
        }
    }

    // MARK: - External Links & Attachment Windows

    private func isDaemonURL(_ url: URL) -> Bool {
        guard let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https" else {
            return false
        }
        let host = url.host?.lowercased() ?? ""
        let port = url.port ?? (scheme == "https" ? 443 : 80)
        return (host == "127.0.0.1" || host == "localhost") && port == 7337
    }

    private func openInDefaultBrowser(_ url: URL) {
        let scheme = url.scheme?.lowercased() ?? ""
        guard scheme == "http" || scheme == "https" || scheme == "mailto" || scheme == "tel" else {
            return
        }
        _ = NSWorkspace.shared.open(url)
    }

    // Handle `target="_blank"` links (attachments, external references) instead of dropping them
    func webView(
        _ webView: WKWebView,
        createWebViewWith configuration: WKWebViewConfiguration,
        for navigationAction: WKNavigationAction,
        windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = navigationAction.request.url {
            openInDefaultBrowser(url)
        }
        return nil
    }

    // Keep internal daemon navigation in-app; bounce external http(s) links to system browser
    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = navigationAction.request.url else {
            decisionHandler(.allow)
            return
        }
        if isDaemonURL(url) {
            decisionHandler(.allow)
            return
        }
        let scheme = url.scheme?.lowercased() ?? ""
        if scheme == "http" || scheme == "https" || scheme == "mailto" || scheme == "tel" {
            openInDefaultBrowser(url)
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.allow)
    }

    private func loadBootSplash(_ text: String) {
        let html = """
        <!doctype html>
        <html>
        <head><meta charset="utf-8"><style>
          html, body {
            margin: 0; height: 100%; background: #09090b; color: #b4b4bd;
            font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", sans-serif;
            display: grid; place-items: center; user-select: none;
          }
          .card {
            border: 1px solid #202026; background: #0e0e11; border-radius: 8px;
            padding: 20px 26px; text-align: center;
          }
          .title { color: #fafafa; font-size: 13.5px; font-weight: 600; margin-bottom: 6px; }
          .sub { color: #8b8b96; font-size: 12px; font-family: "SF Mono", monospace; }
        </style></head>
        <body>
          <div class="card">
            <div class="title">Agent Ensemble</div>
            <div class="sub">\(text)</div>
          </div>
        </body>
        </html>
        """
        webView.loadHTMLString(html, baseURL: nil)
    }

    // MARK: - Daemon Probe & Auto-Start

    private func resolveEnsembleBinary() -> String? {
        let bundled = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/ensemble").path
        let homeBin = (NSHomeDirectory() as NSString).appendingPathComponent(".local/bin/ensemble")
        for candidate in [homeBin, bundled, "/usr/local/bin/ensemble"] {
            if FileManager.default.isExecutableFile(atPath: candidate) {
                return candidate
            }
        }
        return nil
    }

    private func probeOverview(completion: @escaping (OverviewProbe?) -> Void) {
        guard let url = URL(string: daemonProbeURL) else {
            completion(nil)
            return
        }
        var req = URLRequest(url: url)
        req.timeoutInterval = 1.5
        URLSession.shared.dataTask(with: req) { data, resp, _ in
            guard let http = resp as? HTTPURLResponse, http.statusCode == 200, let data = data else {
                completion(nil)
                return
            }
            let decoded = try? JSONDecoder().decode(OverviewProbe.self, from: data)
            completion(decoded ?? OverviewProbe(stats: nil))
        }.resume()
    }

    private func ensureDaemonAndLoad() {
        probeOverview { [weak self] probe in
            DispatchQueue.main.async {
                guard let self = self else { return }
                if probe != nil {
                    self.openDashboardURL()
                    self.updateStatusBadge(probe)
                    return
                }
                self.startLocalDaemon()
            }
        }
    }

    private func startLocalDaemon() {
        guard let bin = resolveEnsembleBinary() else {
            loadBootSplash("未找到 ensemble 可执行文件 (请先运行 make install 或 make app)")
            return
        }
        loadBootSplash("正在拉起本地常驻后台服务 (\(daemonAddr))...")

        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            // First try launchd service install/start; fallback to direct child daemon
            let svc = Process()
            svc.executableURL = URL(fileURLWithPath: bin)
            svc.arguments = ["service", "install", "--addr", daemonAddr, "--runner", "peer"]
            var env = ProcessInfo.processInfo.environment
            let extraPath = "\((NSHomeDirectory() as NSString).appendingPathComponent(".local/bin")):/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
            env["PATH"] = extraPath + ":" + (env["PATH"] ?? "")
            svc.environment = env
            try? svc.run()
            svc.waitUntilExit()

            if svc.terminationStatus != 0 {
                let proc = Process()
                proc.executableURL = URL(fileURLWithPath: bin)
                proc.arguments = ["daemon", "--addr", daemonAddr, "--runner", "peer"]
                proc.environment = env
                try? proc.run()
                DispatchQueue.main.async {
                    self?.childDaemon = proc
                }
            }

            self?.waitForDaemonReady(attemptsLeft: 18)
        }
    }

    private func waitForDaemonReady(attemptsLeft: Int) {
        probeOverview { [weak self] probe in
            DispatchQueue.main.async {
                guard let self = self else { return }
                if probe != nil {
                    self.openDashboardURL()
                    self.updateStatusBadge(probe)
                } else if attemptsLeft > 0 {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) {
                        self.waitForDaemonReady(attemptsLeft: attemptsLeft - 1)
                    }
                } else {
                    self.loadBootSplash("无法连接 \(daemonOrigin)，请检查 ~/.ensemble/logs/daemon.err.log")
                }
            }
        }
    }

    private func openDashboardURL() {
        guard let url = URL(string: daemonOrigin) else { return }
        loadedDashboard = true
        let req = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 10)
        webView.load(req)
    }

    private func pollStatus() {
        probeOverview { [weak self] probe in
            DispatchQueue.main.async {
                guard let self = self else { return }
                guard let probe = probe else {
                    self.daemonWasOffline = true
                    self.updateStatusBadge(nil)
                    return
                }
                let recovered = self.daemonWasOffline
                self.daemonWasOffline = false
                self.updateStatusBadge(probe)
                if !self.loadedDashboard {
                    self.openDashboardURL()
                } else if recovered {
                    self.webView.reload()
                }
            }
        }
    }

    private func updateStatusBadge(_ probe: OverviewProbe?) {
        guard let button = statusItem?.button else { return }
        guard let probe = probe else {
            statusLabelItem?.title = "后台服务: 离线"
            button.title = ""
            return
        }
        let running = probe.stats?.running_runs ?? 0
        let approvals = probe.stats?.pending_approvals ?? 0
        statusLabelItem?.title = "后台服务: 运行中 (\(running) 运行 · \(approvals) 待批)"
        if approvals > 0 {
            button.title = " \(approvals) 待批"
        } else if running > 0 {
            button.title = " \(running)"
        } else {
            button.title = ""
        }
    }

    // MARK: - Menu Bar & Status Item

    private func setupStatusBar() {
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = statusItem.button {
            if let img = NSImage(systemSymbolName: "square.stack.3d.up.fill", accessibilityDescription: "Agent Ensemble") {
                img.isTemplate = true
                button.image = img
                button.imagePosition = .imageLeading
            } else {
                button.title = "Ensemble"
            }
        }

        let menu = NSMenu()
        statusLabelItem = NSMenuItem(title: "后台服务: 检测中...", action: nil, keyEquivalent: "")
        statusLabelItem.isEnabled = false
        menu.addItem(statusLabelItem)
        menu.addItem(.separator())

        let openItem = NSMenuItem(title: "打开主窗口", action: #selector(showMainWindow), keyEquivalent: "")
        openItem.target = self
        menu.addItem(openItem)

        let browserItem = NSMenuItem(title: "在浏览器中打开", action: #selector(openInBrowser), keyEquivalent: "")
        browserItem.target = self
        menu.addItem(browserItem)

        let restartItem = NSMenuItem(title: "重启后台服务", action: #selector(restartDaemon), keyEquivalent: "")
        restartItem.target = self
        menu.addItem(restartItem)

        menu.addItem(.separator())
        let quitItem = NSMenuItem(title: "退出 Agent Ensemble", action: #selector(quitApp), keyEquivalent: "q")
        quitItem.target = self
        menu.addItem(quitItem)

        statusItem.menu = menu
    }

    private func setupMainMenu() {
        let mainMenu = NSMenu()

        // App Menu
        let appMenuItem = NSMenuItem()
        mainMenu.addItem(appMenuItem)
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "关于 Agent Ensemble", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        let browserItem = NSMenuItem(title: "在浏览器中打开 (\(daemonAddr))", action: #selector(openInBrowser), keyEquivalent: "b")
        browserItem.keyEquivalentModifierMask = [.command, .shift]
        browserItem.target = self
        appMenu.addItem(browserItem)
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "隐藏 Agent Ensemble", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        appMenu.addItem(withTitle: "退出 Agent Ensemble", action: #selector(quitApp), keyEquivalent: "q")
        appMenuItem.submenu = appMenu

        // Edit Menu (essential for Cmd+C / Cmd+V / Cmd+A / Cmd+Z in WKWebView)
        let editMenuItem = NSMenuItem()
        mainMenu.addItem(editMenuItem)
        let editMenu = NSMenu(title: "编辑")
        editMenu.addItem(withTitle: "撤销", action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: "重做", action: Selector(("redo:")), keyEquivalent: "Z")
        editMenu.addItem(.separator())
        editMenu.addItem(withTitle: "剪切", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "拷贝", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editMenuItem.submenu = editMenu

        // View Menu
        let viewMenuItem = NSMenuItem()
        mainMenu.addItem(viewMenuItem)
        let viewMenu = NSMenu(title: "视图")
        let paletteItem = NSMenuItem(title: "命令面板...", action: #selector(openCommandPalette), keyEquivalent: "k")
        paletteItem.target = self
        viewMenu.addItem(paletteItem)
        viewMenu.addItem(.separator())
        let wsItem = NSMenuItem(title: "工作台视图", action: #selector(switchWorkspaceView), keyEquivalent: "1")
        wsItem.target = self
        viewMenu.addItem(wsItem)
        let topoItem = NSMenuItem(title: "无限拓扑图画布", action: #selector(switchTopologyView), keyEquivalent: "2")
        topoItem.target = self
        viewMenu.addItem(topoItem)
        let boardItem = NSMenuItem(title: "队列看板视图", action: #selector(switchBoardView), keyEquivalent: "3")
        boardItem.target = self
        viewMenu.addItem(boardItem)
        let inspItem = NSMenuItem(title: "切换右侧检查器", action: #selector(toggleInspectorView), keyEquivalent: "i")
        inspItem.target = self
        viewMenu.addItem(inspItem)
        let themeItem = NSMenuItem(title: "切换深浅主题", action: #selector(toggleThemeMode), keyEquivalent: "l")
        themeItem.keyEquivalentModifierMask = [.command, .shift]
        themeItem.target = self
        viewMenu.addItem(themeItem)
        let shortcutsItem = NSMenuItem(title: "键盘快捷键", action: #selector(openShortcuts), keyEquivalent: "/")
        shortcutsItem.target = self
        viewMenu.addItem(shortcutsItem)
        viewMenu.addItem(.separator())
        let zoomInItem = NSMenuItem(title: "放大", action: #selector(zoomIn), keyEquivalent: "=")
        zoomInItem.target = self
        viewMenu.addItem(zoomInItem)
        let zoomInAltItem = NSMenuItem(title: "放大", action: #selector(zoomIn), keyEquivalent: "+")
        zoomInAltItem.keyEquivalentModifierMask = [.command, .shift]
        zoomInAltItem.isAlternate = true
        zoomInAltItem.target = self
        viewMenu.addItem(zoomInAltItem)
        let zoomOutItem = NSMenuItem(title: "缩小", action: #selector(zoomOut), keyEquivalent: "-")
        zoomOutItem.target = self
        viewMenu.addItem(zoomOutItem)
        let zoomResetItem = NSMenuItem(title: "实际大小", action: #selector(zoomReset), keyEquivalent: "0")
        zoomResetItem.target = self
        viewMenu.addItem(zoomResetItem)
        viewMenu.addItem(.separator())
        let reloadItem = NSMenuItem(title: "重新加载界面", action: #selector(reloadPage), keyEquivalent: "r")
        reloadItem.target = self
        viewMenu.addItem(reloadItem)
        viewMenuItem.submenu = viewMenu

        // Window Menu
        let winMenuItem = NSMenuItem()
        mainMenu.addItem(winMenuItem)
        let winMenu = NSMenu(title: "窗口")
        winMenu.addItem(withTitle: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        winMenu.addItem(withTitle: "关闭窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        winMenuItem.submenu = winMenu

        NSApp.mainMenu = mainMenu
    }

    // MARK: - Menu Actions

    @objc private func showMainWindow() {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    @objc private func openInBrowser() {
        if let url = URL(string: daemonOrigin) {
            NSWorkspace.shared.open(url)
        }
    }

    @objc private func reloadPage() {
        if loadedDashboard {
            webView.reloadFromOrigin()
        } else {
            ensureDaemonAndLoad()
        }
    }

    @objc private func zoomIn() {
        applyZoom(zoomLevel + 0.1)
    }

    @objc private func zoomOut() {
        applyZoom(zoomLevel - 0.1)
    }

    @objc private func zoomReset() {
        applyZoom(1.0)
    }

    private func applyZoom(_ next: CGFloat) {
        let clamped = min(2.5, max(0.5, next))
        zoomLevel = (clamped * 10).rounded() / 10
        webView.pageZoom = zoomLevel
        UserDefaults.standard.set(Double(zoomLevel), forKey: zoomDefaultsKey)
    }

    @objc private func restartDaemon() {
        loadedDashboard = false
        startLocalDaemon()
        showMainWindow()
    }

    @objc private func openCommandPalette() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func toggleThemeMode() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: 'l', metaKey: true, shiftKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func openShortcuts() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: '/', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func switchWorkspaceView() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: '1', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func switchTopologyView() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: '2', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func switchBoardView() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: '3', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func toggleInspectorView() {
        showMainWindow()
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: 'i', metaKey: true }));",
            completionHandler: nil
        )
    }

    @objc private func quitApp() {
        NSApp.terminate(nil)
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.regular)
let delegate = AppDelegate()
app.delegate = delegate
app.run()
