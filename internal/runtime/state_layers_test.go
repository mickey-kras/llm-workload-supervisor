package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModelHasStateLayers(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		want   bool
	}{
		"no config":           {"", false},
		"invalid config":      {"{", false},
		"dense":               {`{"model_type":"llama","num_hidden_layers":32}`, false},
		"sliding window":      {`{"layer_types":["sliding_attention","full_attention"]}`, false},
		"linear attention":    {`{"text_config":{"layer_types":["full_attention","linear_attention"]}}`, true},
		"mamba keys":          {`{"mamba_d_state":128}`, true},
		"ssm keys":            {`{"text_config":{"ssm_state_size":16}}`, true},
		"mamba layer":         {`{"layer_types":["attention","mamba"]}`, true},
		"text config wins":    {`{"mamba_d_state":1,"text_config":{"model_type":"llama"}}`, false},
		"layer types not set": {`{"layer_types":"full_attention"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := ModelHasStateLayers(dir); got != tc.want {
				t.Fatalf("ModelHasStateLayers = %v; want %v", got, tc.want)
			}
		})
	}
}
