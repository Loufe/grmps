package job

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// NativeResponse distinguishes an existing asynchronous job from a finished
// synchronous result. It never starts or repeats a request.
type NativeResponse struct {
	JobID     string
	Result    any
	Complete  bool
	JobStatus map[string]any
	// readOnly marks a job queued by a request that changes neither the tree
	// nor its settings, which a lost job's error reports.
	readOnly bool
}

// State is SUCCESS for a complete response, otherwise the last observed job
// state, or PENDING before the first observation.
func (r NativeResponse) State() State {
	if r.Complete {
		return Success
	}
	if state := text(r.JobStatus, "state"); state != "" {
		return State(state)
	}
	return Pending
}

// Lost reports a job last observed as lost, like Status.Lost.
func (r NativeResponse) Lost() bool { return lost(r.JobStatus) }

// ParseNativeResponse parses the body of the response to request.
func ParseNativeResponse(request gramps.Request, body []byte) (NativeResponse, error) {
	var result any
	if err := jsoninput.DecodeStrict(body, &result); err != nil {
		return NativeResponse{}, fmt.Errorf("invalid native operation response; inspect native jobs before repeating: %w", err)
	}
	return ParseNativeValue(request, result)
}

// ParseNativeValue handles an already decoded response to request, including
// non-JSON text from OCR. A synchronous null is valid here; callers decide
// whether their operation requires a usable result. Only the native task.id
// envelope queues a job.
func ParseNativeValue(request gramps.Request, result any) (NativeResponse, error) {
	if object := nativeObject(result); object != nil {
		if task, present := object["task"]; present {
			id, ok := nativeObject(task)["id"].(string)
			if !ok || ValidateID(id) != nil {
				return NativeResponse{}, errors.New("native operation returned no usable job ID; inspect native jobs before repeating")
			}
			return NativeResponse{JobID: id, readOnly: request.ReadOnly()}, nil
		}
	}
	return NativeResponse{Result: result, Complete: true}, nil
}

// nativeObject returns a decoded JSON object, including one held in a named
// map type such as a record object.
func nativeObject(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	objectType := reflect.TypeFor[map[string]any]()
	if v := reflect.ValueOf(value); v.IsValid() && v.Kind() == reflect.Map && v.Type().ConvertibleTo(objectType) {
		return v.Convert(objectType).Interface().(map[string]any)
	}
	return nil
}

// ValidateID permits opaque native IDs that fit a single path segment and can
// be safely retained in output and recovery instructions.
func ValidateID(id string) error {
	if id == "" || id == "." || id == ".." || !utf8.ValidString(id) || strings.ContainsAny(id, "/\\") || strings.ContainsFunc(id, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) {
		return fault.InvalidInput(errors.New("a valid job ID is required"))
	}
	return nil
}
