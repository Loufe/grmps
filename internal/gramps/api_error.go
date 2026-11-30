package gramps

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// APIError is an unsuccessful Gramps Web response.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Message    string
	// Fields holds the server's validation messages by dotted field path,
	// such as "query.pagesize", each in the server's order.
	Fields map[string][]string
	// LockHolder is the job holding the tree's lock when the server refuses
	// a task because another is running (api/tasks.py:143-160).
	LockHolder string
	// Note qualifies the failure, such as with a server version grmps is not
	// verified against.
	Note string
}

const maxAPIErrorBytes = 4096

func (e *APIError) Error() string {
	text := fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
	if e.LockHolder != "" {
		text += " (job " + e.LockHolder + " is running on this tree)"
	}
	if e.Note != "" {
		text += " (" + e.Note + ")"
	}
	return text
}

// Redacted keeps the status and the validation messages of non-credential
// fields, dropping free-form server text that could echo a credential sent in
// the query or body. Marshmallow field messages such as ranges, lengths and
// "Unknown field." are static and never quote the submitted value.
func (e *APIError) Redacted() *APIError {
	fields := withoutCredentials(e.Fields)
	return &APIError{StatusCode: e.StatusCode, Method: e.Method, Path: e.Path, Message: errorText(http.StatusText(e.StatusCode), fields), Fields: fields, LockHolder: e.LockHolder}
}

// lockHolder is the job a task_locked refusal names.
func lockHolder(data []byte) string {
	var refusal struct {
		Error struct {
			Type string `json:"type"`
			Task struct {
				ID string `json:"id"`
			} `json:"task"`
		} `json:"error"`
	}
	if jsoninput.Decode(data, &refusal) != nil || refusal.Error.Type != "task_locked" {
		return ""
	}
	return refusal.Error.Task.ID
}

// withoutCredentials keeps the messages of named fields whose path does not
// mention a credential.
func withoutCredentials(fields map[string][]string) map[string][]string {
	var kept map[string][]string
	for path, reasons := range fields {
		lower := strings.ToLower(path)
		if path == "" || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "jwt") || strings.Contains(lower, "secret") {
			continue
		}
		if kept == nil {
			kept = map[string][]string{}
		}
		kept[path] = reasons
	}
	return kept
}

// errorDetails reads the explanation and field validation messages Gramps Web
// returns. Its argument parser sends {"error": {"message", "messages"}}, where
// the message only strips punctuation from the messages, so the fields replace
// it; other errors carry "message", "error" or "errors", possibly nested in
// "error".
func errorDetails(data []byte) (string, map[string][]string) {
	var details struct {
		Message any `json:"message"`
		Error   any `json:"error"`
		Errors  any `json:"errors"`
	}
	if jsoninput.Decode(data, &details) != nil {
		return "", nil
	}
	if nested, ok := details.Error.(map[string]any); ok {
		details.Error = nested["message"]
		if details.Errors == nil {
			details.Errors = nested["errors"]
		}
		if details.Errors == nil {
			if fields := validationFields(nested["messages"]); len(fields) > 0 {
				details.Error, details.Errors = nil, nested["messages"]
			}
		}
	}
	for _, value := range []any{details.Message, details.Error} {
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text), validationFields(details.Errors)
		}
	}
	return "", validationFields(details.Errors)
}

// validationFields collects nonempty field messages by dotted path.
func validationFields(value any) map[string][]string {
	var fields map[string][]string
	var visit func(string, any)
	visit = func(path string, value any) {
		switch value := value.(type) {
		case string:
			if reason := strings.TrimSpace(value); reason != "" {
				if fields == nil {
					fields = map[string][]string{}
				}
				fields[path] = append(fields[path], reason)
			}
		case []any:
			for _, item := range value {
				visit(path, item)
			}
		case map[string]any:
			for key, item := range value {
				if path != "" {
					key = path + "." + key
				}
				visit(key, item)
			}
		}
	}
	visit("", value)
	return fields
}

// errorText appends field messages to a summary in path order. Keep error
// output small even when a server repeats long field paths across many reasons.
func errorText(summary string, fields map[string][]string) string {
	const maxDetails = 8
	parts := []string{}
	if summary != "" {
		parts = append(parts, summary)
	}
	details := 0
	for _, path := range slices.Sorted(maps.Keys(fields)) {
		for _, reason := range fields[path] {
			if details++; details > maxDetails {
				break
			}
			if path != "" {
				reason = path + ": " + reason
			}
			parts = append(parts, reason)
		}
	}
	if details > maxDetails {
		parts = append(parts, "additional validation details omitted")
	}
	message := strings.Join(parts, "; ")
	if len(message) > maxAPIErrorBytes {
		end := maxAPIErrorBytes - len("…")
		for !utf8.RuneStart(message[end]) {
			end--
		}
		message = message[:end] + "…"
	}
	return message
}
