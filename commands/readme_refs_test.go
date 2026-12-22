package commands

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var docRefRE = regexp.MustCompile("`([^`]+)` \\(([a-z_/]+\\.(?:go|html)):(\\d+)\\)")

// The docs say where a limit or a behaviour comes from as `name` (file:line).
// This keeps those lines right when the code moves.
func TestDocReferencesPointAtTheCode(t *testing.T) {
	for _, doc := range []string{"README.md", "docs/preview-seek.md"} {
		raw, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(doc)))
		if err != nil {
			t.Fatal(err)
		}
		refs := docRefRE.FindAllStringSubmatch(string(raw), -1)
		if len(refs) < 5 {
			t.Fatalf("%s: only %d references found; did their form change?", doc, len(refs))
		}
		for _, m := range refs {
			src, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(m[2])))
			if err != nil {
				t.Errorf("%s: %v", doc, err)
				continue
			}
			lines := strings.Split(string(src), "\n")
			n, _ := strconv.Atoi(m[3])
			if n < 1 || n > len(lines) || !strings.Contains(lines[n-1], m[1]) {
				at := []string{}
				for i, l := range lines {
					if strings.Contains(l, m[1]) {
						at = append(at, strconv.Itoa(i+1))
					}
				}
				t.Errorf("%s: %s:%d does not hold %q (it is on line %s)", doc, m[2], n, m[1], strings.Join(at, ", "))
			}
		}
	}
}
