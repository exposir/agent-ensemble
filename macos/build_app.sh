#!/usr/bin/env bash
# [INPUT]: 依赖 scripts/build.sh、macos/Sources/main.swift、macos/scripts/generate_icon.swift 及系统 swiftc/iconutil/codesign
# [OUTPUT]: 编译并签名生成 dist/Agent Ensemble.app 与 /Applications/Agent Ensemble.app 原生桌面应用包
# [POS]: macos/ 的桌面端一键构建、内嵌二进制装配与重签名发布脚本
# [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP_NAME="Agent Ensemble"
EXEC_NAME="AgentEnsemble"
DIST_DIR="$ROOT_DIR/dist"
BUILD_TMP="$ROOT_DIR/macos/build"
APP_BUNDLE="$DIST_DIR/$APP_NAME.app"
ICONSET_DIR="$BUILD_TMP/AppIcon.iconset"

echo "==> Ensuring Go CLI & embedded Nova UI are built..."
if [[ ! -f "$ROOT_DIR/internal/web/static/dist/index.html" ]]; then
  (cd "$ROOT_DIR/web" && npm run build)
fi
"$ROOT_DIR/scripts/build.sh" "$ROOT_DIR/bin/ensemble"

echo "==> Compiling native macOS WKWebView shell ($EXEC_NAME)..."
rm -rf "$APP_BUNDLE" "$BUILD_TMP"
mkdir -p "$APP_BUNDLE/Contents/MacOS" "$APP_BUNDLE/Contents/Resources" "$BUILD_TMP"

ARCH="$(uname -m)"
/usr/bin/swiftc -O \
  -target "${ARCH}-apple-macosx13.0" \
  -framework AppKit \
  -framework WebKit \
  -framework Foundation \
  "$ROOT_DIR/macos/Sources/main.swift" \
  -o "$APP_BUNDLE/Contents/MacOS/$EXEC_NAME"
chmod +x "$APP_BUNDLE/Contents/MacOS/$EXEC_NAME"

cp "$ROOT_DIR/bin/ensemble" "$APP_BUNDLE/Contents/MacOS/ensemble"
chmod +x "$APP_BUNDLE/Contents/MacOS/ensemble"

echo "==> Generating AppIcon.icns..."
/usr/bin/swift "$ROOT_DIR/macos/scripts/generate_icon.swift" "$ICONSET_DIR"
/usr/bin/iconutil -c icns "$ICONSET_DIR" -o "$APP_BUNDLE/Contents/Resources/AppIcon.icns"
rm -rf "$BUILD_TMP"

cat > "$APP_BUNDLE/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>zh_CN</string>
    <key>CFBundleDisplayName</key>
    <string>Agent Ensemble</string>
    <key>CFBundleExecutable</key>
    <string>AgentEnsemble</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>io.github.exposir.agent-ensemble.desktop</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>Agent Ensemble</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>1.0.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>LSMinimumSystemVersion</key>
    <string>13.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>NSSupportsAutomaticGraphicsSwitching</key>
    <true/>
    <key>NSAppTransportSecurity</key>
    <dict>
        <key>NSAllowsLocalNetworking</key>
        <true/>
    </dict>
</dict>
</plist>
PLIST

echo "==> Signing app bundle..."
xattr -cr "$APP_BUNDLE" 2>/dev/null || true
SIGN_ID="${ENSEMBLE_SIGN_ID:-}"
if [[ -z "$SIGN_ID" ]]; then
  SIGN_ID="$(security find-identity -v -p codesigning 2>/dev/null \
    | awk -F'"' '/"(Developer ID Application|Apple Development):/{print $2; exit}')"
fi

if [[ -n "$SIGN_ID" && "$SIGN_ID" != "-" ]]; then
  codesign --force --identifier "io.github.exposir.agent-ensemble" --sign "$SIGN_ID" "$APP_BUNDLE/Contents/MacOS/ensemble" 2>/dev/null \
    || codesign --force --sign - "$APP_BUNDLE/Contents/MacOS/ensemble"
  codesign --force --deep --identifier "io.github.exposir.agent-ensemble.desktop" --sign "$SIGN_ID" "$APP_BUNDLE" 2>/dev/null \
    || codesign --force --deep --sign - "$APP_BUNDLE"
else
  codesign --force --sign - "$APP_BUNDLE/Contents/MacOS/ensemble"
  codesign --force --deep --sign - "$APP_BUNDLE"
fi

# Install into /Applications when writable, plus ~/Applications fallback
if [[ -w "/Applications" ]]; then
  rm -rf "/Applications/$APP_NAME.app"
  cp -R "$APP_BUNDLE" "/Applications/$APP_NAME.app"
  INSTALLED_PATH="/Applications/$APP_NAME.app"
else
  USER_APPS="$HOME/Applications"
  mkdir -p "$USER_APPS"
  rm -rf "$USER_APPS/$APP_NAME.app"
  cp -R "$APP_BUNDLE" "$USER_APPS/$APP_NAME.app"
  INSTALLED_PATH="$USER_APPS/$APP_NAME.app"
fi

echo "==> Built & signed macOS App:"
echo "    1. $APP_BUNDLE ($(du -sh "$APP_BUNDLE" | awk '{print $1}'))"
echo "    2. $INSTALLED_PATH"
