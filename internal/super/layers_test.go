package super

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This guard enforces the layering table in docs/plans/2026-12-01-bot-team.md.
// A new directory under internal/super must be classified here first.

const superImportPrefix = "github.com/konglong87/super-niuma/internal/super"

type layer string

const (
	layerKernel   layer = "kernel"   // may import only kernel packages
	layerStorage  layer = "storage"  // must not import the assembly layer
	layerFeature  layer = "feature"  // must not import the assembly layer
	layerAssembly layer = "assembly" // may import anything
	// layerRoot is the internal/super package itself (state.go). Today it
	// imports no Super package at all, and the kernel is allowed to depend on
	// nothing but kernel packages, so the root is held to the strictest rule:
	// it may import kernel packages only. It is a shared, side-effect-free
	// helper, so it must not grow a dependency on features or assembly.
	layerRoot layer = "root"
)

// rootPackage is the key used for internal/super itself.
const rootPackage = "."

var packageLayers = map[string]layer{
	rootPackage: layerRoot,

	"control":      layerKernel,
	"eventbus":     layerKernel,
	"execution":    layerKernel,
	"verification": layerKernel,
	"workorder":    layerKernel,
	"artifact":     layerKernel,
	"task":         layerKernel,

	"sqlitestore": layerStorage,

	"router":        layerFeature,
	"channelbridge": layerFeature,
	"freemodels":    layerFeature,

	"app":      layerAssembly,
	"httpapi":  layerAssembly,
	"platform": layerAssembly,
}

// layerExemptions lists tolerated violations as "importer -> imported".
// Every entry needs a reason. Entries are temporary: the supervisor decides
// whether to move the helpers out of the root package or to let the kernel
// depend on the root package, and then these entries are removed.
var layerExemptions = map[string]string{
	"internal/super/execution -> internal/super":    "files.go calls StateDirectory() to protect the Super state directory from agent writes; pending a layering decision for the root package",
	"internal/super/verification -> internal/super": "policy.go uses StateDirectoryName and DatabaseName to protect Super state files; pending a layering decision for the root package",
}

// checkLayers inspects every package under root (the internal/super
// directory) and returns one message per violation.
func checkLayers(root string, layers map[string]layer, exemptions map[string]string) ([]string, error) {
	imports := map[string]map[string]bool{} // package -> imported Super packages
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if p != root && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
			return filepath.SkipDir
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return err
		}
		var goFiles []string
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				goFiles = append(goFiles, filepath.Join(p, n))
			}
		}
		if len(goFiles) == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		deps := map[string]bool{}
		for _, f := range goFiles {
			file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				ip, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				if ip == superImportPrefix {
					deps[rootPackage] = true
				} else if strings.HasPrefix(ip, superImportPrefix+"/") {
					deps[strings.TrimPrefix(ip, superImportPrefix+"/")] = true
				}
			}
		}
		imports[pkg] = deps
		return nil
	})
	if err != nil {
		return nil, err
	}

	var problems []string
	for _, pkg := range sortedKeys(imports) {
		from, ok := layers[pkg]
		if !ok {
			problems = append(problems, "package "+displayName(pkg)+" is not classified into a layer: assign the new package to a layer in packageLayers first (新包先归层)")
			continue
		}
		for _, dep := range sortedKeys(imports[pkg]) {
			to, known := layers[dep]
			if reason := layerViolation(from, to, known, dep); reason != "" {
				key := displayName(pkg) + " -> " + displayName(dep)
				if _, exempt := exemptions[key]; exempt {
					continue
				}
				problems = append(problems, "package "+displayName(pkg)+" ("+string(from)+" layer) imports "+displayName(dep)+": "+reason)
			}
		}
	}
	return problems, nil
}

func layerViolation(from, to layer, known bool, dep string) string {
	if !known {
		return "imported package is not classified into a layer (新包先归层)"
	}
	switch from {
	case layerKernel, layerRoot:
		if to != layerKernel {
			return string(from) + " packages may import kernel packages only, but this is a " + string(to) + " package"
		}
	case layerStorage:
		if to == layerAssembly {
			return "storage packages must not import the assembly layer (app, httpapi, platform)"
		}
	case layerFeature:
		if to == layerAssembly {
			return "feature packages must not import the assembly layer (app, httpapi, platform)"
		}
	}
	return ""
}

func displayName(pkg string) string {
	if pkg == rootPackage {
		return "internal/super"
	}
	return path.Join("internal/super", pkg)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestSuperLayers(t *testing.T) {
	problems, err := checkLayers(".", packageLayers, layerExemptions)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func writeGoPackage(t *testing.T, root, rel, body string) {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckLayersReportsViolations(t *testing.T) {
	root := t.TempDir()
	imp := func(pkg string) string {
		return "package p\n\nimport _ \"" + superImportPrefix + "/" + pkg + "\"\n"
	}
	writeGoPackage(t, root, "control", imp("httpapi"))        // kernel -> assembly
	writeGoPackage(t, root, "eventbus", imp("router"))        // kernel -> feature
	writeGoPackage(t, root, "workorder", imp("execution"))    // kernel -> kernel: ok
	writeGoPackage(t, root, "sqlitestore", imp("app"))        // storage -> assembly
	writeGoPackage(t, root, "router", imp("platform"))        // feature -> assembly
	writeGoPackage(t, root, "freemodels", imp("sqlitestore")) // feature -> storage: ok
	writeGoPackage(t, root, "app", imp("sqlitestore"))        // assembly -> anything: ok
	writeGoPackage(t, root, "execution", "package p\n")       // no imports
	writeGoPackage(t, root, "newpkg", "package p\n")          // unclassified
	writeGoPackage(t, root, "app/ui", "package p\n")          // unclassified subdirectory with Go files
	writeGoPackage(t, root, "docsonly", "package p\n")        // unclassified
	if err := os.MkdirAll(filepath.Join(root, "empty/sub"), 0o755); err != nil {
		t.Fatal(err) // directories without Go files are not packages
	}
	if err := os.WriteFile(filepath.Join(root, "x.go"), []byte("package super\n\nimport _ \""+superImportPrefix+"/app\"\n"), 0o644); err != nil {
		t.Fatal(err) // root -> assembly
	}
	// Test files are ignored, and absent classified packages (artifact, task) are skipped.
	if err := os.WriteFile(filepath.Join(root, "execution", "y_test.go"), []byte(imp("app")), 0o644); err != nil {
		t.Fatal(err)
	}

	problems, err := checkLayers(root, packageLayers, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(problems, "\n")
	for _, want := range []string{
		"package internal/super/control (kernel layer) imports internal/super/httpapi",
		"package internal/super/eventbus (kernel layer) imports internal/super/router",
		"package internal/super/sqlitestore (storage layer) imports internal/super/app",
		"package internal/super/router (feature layer) imports internal/super/platform",
		"package internal/super (root layer) imports internal/super/app",
		"package internal/super/newpkg is not classified",
		"package internal/super/app/ui is not classified",
		"package internal/super/docsonly is not classified",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing violation %q in:\n%s", want, got)
		}
	}
	if len(problems) != 8 {
		t.Errorf("got %d problems, want 8:\n%s", len(problems), got)
	}

	exempt := map[string]string{"internal/super/control -> internal/super/httpapi": "test exemption"}
	problems, err = checkLayers(root, packageLayers, exempt)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 7 {
		t.Errorf("exemption not applied, got %d problems:\n%s", len(problems), strings.Join(problems, "\n"))
	}
}
