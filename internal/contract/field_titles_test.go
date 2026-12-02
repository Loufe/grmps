package contract_test

import (
	"bytes"
	"errors"
	"testing"
)

func TestPinnedNativeFieldTitlesRegeneration(t *testing.T) {
	requireContract(t)
	checkGenerated(t, "../../scripts/generate-field-titles.py", "../resource/schema/field_titles.json", func(embedded, generated []byte) error {
		if !bytes.Equal(embedded, generated) {
			return errors.New("native field titles differ from internal/resource/schema/field_titles.json; regenerate with make schemas")
		}
		return nil
	})
}
