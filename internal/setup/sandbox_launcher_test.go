package setup

import "testing"

func TestDiscoveryReadsTheCommandOfTheSandboxLauncher(t *testing.T) {
	show := func(command string) string {
		return "ExecStart={ path=/usr/bin/llm-sandbox-launch ; argv[]=/usr/bin/llm-sandbox-launch " + command + " ; ignore_errors=no ; }"
	}
	const options = "--model=/m --writable=/run/w --view=config.json -- "
	managed := show(options + "/opt/bin/vllm serve /run/w/model --served-model-name qwen")
	if app := appFromUnit(managed); app != "vllm" {
		t.Fatalf("application = %q", app)
	}
	if models := launchModels("vllm", managed); len(models) != 1 || models[0].ID != "/run/w/model" {
		t.Fatalf("models = %+v", models)
	}
	for _, command := range []string{options + "/opt/bin/other serve", options + "/opt/bin/vllm", "--check", "--model=/m -- /opt/bin/vllm serve /m"} {
		if app := appFromUnit(show(command)); app != "" {
			t.Errorf("%q is %q", command, app)
		}
	}
}
