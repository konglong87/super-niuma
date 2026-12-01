package taskflow

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// taskflow reaches storage, bots, dispatch and wiring only through its own
// interfaces: it may import the standard library and kernel packages, nothing else.
func TestImportsStayInKernel(t *testing.T) {
	kernel := map[string]bool{"control": true, "eventbus": true, "execution": true, "verification": true, "workorder": true, "artifact": true, "task": true}
	const prefix = "github.com/konglong87/super-niuma/internal/super/"
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case strings.HasPrefix(path, prefix):
				if !kernel[strings.SplitN(strings.TrimPrefix(path, prefix), "/", 2)[0]] {
					t.Errorf("%s imports non-kernel %s", f, path)
				}
			case strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
				t.Errorf("%s imports third-party %s", f, path)
			}
		}
	}
}
