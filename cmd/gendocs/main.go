// gendocs renders the CLI command reference from the command help.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Loufe/grmps/internal/cli"
)

func main() {
	output := flag.String("output", "docs/cli.md", "Command reference file")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "gendocs takes no positional arguments")
		os.Exit(1)
	}
	if err := generate(*output, []byte(cli.CommandReference())); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
