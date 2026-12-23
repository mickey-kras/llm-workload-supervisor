package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/setup"
)

func TestModelLibraryActionListsAndStoresTheFolder(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	actions := setupActions{home: func() (string, error) { return home, nil }, euid: func() int { return 1000 }}
	var out bytes.Buffer
	if err := actions.run([]string{"model-library"}, strings.NewReader(`{"version":1,"folder":"`+root+`"}`), &out); err != nil {
		t.Fatal(err)
	}
	var result setup.ModelLibrary
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Folder != root || result.Models == nil {
		t.Fatalf("model-library = %s, %v", out.String(), err)
	}
	for name, input := range map[string]string{"unknown field": `{"version":1,"folder":"` + root + `","other":1}`, "bad folder": `{"version":1,"folder":"models"}`} {
		if err := actions.run([]string{"model-library"}, strings.NewReader(input), &bytes.Buffer{}); err == nil {
			t.Errorf("%s: request was accepted", name)
		}
	}
	actions.euid = func() int { return 0 }
	if err := actions.run([]string{"model-library"}, strings.NewReader(`{"version":1,"folder":"`+root+`"}`), &bytes.Buffer{}); err == nil {
		t.Fatal("model-library ran as root")
	}
}
