// Command notices writes the third-party notices shipped with otelcov's
// release binaries (decision 79): for every module linked into the given
// commands, on every given platform, its licence and NOTICE files, and the
// Go distribution's licence for the standard library. Modules under the
// Mozilla Public License 2.0 get a line saying where their source is.
//
//	go run ./dev/release/notices -o NOTICES.txt -platforms linux/amd64,darwin/arm64 \
//	    ./cmd/otelcov ./cmd/otelcov-plugin-otelcol-contrib-0.139 -alone ./cmd/otelcov-plugin-otelcol-contrib-0.134
//
// Commands after -alone are built outside the workspace (GOWORK=off). It
// reads modules from the module cache, so it needs them downloaded (not
// -mod=vendor). It fails when a module has no licence file.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// own is the prefix of otelcov's own modules, under its own licence.
const own = "github.com/Anefu/otelcov"

type module struct{ path, version, dir string }

func main() {
	out := flag.String("o", "", "output file (default stdout)")
	platforms := flag.String("platforms", "linux/amd64", "comma-separated GOOS/GOARCH pairs")
	flag.Parse()

	var cmds []struct {
		dir   string
		alone bool
	}
	alone := false
	for _, a := range flag.Args() {
		if a == "-alone" {
			alone = true
			continue
		}
		cmds = append(cmds, struct {
			dir   string
			alone bool
		}{a, alone})
	}
	if len(cmds) == 0 {
		fail(errors.New("no commands given"))
	}

	mods := map[string]module{}
	for _, p := range strings.Split(*platforms, ",") {
		goos, goarch, ok := strings.Cut(p, "/")
		if !ok {
			fail(fmt.Errorf("platform %q isn't GOOS/GOARCH", p))
		}
		for _, c := range cmds {
			if err := list(c.dir, c.alone, goos, goarch, mods); err != nil {
				fail(err)
			}
		}
	}

	var b bytes.Buffer
	b.WriteString("otelcov's release binaries contain code from the Go standard library and from the\n" +
		"modules below, each under its own licence, reproduced here with its NOTICE where it has one.\n" +
		"otelcov's own code is under the Apache License 2.0 (LICENSE).\n")
	goroot, err := goEnv("GOROOT")
	if err != nil {
		fail(err)
	}
	version, _ := goEnv("GOVERSION")
	if err := section(&b, "Go standard library "+version, goroot, true); err != nil {
		fail(err)
	}
	var missing []string
	for _, k := range sortedKeys(mods) {
		m := mods[k]
		if err := section(&b, m.path+" "+m.version, m.dir, false); err != nil {
			missing = append(missing, k)
		}
		if strings.Contains(lastSection(b.Bytes()), "Mozilla Public License") {
			fmt.Fprintf(&b, "\nSource code of this module: https://proxy.golang.org/%s/@v/%s.zip\n", escape(m.path), escape(m.version))
		}
	}
	if len(missing) > 0 {
		fail(fmt.Errorf("no licence file found for: %s", strings.Join(missing, ", ")))
	}
	if *out == "" {
		os.Stdout.Write(b.Bytes())
		return
	}
	if err := os.WriteFile(*out, b.Bytes(), 0o644); err != nil {
		fail(err)
	}
	fmt.Fprintf(os.Stderr, "%d modules\n", len(mods))
}

// list adds the modules a command links on a platform.
func list(dir string, alone bool, goos, goarch string, mods map[string]module) error {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{with .Replace}}\t{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "GOFLAGS=-mod=readonly")
	if alone {
		cmd.Env = append(cmd.Env, "GOWORK=off")
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list in %s (%s/%s): %w\n%s", dir, goos, goarch, err, stderr.String())
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) < 3 || strings.HasPrefix(f[0], own) {
			continue
		}
		m := module{path: f[0], version: f[1], dir: f[2]}
		if len(f) == 6 {
			// A replacement: its code is what's linked.
			m = module{path: f[3], version: f[4], dir: f[5]}
		}
		if m.dir == "" {
			return fmt.Errorf("%s %s isn't in the module cache (download modules first)", m.path, m.version)
		}
		mods[m.path+"@"+m.version] = m
	}
	return sc.Err()
}

// section appends a module's licence and notice files.
func section(b *bytes.Buffer, title, dir string, onlyLicense bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var files []string
	for _, e := range entries {
		n := strings.ToUpper(e.Name())
		if e.IsDir() {
			continue
		}
		if strings.HasPrefix(n, "LICENSE") || strings.HasPrefix(n, "LICENCE") || strings.HasPrefix(n, "COPYING") ||
			!onlyLicense && strings.HasPrefix(n, "NOTICE") {
			files = append(files, e.Name())
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("no licence file in %s", dir)
	}
	sort.Strings(files)
	fmt.Fprintf(b, "\n%s\n%s\n", strings.Repeat("=", 78), title)
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "\n--- %s\n\n%s\n", f, strings.TrimRight(string(data), "\n"))
	}
	return nil
}

func lastSection(b []byte) string {
	i := bytes.LastIndex(b, []byte(strings.Repeat("=", 78)))
	if i < 0 {
		return ""
	}
	return string(b[i:])
}

// escape is the module proxy's case encoding: an upper-case letter becomes
// "!" and the lower-case letter.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func goEnv(name string) (string, error) {
	out, err := exec.Command("go", "env", name).Output()
	return strings.TrimSpace(string(out)), err
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "notices:", err)
	os.Exit(1)
}
