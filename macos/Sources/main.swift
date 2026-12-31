// [INPUT]: 依赖 macOS AppKit、WebKit（WKWebView）、Foundation 及包内嵌的 Contents/MacOS/ensemble 二进制
// [OUTPUT]: 编译为 AgentEnsemble 原生桌面宿主进程，自动拉起本地守护进程并托管 http://127.0.0.1:7337 窗口与原生菜单栏（含外链系统浏览器跳转、守护进程断线与热重启无缓存重载、WebContent 崩溃自愈熔断、导航失败兜底、Slim 探活与视图缩放持久化）
// [POS]: macos/Sources 的原生桌面壳入口，连接 macOS 窗口生命周期、暗色标题栏、缩放快捷键与本地 Web 控制平面
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import AppKit
import Foundation
import WebKit

private let daemonAddr = "127.0.0.1:7337"
private let daemonOrigin = "http://\(daemonAddr)"
private let daemonHealthURL = "\(daemonOrigin)/api/health"
private let daemonFallbackProbeURL = "\(daemonOrigin)/api/overview?slim=1"
private let bootIDHeader = "X-Ensemble-Boot-ID"
private let uiVersionHeader = "X-Ensemble-UI-Version"
private let resetRunQuery = "ae_reset_run=1"
private let crashWindowSec: TimeInterval = 30.0
private let crashCircuitThreshold = 2
private let offlineFailureThreshold = 3
private let zoomDefaultsKey = "ensemble.pageZoom"

struct OverviewProbe: Decodable {
    struct Stats: Decodable {
        let running_runs: Int?
        let pending_approvals: Int?
    }
    let stats: Stats?
}

struct OverviewProbeResult {
    let overview: OverviewProbe
    let bootID: String?
    let uiVersion: String?
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, WKScriptMessageHandler, WKUIDelegate, WKNavigationDelegate {
    private var window: NSWindow!
    private var webView: WKWebView!
    private var statusItem: NSStatusItem!
    private var statusLabelItem: NSMenuItem!
    private var pollTimer: Timer?
    private var loadedDashboard = false
    private var consecutiveProbeFailures = 0
    private var lastBootID: String?
    private var lastUIVersion: String?
    private var webContentTerminated = false
    private var recentCrashTimestamps: [Date] = []
    private var crashCircuitTripped = false
    private var recoveryReloadWorkItem: DispatchWorkItem?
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
        recoveryReloadWorkItem?.cancel()
        recoveryReloadWorkItem = nil
        // The desktop app is a thin presentation shell; never terminate the background daemon on quit.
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
        (function() {
          try {
            var params = new URLSearchParams(window.location.search || "");
            if (params.get("ae_reset_run") === "1") {
              ["agent-ensemble-ui-v1", "agent-ensemble-ui"].forEach(function(key) {
                try {
                  var raw = window.localStorage.getItem(key);
                  if (!raw) return;
                  var parsed = JSON.parse(raw);
                  if (parsed && parsed.state && typeof parsed.state === "object") {
                    parsed.state.selectedRunId = null;
                    window.localStorage.setItem(key, JSON.stringify(parsed));
                  }
                } catch (_) {}
              });
              if (window.history && typeof window.history.replaceState === "function") {
                window.history.replaceState(null, "", "/");
              }
            }
          } catch (_) {}
        })();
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
        controller.add(self, name: "recovery")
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
            return
        }
        if message.name == "recovery", let action = message.body as? String {
            handleRecoveryAction(action)
        }
    }

    private func resetCrashState() {
        recoveryReloadWorkItem?.cancel()
        recoveryReloadWorkItem = nil
        recentCrashTimestamps.removeAll()
        crashCircuitTripped = false
    }

    private func handleRecoveryAction(_ action: String) {
        resetCrashState()
        webContentTerminated = false
        loadedDashboard = false
        switch action {
        case "clearAndReload":
            openDashboardURL(resetSelectedRun: true)
        case "reload":
            openDashboardURL()
        default:
            break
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

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if let url = webView.url, isDaemonURL(url) {
            loadedDashboard = true
            webContentTerminated = false
            crashCircuitTripped = false
        }
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        handleNavigationFailure(error)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        handleNavigationFailure(error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        let now = Date()
        recentCrashTimestamps = recentCrashTimestamps.filter { now.timeIntervalSince($0) <= crashWindowSec }
        recentCrashTimestamps.append(now)
        webContentTerminated = true
        loadedDashboard = false
        recoveryReloadWorkItem?.cancel()
        recoveryReloadWorkItem = nil

        if recentCrashTimestamps.count >= crashCircuitThreshold {
            crashCircuitTripped = true
            loadRecoveryPage(
                title: "渲染进程连续异常退出",
                subtitle: "30 秒内发生 \(recentCrashTimestamps.count) 次渲染中断，已暂停自动重载。可清空当前选中会话跳过问题记录，或直接重试。",
                showResetButton: true
            )
            return
        }

        loadBootSplash("渲染进程意外退出，正在自动恢复...")
        let work = DispatchWorkItem { [weak self] in
            guard let self = self, !self.crashCircuitTripped else { return }
            self.openDashboardURL()
        }
        recoveryReloadWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.6, execute: work)
    }

    private func handleNavigationFailure(_ error: Error) {
        let nsErr = error as NSError
        if nsErr.domain == NSURLErrorDomain && nsErr.code == NSURLErrorCancelled {
            return
        }
        loadedDashboard = false
        loadRecoveryPage(
            title: "界面加载失败",
            subtitle: "连接 \(daemonOrigin) 失败：\(nsErr.localizedDescription)。后台服务就绪后将自动重试，也可手动重试。",
            showResetButton: false
        )
    }

    private func escapeHTML(_ text: String) -> String {
        text
            .replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
            .replacingOccurrences(of: "\"", with: "&quot;")
    }

    private func loadBootSplash(_ text: String) {
        loadBuiltInPage(title: "Agent Ensemble", subtitle: text, actionsHTML: "")
    }

    private func loadRecoveryPage(title: String, subtitle: String, showResetButton: Bool) {
        var buttons = ""
        if showResetButton {
            buttons += "<button class=\"btn primary\" onclick=\"sendRecovery('clearAndReload')\">清空选中会话并重置加载</button>"
        }
        buttons += "<button class=\"btn\" onclick=\"sendRecovery('reload')\">重试加载</button>"
        loadBuiltInPage(title: title, subtitle: subtitle, actionsHTML: "<div class=\"actions\">\(buttons)</div>")
    }

    private func loadBuiltInPage(title: String, subtitle: String, actionsHTML: String) {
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
            border: 1px solid #202026; background: #0e0e11; border-radius: 10px;
            padding: 22px 26px; text-align: center; max-width: 440px;
          }
          .title { color: #fafafa; font-size: 14px; font-weight: 600; margin-bottom: 8px; }
          .sub { color: #8b8b96; font-size: 12px; line-height: 1.55; font-family: "SF Mono", monospace; }
          .actions { margin-top: 16px; display: flex; gap: 10px; justify-content: center; flex-wrap: wrap; }
          .btn {
            border: 1px solid #2c2c35; background: #18181d; color: #e4e4ea; border-radius: 7px;
            padding: 7px 14px; font-size: 12px; font-weight: 500; cursor: pointer;
          }
          .btn:hover { background: #23232b; }
          .btn.primary { border-color: #3f6212; background: #1a2e05; color: #d9f99d; }
          .btn.primary:hover { background: #264109; }
        </style></head>
        <body>
          <div class="card">
            <div class="title">\(escapeHTML(title))</div>
            <div class="sub">\(escapeHTML(subtitle))</div>
            \(actionsHTML)
          </div>
          <script>
            function sendRecovery(action) {
              if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.recovery) {
                window.webkit.messageHandlers.recovery.postMessage(action);
              }
            }
          </script>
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

    private func probeOverview(completion: @escaping (OverviewProbeResult?) -> Void) {
        probeURL(daemonHealthURL, fallbackURL: daemonFallbackProbeURL, completion: completion)
    }

    private func probeURL(_ urlString: String, fallbackURL: String?, completion: @escaping (OverviewProbeResult?) -> Void) {
        guard let url = URL(string: urlString) else {
            completion(nil)
            return
        }
        let req = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 3.0)
        URLSession.shared.dataTask(with: req) { [weak self] data, resp, _ in
            guard let http = resp as? HTTPURLResponse else {
                completion(nil)
                return
            }
            if http.statusCode == 404, let fb = fallbackURL {
                self?.probeURL(fb, fallbackURL: nil, completion: completion)
                return
            }
            guard http.statusCode == 200, let data = data else {
                completion(nil)
                return
            }
            let decoded = (try? JSONDecoder().decode(OverviewProbe.self, from: data)) ?? OverviewProbe(stats: nil)
            let rawBoot = http.value(forHTTPHeaderField: bootIDHeader)?.trimmingCharacters(in: .whitespacesAndNewlines)
            let bootID = (rawBoot?.isEmpty == false) ? rawBoot : nil
            let rawUI = http.value(forHTTPHeaderField: uiVersionHeader)?.trimmingCharacters(in: .whitespacesAndNewlines)
            let uiVersion = (rawUI?.isEmpty == false) ? rawUI : nil
            completion(OverviewProbeResult(overview: decoded, bootID: bootID, uiVersion: uiVersion))
        }.resume()
    }

    private func ensureDaemonAndLoad() {
        probeOverview { [weak self] result in
            DispatchQueue.main.async {
                guard let self = self else { return }
                if let result = result {
                    if let bid = result.bootID { self.lastBootID = bid }
                    if let uv = result.uiVersion { self.lastUIVersion = uv }
                    self.openDashboardURL()
                    self.updateStatusBadge(result.overview)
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
                // Detached background fallback so closing or quitting the presentation app never kills running tasks.
                let proc = Process()
                proc.executableURL = URL(fileURLWithPath: "/usr/bin/nohup")
                proc.arguments = [bin, "daemon", "--addr", daemonAddr, "--runner", "peer"]
                proc.environment = env
                proc.standardInput = FileHandle.nullDevice
                proc.standardOutput = FileHandle.nullDevice
                proc.standardError = FileHandle.nullDevice
                try? proc.run()
            }

            self?.waitForDaemonReady(attemptsLeft: 18)
        }
    }

    private func waitForDaemonReady(attemptsLeft: Int) {
        probeOverview { [weak self] result in
            DispatchQueue.main.async {
                guard let self = self else { return }
                if let result = result {
                    if let bid = result.bootID { self.lastBootID = bid }
                    if let uv = result.uiVersion { self.lastUIVersion = uv }
                    self.openDashboardURL()
                    self.updateStatusBadge(result.overview)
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

    private func openDashboardURL(resetSelectedRun: Bool = false) {
        let target = resetSelectedRun ? "\(daemonOrigin)/?\(resetRunQuery)" : daemonOrigin
        guard let url = URL(string: target) else { return }
        recoveryReloadWorkItem?.cancel()
        recoveryReloadWorkItem = nil
        loadedDashboard = false
        let req = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 10)
        webView.load(req)
    }

    private func pollStatus() {
        probeOverview { [weak self] result in
            DispatchQueue.main.async {
                guard let self = self else { return }
                guard let result = result else {
                    self.consecutiveProbeFailures += 1
                    if self.consecutiveProbeFailures >= offlineFailureThreshold {
                        self.updateStatusBadge(nil)
                    }
                    return
                }
                self.consecutiveProbeFailures = 0
                let bootChanged = self.lastBootID != nil && result.bootID != nil && result.bootID != self.lastBootID
                let uiChanged = self.lastUIVersion != nil && result.uiVersion != nil && result.uiVersion != self.lastUIVersion
                if let bid = result.bootID {
                    self.lastBootID = bid
                }
                if let uv = result.uiVersion {
                    self.lastUIVersion = uv
                }
                self.updateStatusBadge(result.overview)
                if self.crashCircuitTripped {
                    return
                }
                if !self.loadedDashboard {
                    let loadingDaemon = self.webView.isLoading && (self.webView.url.map(self.isDaemonURL) ?? false)
                    if !loadingDaemon {
                        self.openDashboardURL()
                    }
                } else if bootChanged || uiChanged {
                    self.webView.reloadFromOrigin()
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
        bringMainWindowToFront(recoverIfNeeded: true)
    }

    private func bringMainWindowToFront(recoverIfNeeded: Bool) {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        if recoverIfNeeded && !crashCircuitTripped && (webContentTerminated || !loadedDashboard) {
            ensureDaemonAndLoad()
        }
    }

    @objc private func openInBrowser() {
        if let url = URL(string: daemonOrigin) {
            NSWorkspace.shared.open(url)
        }
    }

    @objc private func reloadPage() {
        resetCrashState()
        if loadedDashboard && !webContentTerminated {
            webView.reloadFromOrigin()
        } else {
            ensureDaemonAndLoad()
        }
    }

    @objc private func zoomIn() { applyZoom(zoomLevel + 0.1) }
    @objc private func zoomOut() { applyZoom(zoomLevel - 0.1) }
    @objc private func zoomReset() { applyZoom(1.0) }

    private func applyZoom(_ next: CGFloat) {
        let clamped = min(2.5, max(0.5, next))
        zoomLevel = (clamped * 10).rounded() / 10
        webView.pageZoom = zoomLevel
        UserDefaults.standard.set(Double(zoomLevel), forKey: zoomDefaultsKey)
    }

    @objc private func restartDaemon() {
        resetCrashState()
        webContentTerminated = false
        loadedDashboard = false
        bringMainWindowToFront(recoverIfNeeded: false)
        startLocalDaemon()
    }

    private func dispatchWebShortcut(_ key: String, shift: Bool = false) {
        showMainWindow()
        let extra = shift ? ", shiftKey: true" : ""
        webView.evaluateJavaScript(
            "window.dispatchEvent(new KeyboardEvent('keydown', { key: '\(key)', metaKey: true\(extra) }));",
            completionHandler: nil
        )
    }

    @objc private func openCommandPalette() { dispatchWebShortcut("k") }
    @objc private func toggleThemeMode() { dispatchWebShortcut("l", shift: true) }
    @objc private func openShortcuts() { dispatchWebShortcut("/") }
    @objc private func switchWorkspaceView() { dispatchWebShortcut("1") }
    @objc private func switchTopologyView() { dispatchWebShortcut("2") }
    @objc private func switchBoardView() { dispatchWebShortcut("3") }
    @objc private func toggleInspectorView() { dispatchWebShortcut("i") }
    @objc private func quitApp() { NSApp.terminate(nil) }
}

let app = NSApplication.shared
app.setActivationPolicy(.regular)
let delegate = AppDelegate()
app.delegate = delegate
app.run()
