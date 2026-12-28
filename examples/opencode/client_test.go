package opencode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

const (
	clientURL        = "http://127.0.0.1:8787"
	clientModel      = "supervised/coder"
	profileModel     = "local-coder"
	clientCredential = "{env:LWS_GATEWAY_TOKEN}"
)

type rule struct{ Action, Resource, Effect string }

func TestOpenCodeProfiles(t *testing.T) {
	for _, file := range []string{"read-only.json", "editable.json"} {
		t.Run(file, func(t *testing.T) { clientProfile(t, file) })
	}
}

// Check the exact grants before providing any client credential, including
// when a manual run selects just TestOpenCodeLive.
func clientProfile(t *testing.T, file string) []byte {
	t.Helper()
	grants := []rule{{"read", "fixture.txt", "allow"}}
	if file == "editable.json" {
		grants = []rule{{"edit", "answer.go", "allow"}, {"read", "answer.go", "allow"}, {"read", "answer_test.go", "allow"}, {"shell", "go test ./...", "allow"}}
	}
	var p struct {
		Model     string
		Providers map[string]struct {
			Package  string
			Settings struct {
				BaseURL, APIKey                      string
				HeaderTimeout, ChunkTimeout, Timeout int
			}
			Models map[string]struct {
				ModelID      string
				Limit        struct{ Context, Output int }
				Capabilities struct {
					Tools         bool
					Input, Output []string
				}
			}
		}
		Agents                map[string]struct{ Model string }
		Plugins               []string
		Warming               bool
		Compaction            struct{ Background *bool }
		Policies, Permissions []rule
	}
	data, err := os.ReadFile(file)
	if err != nil || strictjson.DecodeLimited(bytes.NewReader(data), 16384, &p) != nil {
		t.Fatal("invalid OpenCode profile")
	}
	provider := p.Providers["supervised"]
	s, m := provider.Settings, provider.Models["coder"]
	if len(p.Providers) != 1 || provider.Package != "@opencode/ai/providers/openai-compatible" ||
		s.BaseURL != clientURL+"/v1" || s.APIKey != clientCredential || s.HeaderTimeout != 300000 || s.ChunkTimeout != 60000 || s.Timeout != 600000 ||
		len(provider.Models) != 1 || p.Model != clientModel || m.ModelID != profileModel || !m.Capabilities.Tools ||
		!slices.Equal(m.Capabilities.Input, []string{"text"}) || !slices.Equal(m.Capabilities.Output, []string{"text"}) ||
		m.Limit.Context != 32768 || m.Limit.Output != 4096 {
		t.Fatal("unexpected model or gateway settings")
	}
	if len(p.Agents) != 3 || p.Agents["title"].Model != clientModel || p.Agents["summary"].Model != clientModel ||
		p.Agents["compaction"].Model != clientModel || p.Warming || p.Compaction.Background == nil || *p.Compaction.Background ||
		!slices.Equal(p.Plugins, []string{"-opencode.provider.vllm", "-opencode.provider.lmstudio", "-opencode.provider.ollama"}) {
		t.Fatal("unexpected auxiliary model, plugin or background activity")
	}
	policies := []rule{{"provider.use", "*", "deny"}, {"provider.use", "supervised", "allow"}}
	for _, action := range []string{"mcp.use", "plugin.use", "skill.use", "websearch.use", "tool.use"} {
		policies = append(policies, rule{action, "*", "deny"})
	}
	for _, g := range grants {
		policies = append(policies, rule{"tool.use", g.Action + ":" + g.Resource, "allow"})
	}
	if !slices.Equal(p.Policies, policies) || !slices.Equal(p.Permissions, append([]rule{{"*", "*", "deny"}}, grants...)) {
		t.Fatal("profile has unexpected permissions or policy order")
	}
	return data
}

type clientStep struct{ tool, args, result string }

// Serve buffered model responses. The gateway owns validation and SSE framing.
func scriptedModel(t *testing.T, steps []clientStep, answer string) http.Handler {
	var calls atomic.Int32
	t.Cleanup(func() {
		if int(calls.Load()) != len(steps)+1 {
			t.Error("unexpected number of model requests")
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		var turn chatTurn
		if i > len(steps) || json.NewDecoder(r.Body).Decode(&turn) != nil || turn.Stream || turn.Model != modelID || turn.MaxTokens != 4096 || len(turn.Messages) == 0 {
			t.Error("unexpected model request")
			reject(w, 400)
			return
		}
		if i > 0 {
			var last struct {
				Role, Content string
				ID            string `json:"tool_call_id"`
			}
			if json.Unmarshal(turn.Messages[len(turn.Messages)-1], &last) != nil || last.Role != "tool" ||
				last.ID != fmt.Sprintf("call_%d", i) || !strings.Contains(last.Content, steps[i-1].result) {
				t.Errorf("missing or incorrect result for tool %d", i)
				reject(w, 400)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if i == len(steps) {
			_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, modelID, answer)
			return
		}
		_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, modelID, i+1, steps[i].tool, steps[i].args)
	})
}

func TestOpenCodeCLI(t *testing.T) {
	if os.Getenv("LWS_OPENCODE_BIN") == "" {
		t.Skip("set LWS_OPENCODE_BIN to a verified OpenCode v2.6.7 binary")
	}
	t.Run("read", func(t *testing.T) { runClient(t, false, false) })
	t.Run("edit", func(t *testing.T) { runClient(t, true, false) })
}

func TestOpenCodeLive(t *testing.T) {
	if os.Getenv("LWS_OPENCODE_LIVE") != "1" {
		t.Skip("manual read-only GPU qualification")
	}
	runClient(t, false, true)
}

func TestOpenCodeLiveEdit(t *testing.T) {
	if os.Getenv("LWS_OPENCODE_LIVE") != "1" || os.Getenv("LWS_EDIT_FIXTURE_FILE") == "" {
		t.Skip("requires a separate disposable edit credential on both peers")
	}
	runClient(t, true, true)
}

// clientTask is one exercise: a profile, a prompt and the expected work.
type clientTask struct {
	profile, prompt, answer string
	files                   map[string]string
	steps                   []clientStep
}

func readTask() clientTask {
	word := uuid.NewString()
	return clientTask{
		profile: "read-only.json", prompt: "Call read once with only path fixture.txt. Reply with exactly the file contents.", answer: word,
		files: map[string]string{"fixture.txt": word + "\n"},
		steps: []clientStep{{"read", `{"path":"fixture.txt"}`, word}},
	}
}

func editTask() clientTask {
	return clientTask{
		profile: "editable.json", answer: "PASS",
		prompt: "Read answer.go once with only path. Use edit once to replace return 41 with return 42. Run go test ./... with shell using only command. If it passes, reply with only PASS.",
		files: map[string]string{
			"go.mod":    "module test.local/fixture\n\ngo 1.27.5\n",
			"answer.go": "package fixture\n\nfunc Answer() int { return 41 }\n",
			"answer_test.go": `package fixture
import (
 "os"
 "testing"
)
func TestAnswer(t *testing.T) {
	if os.Getenv("LWS_GATEWAY_TOKEN") != "" { t.Fatal("unexpected credential") }
	if Answer() != 42 { t.Fatal("wrong answer") }
}
`,
		},
		steps: []clientStep{
			{"read", `{"path":"answer.go"}`, "return 41"},
			{"edit", `{"path":"answer.go","oldString":"return 41","newString":"return 42"}`, "Edited answer.go"},
			{"shell", `{"command":"go test ./..."}`, "ok  \ttest.local/fixture"},
		},
	}
}

func (task clientTask) write(t *testing.T, dir string) {
	t.Helper()
	for name, contents := range task.files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func (task clientTask) checkWorkspace(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != len(task.files)+1 || entries[0].Name() != ".git" || !entries[0].IsDir() {
		t.Fatal("unexpected workspace files")
	}
	for name, content := range task.files {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != content {
			t.Fatalf("unexpected change to %s", name)
		}
	}
}

// liveCredential reads the private client key. An edit needs a separate,
// disposable key.
func liveCredential(t *testing.T, edit bool) string {
	t.Helper()
	token := privateKey(os.Getenv("LWS_CLIENT_FILE"))
	if token == "" {
		t.Fatal("live use requires a private client credential")
	}
	if !edit {
		return token
	}
	disposable := privateKey(os.Getenv("LWS_EDIT_FIXTURE_FILE"))
	if disposable == "" || disposable == token {
		t.Fatal("separate edit credential required")
	}
	return disposable
}

func goExecutable(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil || !filepath.IsAbs(goBin) {
		t.Fatal("an absolute Go executable is required")
	}
	return goBin
}

func requireFailingFixture(t *testing.T, test *exec.Cmd) {
	t.Helper()
	if out, err := test.Output(); err == nil || !bytes.Contains(out, []byte("wrong answer")) {
		t.Fatal("fixture did not fail for the expected reason")
	}
}

func runClient(t *testing.T, edit, live bool) {
	t.Helper()
	bin := os.Getenv("LWS_OPENCODE_BIN")
	if !filepath.IsAbs(bin) {
		t.Fatal("LWS_OPENCODE_BIN must be absolute")
	}
	home, dir := t.TempDir(), t.TempDir()
	task := readTask()
	if edit {
		task = editTask()
	}
	task.write(t, dir)
	config := clientProfile(t, task.profile)
	url, token := clientURL, ""
	// The profiles name the default model. A run names the served model.
	config = bytes.Replace(config, fmt.Appendf(nil, `"modelID": %q`, profileModel), fmt.Appendf(nil, `"modelID": %q`, modelID), 1)
	if !bytes.Contains(config, fmt.Appendf(nil, `"modelID": %q`, modelID)) {
		t.Fatal("the profile does not name the served model")
	}
	switch {
	case live:
		token = liveCredential(t, edit)
	case os.Getenv(modelURLVariable) != "":
		url, token = fixtureGateway(t, realModel(t))
	default:
		url, token = fixtureGateway(t, scriptedModel(t, task.steps, task.answer))
	}
	config = bytes.ReplaceAll(config, []byte(clientURL), []byte(url))
	configPath := filepath.Join(home, "opencode.json")
	goBin := goExecutable(t)
	env := []string{"HOME=" + home, "PATH=" + filepath.Dir(goBin) + ":/usr/bin:/bin",
		"GOTOOLCHAIN=local", "GOPROXY=off", "GOENV=off", "GOWORK=off", "GOCACHE=" + filepath.Join(home, "go-cache")}
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Minute)
	defer cancel()
	command := func(exe string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir, cmd.Env = dir, env
		cmd.WaitDelay = 3 * time.Second
		return cmd
	}
	if command("git", "init", "--quiet").Run() != nil {
		t.Fatal("could not initialize disposable Git repository")
	}
	if edit {
		// Shell tools inherit OpenCode's environment. Keep the disposable key
		// in a private temporary file outside the synthetic repository.
		config = bytes.ReplaceAll(config, []byte(clientCredential), []byte(token))
		requireFailingFixture(t, command(goBin, "test", "./..."))
	}
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		t.Fatal(err)
	}
	block := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected outbound request")
		reject(w, 403)
	}))
	defer block.Close()
	env = append(env, "OPENCODE_CONFIG="+configPath, "OPENCODE_DISABLE_MODELS_FETCH=1", "OPENCODE_DISABLE_FREE_MODELS=1",
		"OPENCODE_CONFIG_PROJECT_DISABLE=1", "OPENCODE_DISABLE_CLAUDE_CODE=1", "OPENCODE_DISABLE_AUTOUPDATE=1",
		"HTTP_PROXY="+block.URL, "HTTPS_PROXY="+block.URL, "NO_PROXY=127.0.0.1,localhost,::1", "CI=1")
	if out, err := command(bin, "--version").Output(); err != nil || strings.TrimSpace(string(out)) != "opencode v2.6.7" {
		t.Fatal("expected OpenCode v2.6.7")
	}
	if !edit {
		env = append(env, "LWS_GATEWAY_TOKEN="+token)
	}
	out, err := command(bin, "run", "--standalone", "--title", "Fixture", "--format", "json", task.prompt).Output()
	if err != nil || bytes.Contains(out, []byte(token)) {
		t.Fatal("client failed or emitted a credential")
	}
	checkClientEvents(t, out, task.steps, task.answer)
	if edit {
		task.files["answer.go"] = strings.Replace(task.files["answer.go"], "return 41", "return 42", 1)
	}
	task.checkWorkspace(t, dir)
	if edit && command(goBin, "test", "./...").Run() != nil {
		t.Fatal("edited fixture did not pass")
	}
}

func checkClientEvents(t *testing.T, out []byte, steps []clientStep, answer string) {
	t.Helper()
	seen := 0
	var response string
	for line := range bytes.Lines(out) {
		var ev struct {
			Type string
			Part struct {
				Tool, Text string
				State      struct{ Status string }
			}
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type == "error" {
			t.Fatal("invalid client event")
		}
		switch ev.Type {
		case "tool_use":
			if seen >= len(steps) || ev.Part.Tool != steps[seen].tool || ev.Part.State.Status != "completed" {
				t.Fatal("unexpected or failed tool")
			}
			seen++
			// A model can write a note beside a tool call. The answer
			// is the text after the last tool.
			response = ""
		case "text":
			response += ev.Part.Text
		}
	}
	if seen != len(steps) || strings.TrimSpace(response) != answer {
		t.Fatal("missing tool or incorrect final answer")
	}
}
