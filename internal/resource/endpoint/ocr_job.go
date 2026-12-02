package endpoint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// OCROptions selects an image and native recognition settings.
type OCROptions struct {
	Ref, Language, Format string
	job.NativeOptions
}

// OCRFormats lists the native recognition formats accepted by OCR.
func OCRFormats() []string {
	return []string{"string", "hocr", "boxes", "data"}
}

// Validate checks recognition options without reading the session or server.
func (options OCROptions) Validate() error {
	if options.Language == "" {
		return errors.New("OCR language is required")
	}
	return options.NativeOptions.Validate()
}

// OCRResult is a recognition's receipt: the image, the language and format, the job and its last state, then the result inline or the bytes written for it.
type OCRResult struct {
	Handle   string  `json:"handle"`
	GrampsID string  `json:"gramps_id"`
	Checksum string  `json:"checksum"`
	Language string  `json:"language"`
	Format   string  `json:"ocr_format"`
	JobID    string  `json:"job_id,omitempty"`
	State    string  `json:"state,omitempty"`
	Complete bool    `json:"complete"`
	Text     *string `json:"text,omitempty"`
	HOCR     *string `json:"hocr,omitempty"`
	Data     any     `json:"data,omitempty"`
	Bytes    *int    `json:"bytes,omitempty"`
}

// OCR dispatches recognition once, optionally waits, and verifies that the image
// original is unchanged before returning text or structured data. A writer
// implies waiting and receives the exact result instead of including it inline.
// Errors after dispatch retain any known job ID and last observed state. OCR
// results do not identify the analysed original (server gap: no read
// snapshots).
func OCR(ctx context.Context, client *gramps.Client, options OCROptions, writer io.Writer) (*OCRResult, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, options.MaxWait)
	defer cancel()
	support, err := DiscoverOCR(ctx, client)
	if err != nil {
		return nil, err
	}
	if err := support.ValidateLanguage(options.Language); err != nil {
		return nil, err
	}
	record, err := resource.NewLookup(client).Find(ctx, resource.Media, options.Ref)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(record.Str("mime"), "image/") {
		return nil, errors.New("native OCR requires an image original")
	}
	result := &OCRResult{Handle: record.Str("handle"), GrampsID: record.Str("gramps_id"), Checksum: record.Str("checksum"), Language: options.Language, Format: options.Format}
	request := gramps.Request{Method: "POST", Path: "media/" + url.PathEscape(record.Str("handle")) + "/ocr", Query: url.Values{"lang": {options.Language}, "format": {options.Format}}}
	response, err := client.Do(ctx, request)
	if err != nil {
		return result, fmt.Errorf("OCR dispatch failed; inspect server-job list before repeating if the response was lost: %w", err)
	}
	var value any
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if contentType == "application/json" {
		if err := jsoninput.DecodeStrict(response.Body, &value); err != nil {
			return result, fmt.Errorf("invalid OCR dispatch response; inspect server-job list before repeating: %w", err)
		}
	} else {
		value = string(response.Body)
	}
	parsed, err := job.ParseNativeValue(request, value)
	if err != nil {
		return result, err
	}
	if !parsed.Complete {
		result.JobID, result.State = parsed.JobID, string(job.Pending)
		if !options.Wait && writer == nil {
			return result, nil
		}
		parsed, err = (job.Runtime{Client: client, PollInterval: options.PollInterval}).Await(ctx, parsed, options.MaxWait)
		result.State = string(parsed.State())
		if err != nil {
			return result, err
		}
	}
	current, err := resource.Stored(ctx, client, resource.Media, record.Str("handle"))
	if err != nil {
		return result, fmt.Errorf("OCR finished but original verification failed: %w", err)
	}
	if current.Str("checksum") != record.Str("checksum") || current.Str("path") != record.Str("path") || current.Str("mime") != record.Str("mime") {
		return result, fault.Conflict(errors.New("media original changed while OCR ran; inspect the job result before recognizing the current original"))
	}
	output, err := ocrOutput(result, parsed.Result, options.Format)
	if err != nil {
		return result, err
	}
	result.State, result.Complete = string(job.Success), true
	if writer != nil {
		written, err := writer.Write(output)
		if err == nil && written != len(output) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return result, err
		}
		size := len(output)
		result.Text, result.HOCR, result.Data, result.Bytes = nil, nil, nil, &size
	}
	return result, nil
}

// ocrOutput retains the native result inline and encodes the exact writer output.
func ocrOutput(result *OCRResult, value any, format string) ([]byte, error) {
	var output []byte
	if format == "string" || format == "hocr" {
		text, ok := value.(string)
		if !ok {
			return nil, errors.New("OCR completed without the expected text result")
		}
		output = []byte(text)
		if format == "string" {
			result.Text = &text
		} else {
			result.HOCR = &text
		}
	} else {
		if _, ok := value.(map[string]any); !ok {
			return nil, errors.New("OCR completed without the expected structured result")
		}
		var err error
		output, err = resource.Encode(value)
		if err != nil {
			return nil, err
		}
		result.Data = value
	}
	return output, nil
}
