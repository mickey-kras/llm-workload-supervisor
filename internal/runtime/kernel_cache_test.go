package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// A model view launch with kernelCacheDirs points the Humming cache and
// temporary directories at the unit, after the earlier sandbox variables.
// The cache follows keepCache; the temporary directory stays in the runtime
// directory.
func TestOwnedKernelCacheDirsRenderAndParse(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, cacheRoot := filepath.Join(root, "run"), filepath.Join(root, "cache")
	t.Setenv("XDG_RUNTIME_DIR", runtimeRoot)
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	const dir = "lws-a5300679297dd25314e5f11f"
	for _, keep := range []bool{false, true} {
		p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, ModelFiles: viewFiles, KeepCache: keep, KernelCacheDirs: true})
		n := p.NativeModel
		if err := os.WriteFile(n.ChatTemplate, []byte("template"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := RenderOwnedUnit(p)
		if err != nil {
			t.Fatal(err)
		}
		unit := string(raw)
		cacheRootSpecifier := "%t/"
		if keep {
			cacheRootSpecifier = "%C/"
		}
		block := "Environment=TRITON_CACHE_DIR=" + cacheRootSpecifier + dir + "\nEnvironment=HUMMING_CACHE_DIR=" + cacheRootSpecifier + dir + "\nEnvironment=HUMMING_TMP_DIR=%t/" + dir + "\n"
		if !strings.Contains(unit, block) {
			t.Fatalf("keepCache %v: kernel cache variables missing or out of order:\n%s", keep, unit)
		}
		parsed, err := parseOwnedLaunchUnit(raw, *n)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range sandboxEnvironmentNames(true) {
			if want, _ := expectedSandboxValue(name, runtimeRoot, cacheRoot, dir, keep); parsed.environmentValues[name] != want {
				t.Errorf("keepCache %v: %s = %q, want %q", keep, name, parsed.environmentValues[name], want)
			}
		}
		// The loaded unit must carry the generated values, not edited ones.
		edited := strings.Replace(unit, "Environment=HUMMING_TMP_DIR=%t/"+dir+"\n", "Environment=HUMMING_TMP_DIR=/home/operator/.humming/tmp\n", 1)
		if _, err := parseOwnedLaunchUnit([]byte(edited), *n); !errors.Is(err, ErrLaunchUnsupported) {
			t.Fatalf("keepCache %v: edited HUMMING_TMP_DIR accepted: %v", keep, err)
		}
	}
}

// Without kernelCacheDirs a model view unit keeps its exact earlier bytes.
func TestOwnedKernelCacheDirsAbsentKeepsEarlierBytes(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model")
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: model, Port: 9100, ArtifactSandbox: true, ModelFiles: viewFiles})
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "HUMMING_") {
		t.Fatalf("unit without kernelCacheDirs names Humming:\n%s", raw)
	}
	if got := sandboxEnvironmentNames(false); len(got) != len(sandboxEnvironment) {
		t.Fatalf("sandbox variables without kernelCacheDirs = %v", got)
	}
	// The kernel library names never change the shared list.
	_ = sandboxEnvironmentNames(true)
	if len(sandboxEnvironment) != 8 || sandboxEnvironment[7] != "TRITON_CACHE_DIR" {
		t.Fatalf("shared sandbox variables changed: %v", sandboxEnvironment)
	}
}

func TestOwnedKernelCacheDirsNeedsAModelView(t *testing.T) {
	p := ownedRenderProfile("vllm", "vision", &control.OwnedLaunch{ModelPath: "/models/vision", Port: 9100, ArtifactSandbox: true, KernelCacheDirs: true})
	c := control.Catalog{Version: control.CatalogVersionModelView, Profiles: []control.WorkloadProfile{p}}
	if err := c.Validate(); err == nil {
		t.Fatal("kernelCacheDirs without a model view validated")
	}
}

func TestOwnedKernelCacheDirsBindingVerifies(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("XDG_CACHE_HOME", "/home/operator/.cache")
	m, _ := newOwnedFixtureWith(t, "http://127.0.0.1:9113", func(o *control.OwnedLaunch) {
		o.ArtifactSandbox, o.ModelFiles, o.KeepCache, o.KernelCacheDirs = true, viewFiles, true, true
	})
	if err := m.verifyNativeBinding(context.Background(), m.config.Catalog.Profiles[0]); err != nil {
		t.Fatalf("kernelCacheDirs binding = %v", err)
	}
}
