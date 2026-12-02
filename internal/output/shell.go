package output

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Flag is one --NAME=VALUE option of a printed command line.
type Flag struct{ Name, Value string }

// Command renders a runnable grmps command line, the form of every command
// printed for a person or assistant to run: the subcommand path, then its
// arguments and --NAME=VALUE flags, each value quoted as one shell word. When
// an argument starts with "-", the flags come first and "--" precedes the
// arguments, so none is read as a flag.
func Command(path string, flags []Flag, args ...string) string {
	words := []string{"grmps", path}
	special := slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-") })
	if !special {
		words = appendShellWords(words, args)
	}
	for _, flag := range flags {
		words = append(words, "--"+flag.Name+"="+shellWord(flag.Value))
	}
	if special {
		words = appendShellWords(append(words, "--"), args)
	}
	return strings.Join(words, " ")
}

func appendShellWords(words, args []string) []string {
	for _, arg := range args {
		words = append(words, shellWord(arg))
	}
	return words
}

// shellWord renders one shell argument on a single line.
func shellWord(word string) string {
	if strings.ContainsFunc(word, unicode.IsControl) {
		// ANSI-C quoting keeps an argument containing line breaks on one command line.
		quoted := strconv.Quote(word)
		return "$'" + strings.ReplaceAll(quoted[1:len(quoted)-1], "'", "\\'") + "'"
	}
	if word != "" && strings.IndexFunc(word, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:@+,", r)
	}) < 0 {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
}
