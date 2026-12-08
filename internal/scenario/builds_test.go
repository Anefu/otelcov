package scenario

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Anefu/otelcov/internal/plugintest"
)

// TestGoldenReportsAtEveryBuild runs every scenario again with all its
// collectors at each plugin build's own version, and compares the report
// with the same golden file (decision 80). The fixtures use none of the
// changes docs/collector-versions.md lists between the builds, so every
// build must answer the same; a difference means a change the review
// missed, or a fixture that now depends on one.
func TestGoldenReportsAtEveryBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every scenario once per plugin build")
	}
	for _, p := range plugintest.Plugins {
		version := strings.TrimPrefix(p.Name, "otelcov-plugin-otelcol-contrib-") + ".0"
		t.Run(version, func(t *testing.T) {
			for _, dir := range fixtures {
				at := filepath.Join(t.TempDir(), filepath.Base(dir))
				if n := copyAtVersion(t, dir, at, version); n == 0 {
					t.Fatalf("no collector versions found in %s's topology files", dir)
				}
				paths, err := filepath.Glob(filepath.Join(at, "scenarios", "*.yaml"))
				if err != nil || len(paths) == 0 {
					t.Fatalf("no scenarios found in %s: %v", at, err)
				}
				for _, path := range paths {
					golden(t, at, path)
				}
			}
		})
	}
}

// collectorVersion matches a collector's version in a topology file; the
// backends' versions (Mimir 3.x) don't match.
var collectorVersion = regexp.MustCompile(`(?m)^([ \t]+version:[ \t]*)0\.1\d\d\.\d+[ \t]*$`)

// copyAtVersion copies the fixture directory from to to, with every
// collector in its topology files at version. It returns how many
// collector versions it set.
func copyAtVersion(t *testing.T, from, to, version string) (n int) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), "topology") && strings.HasSuffix(d.Name(), ".yaml") {
			n += len(collectorVersion.FindAllIndex(data, -1))
			data = collectorVersion.ReplaceAll(data, []byte("${1}"+version))
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
