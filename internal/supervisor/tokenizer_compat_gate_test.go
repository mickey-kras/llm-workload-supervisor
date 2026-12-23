package supervisor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
)

// compatCatalog is limitedCatalog whose vision launch has a model view,
// with the compatible tokenizer or without it.
func compatCatalog(compat bool) control.Catalog {
	catalog := limitedCatalog()
	catalog.Version = control.CatalogVersionModelView
	n := catalog.Profiles[len(catalog.Profiles)-1].NativeModel
	n.Owned.ModelFiles, n.Owned.TokenizerCompat = "chat_template.jinja model.safetensors", compat
	if compat {
		n.ChatTemplate = "/models/vision-q8/tokenizer-compat/chat_template.jinja"
	}
	return catalog
}

// The gate allows a result only for a launch with the same tokenizer
// choice.
func TestModelCheckGateNeedsTheSameTokenizerChoice(t *testing.T) {
	for name, tc := range map[string]struct {
		launch, result bool
		refused        string
	}{
		"both with the compatible tokenizer": {true, true, ""},
		"both without it":                    {false, false, ""},
		"only the launch":                    {true, false, "the launch uses the compatible tokenizer"},
		"only the result":                    {false, true, "the result uses the compatible tokenizer"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			c, r, s := limitedController(t, compatCatalog(tc.launch))
			if _, err := c.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			record, err := s.ModelCheck(ctx, "vision")
			if err != nil {
				t.Fatal(err)
			}
			digest := record.Files["model.safetensors"]
			record.Files = map[string]string{"chat_template.jinja": digest, "model.safetensors": digest}
			record.FileStats = map[string]modelcheck.FileStat{"chat_template.jinja": {Size: 1, Inode: 2}, "model.safetensors": {Size: 1, Inode: 1}}
			record.TokenizerCompat = tc.result
			if tc.result {
				record.CompatLeftOut = []string{"tokenization_qwen4.py", "tokenizer_config.json"}
			}
			if err := s.PutModelCheck(ctx, record); err != nil {
				t.Fatal(err)
			}
			r.calls = nil
			state, err := c.Switch(ctx, "vision", "test")
			if tc.refused == "" {
				if err != nil || state.ActiveWorkload != "vision" {
					t.Fatalf("switch = %+v, %v; want a launch", state, err)
				}
				return
			}
			if !errors.Is(err, modelcheck.ErrLaunchRefused) || !strings.Contains(err.Error(), tc.refused) || slices.Contains(r.calls, "start vision") {
				t.Fatalf("switch = %v, calls %v; want a refusal with %q", err, r.calls, tc.refused)
			}
		})
	}
}
