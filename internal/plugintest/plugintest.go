// Package plugintest builds the stage plugins for tests that run scenarios.
package plugintest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Anefu/otelcov/internal/pluginhost"
)

// Plugin is a stage plugin command in this repository: its own module
// (decision 76), in cmd/<Name>.
type Plugin struct {
	Name string
	// Alone: the module is built on its own, outside go.work, so the
	// workspace doesn't raise its dependencies.
	Alone bool
}

// Plugins are the stage plugin commands in this repository.
var Plugins = []Plugin{
	{Name: "otelcov-plugin-otelcol-contrib-0.131", Alone: true},
	{Name: "otelcov-plugin-otelcol-contrib-0.134", Alone: true},
	{Name: "otelcov-plugin-otelcol-contrib-0.139"},
}

// Root is the repository's root directory.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// Build compiles the stage plugins into dir.
func Build(dir string) error {
	for _, p := range Plugins {
		out, err := filepath.Abs(filepath.Join(dir, p.Name))
		if err != nil {
			return err
		}
		cmd := exec.Command("go", "build", "-o", out, ".")
		cmd.Dir = filepath.Join(Root(), "cmd", p.Name)
		cmd.Env = os.Environ()
		if p.Alone {
			cmd.Env = append(cmd.Env, "GOWORK=off")
		}
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("building %s: %w\n%s", p.Name, err, b)
		}
	}
	return nil
}

// Main builds the plugins into a temporary directory, points
// $OTELCOV_PLUGINS at it, and runs the tests. Use it as TestMain.
func Main(m *testing.M) {
	dir, err := os.MkdirTemp("", "otelcov-plugins-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(dir)
		os.Exit(2)
	}
	os.Setenv(pluginhost.EnvDir, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
