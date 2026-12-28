package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

// llamaModelList is the /v1/models response of llama-server build 11146.
const llamaModelList = `{"models":[{"name":"selected","model":"selected","modified_at":"","size":"","digest":"","type":"model","description":"","tags":[""],"capabilities":["completion"],"parameters":"","details":{"parent_model":"","format":"gguf","family":"","families":[""],"parameter_size":"","quantization_level":""}}],"object":"list","data":[{"id":"selected","aliases":["selected"],"tags":[],"object":"model","created":1798453948,"owned_by":"llamacpp","meta":{"vocab_type":2,"n_vocab":248320,"n_ctx":8192,"n_ctx_train":262144,"n_embd":5120,"n_params":27320697856,"size":22420004864,"ftype":"Q6_K"}}]}`

// llamaServer answers like llama-server: /health needs no key, each other
// route needs it, and /version does not exist.
func llamaServer(key string, paths *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.URL.Path)
		switch {
		case r.URL.Path == "/health":
			fmt.Fprint(w, `{"status":"ok"}`)
		case r.Header.Get("Authorization") != "Bearer "+key:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v1/models":
			fmt.Fprint(w, llamaModelList)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func llamaKeyFile(t *testing.T, name, key string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "model.env")
	if err := os.WriteFile(path, []byte(name+"="+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLlamaServerReadiness(t *testing.T) {
	key := strings.Repeat("l", 43)
	var paths []string
	server := llamaServer(key, &paths)
	defer server.Close()
	m := &SystemdManager{client: server.Client()}
	n := control.NativeModel{Runtime: control.RuntimeLlamaCpp, Model: "selected", Endpoint: server.URL, EnvironmentFile: llamaKeyFile(t, vllmkey.LlamaName, key)}
	if err := m.nativeReady(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(paths, " "); got != "/health /v1/models" {
		t.Fatalf("paths = %s", got)
	}

	other := n
	other.Model = "other"
	if err := m.nativeReady(context.Background(), other); !errors.Is(err, ErrModelIdentity) {
		t.Fatalf("another model name: %v", err)
	}
	wrongKey := n
	wrongKey.EnvironmentFile = llamaKeyFile(t, vllmkey.LlamaName, strings.Repeat("x", 43))
	if err := m.nativeReady(context.Background(), wrongKey); !errors.Is(err, ErrAPIKeyRejected) {
		t.Fatalf("a key that the server rejects: %v", err)
	}
	// The key file of vLLM would give llama-server no key.
	wrongVariable := n
	wrongVariable.EnvironmentFile = llamaKeyFile(t, vllmkey.Name, key)
	if err := m.nativeReady(context.Background(), wrongVariable); !errors.Is(err, vllmkey.ErrInvalid) {
		t.Fatalf("the key variable of vLLM: %v", err)
	}
}
