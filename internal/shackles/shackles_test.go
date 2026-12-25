package shackles_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

const (
	maxBusinessFileLines = 800
	docName              = "AGENTS.md"
	fixedMarker          = "变更时更新此头部，然后检查 AGENTS.md"
)

var (
	forbiddenGebProseRe = regexp.MustCompile(`(严禁|不得|切记|防复发|禁止绕过|禁止使用|一些|相关|处理|管理)`)
	mutatingSQLRe       = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+|DELETE\s+FROM|DROP\s+TABLE|ALTER\s+TABLE|CREATE\s+TABLE|CREATE\s+INDEX)\b`)
	consoleNoiseRe      = regexp.MustCompile(`\bconsole\.(log|debug)\s*\(`)
	rawFetchRe          = regexp.MustCompile(`\bfetch\s*\(`)
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func isSkippedDir(name string) bool {
	return strings.HasPrefix(name, ".") ||
		name == "static" ||
		name == "build" ||
		name == "node_modules" ||
		name == "dist" ||
		name == "bin"
}

func isTestFile(name string) bool {
	return strings.HasSuffix(name, "_test.go") ||
		strings.HasSuffix(name, ".test.ts") ||
		strings.HasSuffix(name, ".test.tsx")
}

func isBusinessSourceFile(name string) bool {
	if isTestFile(name) || name == docName {
		return false
	}
	for _, ext := range []string{".go", ".ts", ".tsx", ".css", ".swift", ".sh"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func TestShackle_Max800LinesPerBusinessSourceFile(t *testing.T) {
	root := repoRoot(t)
	checked := 0
	for _, top := range []string{"cmd", "internal", "web/src", "macos", "scripts"} {
		base := filepath.Join(root, top)
		err := filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if isSkippedDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !isBusinessSourceFile(d.Name()) {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			lines := strings.Count(string(b), "\n")
			if len(b) > 0 && b[len(b)-1] != '\n' {
				lines++
			}
			checked++
			rel, _ := filepath.Rel(root, p)
			if lines > maxBusinessFileLines {
				t.Errorf("shackle violation: %s has %d lines (exceeds %d-line monolith limit)", rel, lines, maxBusinessFileLines)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	if checked < 45 {
		t.Fatalf("expected >= 45 business source files checked, got %d", checked)
	}
}

func TestShackle_GEBThreeLayerIsomorphismAndPureTruth(t *testing.T) {
	root := repoRoot(t)

	// 1. L1 root AGENTS.md check
	l1Bytes, err := os.ReadFile(filepath.Join(root, docName))
	if err != nil {
		t.Fatalf("missing root %s: %v", docName, err)
	}
	l1Full := string(l1Bytes)
	startIdx := strings.Index(l1Full, "# === L1_MAP_START ===")
	endIdx := strings.Index(l1Full, "# === L1_MAP_END ===")
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("root %s missing # === L1_MAP_START === ... # === L1_MAP_END === block", docName)
	}
	l1Block := l1Full[startIdx:endIdx]
	for _, key := range []string{"project:", "stack:", "directory:", "config:"} {
		if !strings.Contains(l1Block, key) {
			t.Errorf("root L1_MAP missing required key %q", key)
		}
	}
	if bad := forbiddenGebProseRe.FindString(l1Block); bad != "" {
		t.Errorf("root L1_MAP contains forbidden constraint/vague word %q", bad)
	}
	// Verify every top-level directory listed in L1_MAP actually exists on disk
	inDirSection := false
	for _, line := range strings.Split(l1Block, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "directory:" {
			inDirSection = true
			continue
		}
		if inDirSection {
			if !strings.HasPrefix(line, "  ") {
				inDirSection = false
				continue
			}
			colon := strings.IndexByte(trimmed, ':')
			if colon > 0 {
				dirEntry := strings.TrimSuffix(trimmed[:colon], "/")
				if st, err := os.Stat(filepath.Join(root, dirEntry)); err != nil || !st.IsDir() {
					t.Errorf("root L1_MAP lists ghost directory %q", dirEntry)
				}
			}
		}
	}

	// 2. L2 & L3 recursive verification across all module directories containing files
	l2Count := 0
	l3Count := 0
	memberLineRe := regexp.MustCompile(`^  ([^:\s]+):`)

	for _, top := range []string{"cmd", "internal", "web/src", "macos", "scripts"} {
		base := filepath.Join(root, top)
		err := filepath.WalkDir(base, func(dir string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			if isSkippedDir(d.Name()) {
				return filepath.SkipDir
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			var files []string
			for _, ent := range entries {
				if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") || ent.Name() == docName {
					continue
				}
				files = append(files, ent.Name())
			}
			sort.Strings(files)
			if len(files) == 0 {
				return nil
			}

			relDir, _ := filepath.Rel(root, dir)
			relDir = filepath.ToSlash(relDir)
			l2Path := filepath.Join(dir, docName)
			b, err := os.ReadFile(l2Path)
			if err != nil {
				t.Errorf("%s/ missing L2 %s", relDir, docName)
				return nil
			}
			l2Count++
			text := string(b)
			if !strings.Contains(text, "level: L2") {
				t.Errorf("%s/%s missing 'level: L2'", relDir, docName)
			}
			if !strings.Contains(text, "protocol: "+fixedMarker) {
				t.Errorf("%s/%s missing 'protocol: %s'", relDir, docName, fixedMarker)
			}
			if bad := forbiddenGebProseRe.FindString(text); bad != "" {
				t.Errorf("%s/%s contains forbidden constraint/vague word %q", relDir, docName, bad)
			}

			// Verify parent link resolves on disk
			var parentRel string
			inMembers := false
			listed := make(map[string]bool)
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(line, "parent:") {
					parentRel = strings.TrimSpace(strings.TrimPrefix(line, "parent:"))
				}
				if strings.TrimSpace(line) == "members:" {
					inMembers = true
					continue
				}
				if inMembers {
					if !strings.HasPrefix(line, "  ") {
						inMembers = false
						continue
					}
					if m := memberLineRe.FindStringSubmatch(line); len(m) == 2 {
						listed[m[1]] = true
					}
				}
			}
			if parentRel == "" {
				t.Errorf("%s/%s missing 'parent:' field", relDir, docName)
			} else if _, err := os.Stat(filepath.Join(dir, parentRel)); err != nil {
				t.Errorf("%s/%s broken parent link %q: %v", relDir, docName, parentRel, err)
			}

			for _, f := range files {
				if !listed[f] {
					t.Errorf("%s/%s missing member entry for %s", relDir, docName, f)
				}
			}
			for f := range listed {
				if !slices.Contains(files, f) {
					t.Errorf("%s/%s contains ghost member entry %s", relDir, docName, f)
				}
			}

			// 3. L3 header check on every business source file in this directory
			for _, f := range files {
				if !isBusinessSourceFile(f) {
					continue
				}
				l3Count++
				fullPath := filepath.Join(dir, f)
				fb, err := os.ReadFile(fullPath)
				if err != nil {
					t.Fatalf("read %s: %v", fullPath, err)
				}
				lines := strings.Split(string(fb), "\n")
				limit := min(10, len(lines))
				head := strings.Join(lines[:limit], "\n")
				for _, tag := range []string{"[INPUT]:", "[OUTPUT]:", "[POS]:", "[PROTOCOL]: " + fixedMarker} {
					if !strings.Contains(head, tag) {
						t.Errorf("%s/%s missing L3 header tag %q", relDir, f, tag)
					}
				}
				if bad := forbiddenGebProseRe.FindString(head); bad != "" {
					t.Errorf("%s/%s L3 header contains forbidden constraint/vague word %q", relDir, f, bad)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	if l2Count < 18 || l3Count < 45 {
		t.Fatalf("unexpected GEB counts: L2=%d L3=%d", l2Count, l3Count)
	}
}

func TestShackle_SQLiteDualPoolReadWriteIsolation(t *testing.T) {
	root := repoRoot(t)
	storeDir := filepath.Join(root, "internal/store")
	fset := token.NewFileSet()
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("read store dir: %v", err)
	}

	readOnlyPrefixes := []string{"Get", "List", "Count", "Has", "Peek", "ResolveRootRunID", "Stats"}

	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		full := filepath.Join(storeDir, ent.Name())
		fileAst, err := parser.ParseFile(fset, full, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		for _, decl := range fileAst.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnName := fn.Name.Name
			isPureReadMethod := false
			for _, pref := range readOnlyPrefixes {
				if strings.HasPrefix(fnName, pref) {
					isPureReadMethod = true
					break
				}
			}

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				poolSel, ok := sel.X.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				poolIdent, ok := poolSel.X.(*ast.Ident)
				if !ok || poolIdent.Name != "s" {
					return true
				}
				poolField := poolSel.Sel.Name

				// Rule A: s.rdb must NEVER invoke Exec/ExecContext/Begin/BeginTx or mutating SQL literals
				if poolField == "rdb" {
					if strings.HasPrefix(sel.Sel.Name, "Exec") || strings.HasPrefix(sel.Sel.Name, "Begin") {
						pos := fset.Position(call.Pos())
						t.Errorf("SQLite dual-pool shackle: %s:%d calls mutating method %s on read-only pool s.rdb", ent.Name(), pos.Line, sel.Sel.Name)
					}
					for _, arg := range call.Args {
						if lit, ok := arg.(*ast.BasicLit); ok && mutatingSQLRe.MatchString(lit.Value) {
							pos := fset.Position(lit.Pos())
							t.Errorf("SQLite dual-pool shackle: %s:%d executes mutating SQL on read-only pool s.rdb", ent.Name(), pos.Line)
						}
					}
				}

				// Rule B: pure read methods must use s.rdb rather than serializing on writer s.db
				if isPureReadMethod && poolField == "db" {
					pos := fset.Position(call.Pos())
					t.Errorf("SQLite dual-pool shackle: pure read method %s (%s:%d) queries writer pool s.db instead of lock-free reader pool s.rdb", fnName, ent.Name(), pos.Line)
				}
				return true
			})
		}
	}
}

func TestShackle_FrontendNoScatteredConsoleAndSingleApiGateway(t *testing.T) {
	root := repoRoot(t)
	webSrc := filepath.Join(root, "web/src")
	err := filepath.WalkDir(webSrc, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if isSkippedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if isTestFile(d.Name()) || (!strings.HasSuffix(d.Name(), ".ts") && !strings.HasSuffix(d.Name(), ".tsx")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		code := string(b)
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if consoleNoiseRe.MatchString(code) {
			t.Errorf("frontend shackle: %s contains scattered console.log/debug", rel)
		}
		if rel != "web/src/lib/api.ts" && rawFetchRe.MatchString(code) {
			t.Errorf("frontend shackle: %s calls raw fetch() outside unified gateway web/src/lib/api.ts", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk web/src: %v", err)
	}
}

func TestShackle_UnifiedGateEntrypoint(t *testing.T) {
	root := repoRoot(t)
	mk, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	if !strings.Contains(string(mk), "gate:") || !strings.Contains(string(mk), "./scripts/gate.sh") {
		t.Errorf("Makefile must expose unified 'gate' target delegating to ./scripts/gate.sh")
	}
	hook, err := os.ReadFile(filepath.Join(root, ".githooks/pre-commit"))
	if err != nil {
		t.Fatalf("read .githooks/pre-commit: %v", err)
	}
	if !strings.Contains(string(hook), "scripts/gate.sh") {
		t.Errorf(".githooks/pre-commit must delegate to scripts/gate.sh")
	}
}

func TestShackle_LazyPointerCaptureAndZeroGitSubprocessFastPath(t *testing.T) {
	root := repoRoot(t)

	// 1. Pointer capture must only happen lazily inside handlePointerMove after DRAG_THRESHOLD_PX,
	// never eagerly inside startPan / startNodeDrag / startClusterDrag (which hijacks card click synthesis).
	vpBytes, err := os.ReadFile(filepath.Join(root, "web/src/components/topology/use-topology-viewport.ts"))
	if err != nil {
		t.Fatalf("read use-topology-viewport.ts: %v", err)
	}
	vpSrc := string(vpBytes)
	moveIdx := strings.Index(vpSrc, "const handlePointerMove")
	startIdx := strings.Index(vpSrc, "const startPan")
	if startIdx < 0 || moveIdx <= startIdx {
		t.Fatalf("expected startPan before handlePointerMove in use-topology-viewport.ts")
	}
	if strings.Contains(vpSrc[startIdx:moveIdx], "setPointerCapture") {
		t.Errorf("pointer shackle: startPan/startNodeDrag/startClusterDrag must never call setPointerCapture eagerly before DRAG_THRESHOLD_PX")
	}

	// 2. Pure-Go .git ref snapshot helpers in internal/sandbox/sandbox.go must never spawn git subprocesses.
	sbPath := filepath.Join(root, "internal/sandbox/sandbox.go")
	fset := token.NewFileSet()
	sbAst, err := parser.ParseFile(fset, sbPath, nil, 0)
	if err != nil {
		t.Fatalf("parse sandbox.go: %v", err)
	}
	pureFns := map[string]bool{
		"resolveGitDirs":  true,
		"readRefSHAPure":  true,
		"readHeadPure":    true,
		"ReadRepoHeadSHA": true,
	}
	for _, decl := range sbAst.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !pureFns[fn.Name.Name] {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				if fun.Name == "runGit" {
					t.Errorf("pure-Go git shackle: %s must not spawn git subprocess via runGit", fn.Name.Name)
				}
			case *ast.SelectorExpr:
				if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "exec" {
					t.Errorf("pure-Go git shackle: %s must not invoke os/exec.%s", fn.Name.Name, fun.Sel.Name)
				}
			}
			return true
		})
	}
}

