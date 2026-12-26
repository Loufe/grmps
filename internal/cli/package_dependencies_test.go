package cli

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// allowedPackageImports follows the package ownership table in docs/architecture.md.
// Paths are relative to the module. Packages absent from this table have no
// allowed outgoing edges to other packages in the module.
var allowedPackageImports = map[string][]string{
	"cmd/gendocs": {"internal/cli"},
	"cmd/grmps":   {"internal/cli"},
	"internal/audit": {
		"internal/collection", "internal/dates", "internal/fault", "internal/gramps", "internal/identity", "internal/jsoninput",
		"internal/resource", "internal/resource/endpoint", "internal/resource/schema",
		"internal/output",
	},
	"internal/audit/repair": {
		"internal/audit", "internal/fault", "internal/gramps", "internal/planmodel", "internal/resource", "internal/write", "internal/write/reconcile",
	},
	"internal/backup": {
		"internal/atomicfile", "internal/fault", "internal/fileinput", "internal/gramps", "internal/job", "internal/observe", "internal/resource",
		"internal/output",
	},
	"internal/cli": {
		"internal/atomicfile", "internal/audit", "internal/audit/repair", "internal/backup", "internal/collection", "internal/collection/readers",
		"internal/connect", "internal/fault", "internal/fileinput", "internal/gazetteer", "internal/gramps", "internal/identity", "internal/importplan",
		"internal/job", "internal/jsoninput", "internal/mcpserver", "internal/nativecode", "internal/observe", "internal/output", "internal/planmodel", "internal/resource",
		"internal/resource/endpoint", "internal/resource/research", "internal/resource/schema", "internal/review",
		"internal/write", "internal/write/lock", "internal/write/media", "internal/write/merge", "internal/write/native",
		"internal/write/reconcile", "internal/write/settings",
	},
	"internal/collection": {
		"internal/dates", "internal/fileinput", "internal/gedcomdate", "internal/graph", "internal/identity", "internal/jsoninput", "internal/observe",
		"internal/output",
	},
	"internal/collection/gedcom":    {"internal/collection", "internal/fileinput", "internal/identity"},
	"internal/collection/grampsxml": {"internal/collection", "internal/dates", "internal/fileinput", "internal/identity"},
	"internal/collection/readers": {
		"internal/collection", "internal/collection/gedcom", "internal/collection/grampsxml", "internal/collection/rootsmagic", "internal/fileinput",
	},
	"internal/collection/rootsmagic": {"internal/collection", "internal/fileinput", "internal/identity", "internal/observe"},
	"internal/fileinput":             {"internal/atomicfile"},
	"internal/config":                {"internal/atomicfile", "internal/fileinput", "internal/gramps", "internal/jsoninput"},
	"internal/connect":               {"internal/config", "internal/fault", "internal/gramps", "internal/planmodel", "internal/write", "internal/write/lock"},
	"internal/gazetteer":             {"internal/fault", "internal/output"},
	"internal/gedcomdate":            {"internal/dates"},
	"internal/gramps":                {"internal/jsoninput"},
	"internal/importplan": {
		"internal/collection", "internal/dates", "internal/fault", "internal/fileinput", "internal/gramps", "internal/identity",
		"internal/jsoninput", "internal/nativecode", "internal/planmodel", "internal/resource", "internal/resource/endpoint", "internal/resource/schema",
		"internal/output",
	},
	"internal/job":       {"internal/fault", "internal/gramps", "internal/jsoninput", "internal/observe", "internal/output"},
	"internal/output":    {"internal/dates", "internal/jsoninput", "internal/nativecode"},
	"internal/planmodel": {"internal/collection", "internal/fault", "internal/fileinput", "internal/jsoninput", "internal/resource", "internal/output"},
	"internal/resource": {
		"internal/dates", "internal/fault", "internal/fileinput", "internal/gramps", "internal/graph",
		"internal/identity", "internal/jsoninput", "internal/nativecode", "internal/observe", "internal/resource/schema",
		"internal/output",
	},
	"internal/resource/endpoint": {
		"internal/dates", "internal/fault", "internal/gramps", "internal/job", "internal/jsoninput", "internal/resource", "internal/resource/schema",
		"internal/output",
		"internal/planmodel",
	},
	"internal/resource/research":          {"internal/dates", "internal/fault", "internal/nativecode", "internal/resource", "internal/output"},
	"internal/resource/schema":            {"internal/dates", "internal/fault", "internal/jsoninput", "internal/nativecode", "internal/output"},
	"internal/stagedfile":                 {"internal/fault", "internal/fileinput", "internal/resource"},
	"internal/review":                     {"internal/audit", "internal/fault", "internal/gramps", "internal/nativecode", "internal/resource", "internal/output"},
	"internal/testutil/grampsconformance": {"internal/gramps", "internal/jsoninput", "internal/resource"},
	"internal/testutil/grampsfake": {
		"internal/gramps", "internal/jsoninput", "internal/resource", "internal/resource/endpoint", "internal/resource/schema", "internal/testutil/testcheck",
	},
	"internal/testutil/nativeimportfixture": {"internal/jsoninput", "internal/resource", "internal/testutil/testcheck"},
	"internal/testutil/rootsmagicfake":      {"internal/testutil/testcheck"},
	"internal/testutil/writetest":           {"internal/gramps", "internal/resource", "internal/resource/schema", "internal/testutil/grampsfake"},
	"internal/write": {
		"internal/collection", "internal/fault", "internal/gramps", "internal/identity", "internal/jsoninput", "internal/observe",
		"internal/planmodel", "internal/resource", "internal/resource/endpoint", "internal/resource/schema", "internal/write/lock",
		"internal/output",
	},
	"internal/write/lock": {"internal/atomicfile", "internal/fault", "internal/jsoninput", "internal/output"},
	"internal/write/media": {
		"internal/atomicfile", "internal/fault", "internal/fileinput", "internal/gramps", "internal/observe",
		"internal/planmodel", "internal/resource", "internal/resource/endpoint", "internal/stagedfile", "internal/write",
		"internal/output",
	},
	"internal/write/merge": {
		"internal/audit", "internal/fault", "internal/gramps", "internal/planmodel", "internal/resource",
		"internal/resource/endpoint", "internal/resource/schema", "internal/write",
		"internal/output",
	},
	"internal/write/native": {
		"internal/atomicfile", "internal/fault", "internal/fileinput", "internal/gramps", "internal/job", "internal/jsoninput",
		"internal/planmodel", "internal/resource", "internal/resource/endpoint", "internal/stagedfile", "internal/write", "internal/write/lock",
		"internal/output",
	},
	"internal/write/reconcile": {
		"internal/atomicfile", "internal/collection", "internal/fault", "internal/fileinput", "internal/gramps",
		"internal/importplan", "internal/jsoninput", "internal/observe", "internal/planmodel", "internal/resource",
		"internal/resource/endpoint", "internal/resource/schema", "internal/stagedfile", "internal/write", "internal/write/media", "internal/write/merge",
		"internal/output",
	},
	"internal/write/settings": {
		"internal/atomicfile", "internal/fault", "internal/fileinput", "internal/gramps", "internal/jsoninput",
		"internal/planmodel", "internal/resource", "internal/resource/endpoint", "internal/write",
		"internal/output",
	},
}

// Scan production sources on all platforms. Test files may import the layers
// they exercise and their test fixtures, including the CLI in native contracts.
func TestModulePackageLayers(t *testing.T) {
	t.Parallel()
	root := os.DirFS("../..")
	fset := token.NewFileSet()
	if err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return skipNonModuleDir(root, name, entry.Name())
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasPrefix(entry.Name(), "_") || strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		return checkPackageImports(t, root, fset, name)
	}); err != nil {
		t.Fatal(err)
	}
}

func skipNonModuleDir(root fs.FS, name, base string) error {
	if name == "." {
		return nil
	}
	if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") || base == "testdata" || base == "vendor" {
		return fs.SkipDir
	}
	if _, err := fs.Stat(root, path.Join(name, "go.mod")); err == nil {
		return fs.SkipDir
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func checkPackageImports(t *testing.T, root fs.FS, fset *token.FileSet, name string) error {
	t.Helper()
	const module = "github.com/Loufe/grmps"
	source, err := fs.ReadFile(root, name)
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(fset, name, source, parser.ImportsOnly)
	if err != nil {
		return err
	}
	from := path.Dir(name)
	for _, spec := range file.Imports {
		target, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return err
		}
		to, own := strings.CutPrefix(target, module+"/")
		if target == module {
			to, own = ".", true
		}
		if !own || slices.Contains(allowedPackageImports[from], to) {
			continue
		}
		t.Errorf("%s: package %s may not import %s", fset.Position(spec.Pos()), from, to)
	}
	return nil
}
