// gennotices writes THIRD_PARTY_NOTICES from the license files of every
// package linked into the release command and from the attribution comments
// of source adapted from other projects.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// The release targets in .goreleaser.yaml; some dependencies are linked on one platform only.
var targets = [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}}

const command = "./cmd/grmps"

// BoringCrypto's license covers a cgo object linked only with GOEXPERIMENT=boringcrypto, which releases never set.
const boringLicense = "src/crypto/internal/boring/LICENSE"

// Facts a module's license files do not state.
var remarks = map[string]string{
	"github.com/ncruces/go-sqlite3-wasm/v6": "Contains a machine translation of SQLite, which is in the public domain: https://sqlite.org/copyright.html",
}

type pkg struct {
	ImportPath string `json:"ImportPath"`
	Dir        string `json:"Dir"`
	Standard   bool   `json:"Standard"`
	Module     *struct {
		Path    string `json:"Path"`
		Version string `json:"Version"`
		Dir     string `json:"Dir"`
		Main    bool   `json:"Main"`
	} `json:"Module"`
}

type owner struct {
	name  string
	root  string
	files map[string][]byte // relative path -> content
}

func main() {
	output := flag.String("output", "THIRD_PARTY_NOTICES", "Notices file")
	check := flag.Bool("check", false, "Fail if the notices file is not current instead of writing it")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "gennotices takes no positional arguments")
		os.Exit(1)
	}
	data, err := generate()
	if err == nil {
		err = publish(*output, data, *check)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func publish(path string, data []byte, check bool) error {
	if !check {
		return os.WriteFile(path, data, 0644)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n")), data) {
		return fmt.Errorf("%s is not current; run make notices", path)
	}
	return nil
}

func generate() ([]byte, error) {
	goroot, err := goOutput(nil, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	goroot = filepath.Clean(strings.TrimSpace(goroot))
	owners := map[string]*owner{}
	for _, target := range targets {
		packages, err := listPackages(target)
		if err != nil {
			return nil, err
		}
		for _, p := range packages {
			if err := collect(owners, goroot, p); err != nil {
				return nil, err
			}
		}
	}
	adapted, err := adaptedSources(".")
	if err != nil {
		return nil, err
	}
	return render(owners, adapted)
}

func goOutput(env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func listPackages(target [2]string) ([]pkg, error) {
	out, err := goOutput([]string{"GOOS=" + target[0], "GOARCH=" + target[1], "CGO_ENABLED=0"}, "list", "-deps", "-json=ImportPath,Dir,Standard,Module", command)
	if err != nil {
		return nil, err
	}
	var packages []pkg
	decoder := json.NewDecoder(strings.NewReader(out))
	for {
		var p pkg
		if err := decoder.Decode(&p); errors.Is(err, io.EOF) {
			return packages, nil
		} else if err != nil {
			return nil, err
		}
		packages = append(packages, p)
	}
}

// collect records the license files in a package's directory and its parents up to the module or Go root.
func collect(owners map[string]*owner, goroot string, p pkg) error {
	var o *owner
	switch {
	case p.Standard:
		o = ownerFor(owners, "Go standard library", goroot)
	case p.Module != nil && p.Module.Main:
		return nil
	case p.Module != nil:
		o = ownerFor(owners, p.Module.Path+" "+p.Module.Version, p.Module.Dir)
	default:
		return fmt.Errorf("package %s has no module", p.ImportPath)
	}
	for dir := filepath.Clean(p.Dir); ; dir = filepath.Dir(dir) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !isLicense(entry.Name()) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			rel, err := filepath.Rel(o.root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if _, ok := o.files[rel]; ok {
				continue
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			o.files[rel] = normalize(content)
		}
		if dir == o.root || filepath.Dir(dir) == dir {
			return nil
		}
	}
}

func ownerFor(owners map[string]*owner, name, root string) *owner {
	if o, ok := owners[name]; ok {
		return o
	}
	o := &owner{name: name, root: filepath.Clean(root), files: map[string][]byte{}}
	owners[name] = o
	return o
}

func isLicense(name string) bool {
	upper := strings.ToUpper(name)
	for _, prefix := range []string{"LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS", "UNLICENSE"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func normalize(content []byte) []byte {
	content = bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	return append(bytes.TrimRight(content, "\n"), '\n')
}

// adaptedSources returns the attribution comments, those naming a copyright, in non-test Go sources.
func adaptedSources(root string) (map[string]string, error) {
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(entry.Name(), ".") || slices.Contains([]string{"testdata", "bin", "dist", "local", "vendor"}, entry.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.ToSlash(path) == "cmd/gennotices/main.go" {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if block := attribution(string(normalize(content))); block != "" {
			result[filepath.ToSlash(path)] = block
		}
		return nil
	})
	return result, err
}

func attribution(source string) string {
	var block []string
	for line := range strings.SplitSeq(source+"\n", "\n") {
		trimmed := strings.TrimSpace(line)
		if text, ok := strings.CutPrefix(trimmed, "//"); ok {
			block = append(block, strings.TrimPrefix(text, " "))
			continue
		}
		if slices.ContainsFunc(block, func(line string) bool { return strings.Contains(line, "Copyright") }) {
			return strings.Join(block, "\n") + "\n"
		}
		block = nil
	}
	return ""
}

func render(owners map[string]*owner, adapted map[string]string) ([]byte, error) {
	var b strings.Builder
	rule := strings.Repeat("=", 80) + "\n"
	b.WriteString("THIRD-PARTY NOTICES FOR GRMPS\n\n")
	b.WriteString("grmps is licensed under the GNU Affero General Public License, version 3 or\nlater; see LICENSE. Its release binaries include the third-party software\nlisted below, each under the license reproduced with it, and source code\nadapted from other projects with the attribution shown.\n\n")
	b.WriteString("Generated by make notices from the packages linked into " + command + " for\nevery release platform. Do not edit by hand.\n")
	std, ok := owners["Go standard library"]
	if !ok {
		return nil, errors.New("no standard library packages listed")
	}
	names := make([]string, 0, len(owners))
	for name := range owners {
		if name != std.name {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	for _, name := range append([]string{std.name}, names...) {
		o := owners[name]
		b.WriteString("\n" + rule + o.name + "\n")
		if o == std {
			b.WriteString("Including the golang.org/x packages it vendors, under the same license.\n")
		}
		if remark := remarks[strings.Fields(o.name)[0]]; remark != "" {
			b.WriteString(remark + "\n")
		}
		files := make([]string, 0, len(o.files))
		for file := range o.files {
			if o == std && (file == boringLicense || vendoredDuplicate(std, file)) {
				continue
			}
			files = append(files, file)
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("%s has no license file", o.name)
		}
		slices.Sort(files)
		for _, file := range files {
			b.WriteString("\n--- " + file + " ---\n\n")
			b.Write(o.files[file])
		}
	}
	paths := make([]string, 0, len(adapted))
	for path := range adapted {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	b.WriteString("\n" + rule + "Source code adapted from other projects\n")
	for _, path := range paths {
		b.WriteString("\n--- " + path + " ---\n\n" + adapted[path])
	}
	return []byte(b.String()), nil
}

// vendoredDuplicate reports a license file in the standard library's vendor tree identical to the root one.
func vendoredDuplicate(std *owner, file string) bool {
	if !strings.HasPrefix(file, "src/vendor/") {
		return false
	}
	root, ok := std.files[filepath.Base(file)]
	return ok && bytes.Equal(root, std.files[file])
}
