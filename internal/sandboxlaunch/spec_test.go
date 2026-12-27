package sandboxlaunch

import (
	"reflect"
	"testing"
)

func fixtureSpec() Spec {
	return Spec{
		Model: "/models/qwen", Writable: []string{"/run/user/1000/lws-a", "/home/u/.cache/lws-a"},
		View:    []ViewFile{{"config.json", "config.json"}, {"tokenizer.json", "tokenizer-compat/tokenizer.json"}},
		Command: []string{"/opt/vllm", "serve", "--", "/run/user/1000/lws-a/model"},
	}
}

func TestParseReadsWhatArgsWrites(t *testing.T) {
	want := fixtureSpec()
	got, err := Parse(append(want.Args(), want.Command...))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse(Args) = %+v, %v", got, err)
	}
}

func TestParseRefusesUnsafeArguments(t *testing.T) {
	const model, writable = "--model=/m", "--writable=/w"
	for name, args := range map[string][]string{
		"no command separator": {model, writable, "/opt/vllm"},
		"no command":           {model, writable, "--"},
		"relative command":     {model, writable, "--", "vllm"},
		"no model":             {writable, "--", "/opt/vllm"},
		"no writable":          {model, "--", "/opt/vllm"},
		"second model":         {model, "--model=/n", writable, "--", "/opt/vllm"},
		"relative model":       {"--model=m", writable, "--", "/opt/vllm"},
		"root is writable":     {model, "--writable=/", "--", "/opt/vllm"},
		"path is not clean":    {model, "--writable=/w/../etc", "--", "/opt/vllm"},
		"view with directory":  {model, writable, "--view=a/b", "--", "/opt/vllm"},
		"view of parent":       {model, writable, "--view=..", "--", "/opt/vllm"},
		"view of itself":       {model, writable, "--view=.", "--", "/opt/vllm"},
		"source outside":       {model, writable, "--view=a=../b", "--", "/opt/vllm"},
		"absolute source":      {model, writable, "--view=a=/etc/passwd", "--", "/opt/vllm"},
		"empty view":           {model, writable, "--view=", "--", "/opt/vllm"},
		"unknown option":       {model, writable, "--bind=/", "--", "/opt/vllm"},
		"model in writable":    {"--model=/w/m", writable, "--", "/opt/vllm"},
		"writable in model":    {model, "--writable=/m/w", "--", "/opt/vllm"},
		"writable twice":       {model, writable, writable, "--", "/opt/vllm"},
		"system directory":     {model, "--writable=/proc/x", "--", "/opt/vllm"},
	} {
		if spec, err := Parse(args); err == nil {
			t.Errorf("%s: accepted as %+v", name, spec)
		}
	}
}
