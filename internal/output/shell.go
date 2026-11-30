package output

import (
	"strconv"
	"strings"
	"unicode"
)

// ShellWord renders one shell argument on a single line.
func ShellWord(word string) string {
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
