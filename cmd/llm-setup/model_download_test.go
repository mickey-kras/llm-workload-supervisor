package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/setup"
)

func TestModelDownloadActionWritesProgressThenTheResult(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = version ]; then echo 1.4.0; exit 0; fi\nmkdir -p \"$6\" && printf '{}' > \"$6/config.json\" && sleep 1.3\n"
	if err := os.WriteFile(filepath.Join(bin, "hf"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	actions := setupActions{home: func() (string, error) { return home, nil }, euid: func() int { return 1000 }}
	input := `{"version":1,"model":"org/model","folder":"` + root + `","executable":"` + filepath.Join(bin, "vllm") + `","progress":true}`
	var out bytes.Buffer
	if err := actions.run([]string{"model-download"}, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], `{"progress":{"bytes":2,"files":1}}`) {
		t.Fatalf("output = %s", out.String())
	}
	var result setup.ModelDownload
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil || result.Model != filepath.Join(root, "model") || len(result.Models) != 1 {
		t.Fatalf("result = %s, %v", lines[len(lines)-1], err)
	}
	out.Reset()
	if err := actions.run([]string{"model-download"}, strings.NewReader(strings.Replace(input, `,"progress":true`, "", 1)), &out); err != nil || strings.Contains(out.String(), "progress") {
		t.Fatalf("output without progress = %s, %v", out.String(), err)
	}
	for name, bad := range map[string]string{"unknown field": `{"version":1,"model":"org/model","folder":"` + root + `","other":1}`, "bad name": `{"version":1,"model":"model","folder":"` + root + `"}`} {
		if err := actions.run([]string{"model-download"}, strings.NewReader(bad), &bytes.Buffer{}); err == nil {
			t.Errorf("%s: request was accepted", name)
		}
	}
	actions.euid = func() int { return 0 }
	if err := actions.run([]string{"model-download"}, strings.NewReader(input), &bytes.Buffer{}); err == nil {
		t.Fatal("model-download ran as root")
	}
}
