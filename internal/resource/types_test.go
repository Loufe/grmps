package resource

import (
	"encoding/json"
	"testing"
)

type typeHolder struct {
	Type Type `json:"Type"`
}

func TestTypesSaveTheirAPINameAndRefuseOtherNames(t *testing.T) {
	for _, kind := range Types {
		data, err := json.Marshal(typeHolder{kind})
		if err != nil || string(data) != `{"Type":"`+kind.Name+`"}` {
			t.Fatalf("%s saved as %s %v", kind, data, err)
		}
		var saved typeHolder
		if err := json.Unmarshal(data, &saved); err != nil || saved.Type != kind {
			t.Fatalf("%s read back as %v %v", kind, saved.Type, err)
		}
	}
	for _, name := range []string{"person", "note", "Person", "", "unknown"} {
		var saved typeHolder
		if err := json.Unmarshal([]byte(`{"Type":"`+name+`"}`), &saved); err == nil {
			t.Fatalf("saved type %q accepted as %v", name, saved.Type)
		}
	}
}
