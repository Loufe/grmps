package endpoint

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
)

type OCRSupport struct {
	Available  bool     `json:"available"`
	Languages  []string `json:"languages"`
	APIVersion string   `json:"api_version"`
}

func DiscoverOCR(ctx context.Context, client *gramps.Client) (OCRSupport, error) {
	metadata, err := ServerMetadata(ctx, client)
	if err != nil {
		return OCRSupport{}, err
	}
	server := metadata.Obj("server")
	available, ok := server["ocr"].(bool)
	if !ok {
		return OCRSupport{}, errors.New("server does not advertise OCR capability; inspect status and its API version")
	}
	support := OCRSupport{Available: available, Languages: make([]string, 0), APIVersion: metadata.Obj("gramps_webapi").Str("version")}
	if values, ok := server["ocr_languages"].([]any); ok {
		for _, value := range values {
			language, ok := value.(string)
			if !ok || language == "" {
				return support, errors.New("server returned invalid OCR language discovery")
			}
			support.Languages = append(support.Languages, language)
		}
	} else if available {
		return support, errors.New("server advertises OCR without its supported languages")
	}
	return support, nil
}

func (support OCRSupport) ValidateLanguage(value string) error {
	if !support.Available {
		return fault.InvalidInput(fmt.Errorf("OCR is unavailable on this server (API %s)", support.APIVersion))
	}
	seen := make(map[string]bool)
	for _, language := range strings.Split(value, "+") {
		if language == "" || seen[language] {
			return fault.InvalidInput(errors.New("OCR language must contain distinct language codes separated by +"))
		}
		if !slices.Contains(support.Languages, language) {
			return fault.InvalidInput(fmt.Errorf("OCR language %q is unavailable; discover installed languages with media ocr languages", language))
		}
		seen[language] = true
	}
	return nil
}
