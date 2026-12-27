package opencode_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/operator"
	"github.com/mickey-kras/llm-workload-supervisor/internal/proxy"
	"github.com/mickey-kras/llm-workload-supervisor/internal/store"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

func fixtureToken() string {
	var raw [32]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func codingStatus(state control.State, revision string) operator.Status {
	return operator.Status{
		Owner: state.Owner, DesiredWorkload: state.DesiredWorkload, ActiveWorkload: state.ActiveWorkload,
		Health: state.Health, Phase: state.Phase, Admission: state.Admission, ObservedAt: time.Now().UTC(),
		Expected: operator.Expected{
			Incarnation: state.LeaseFence.Incarnation, Version: strconv.FormatUint(state.Version, 10),
			Owner: state.Owner, ConfigurationRevision: revision,
		},
		Workloads: []operator.Workload{{ID: control.WorkloadIdle, Label: "Idle"}, {ID: "coding", Label: "Coding"}},
	}
}

// The operator and model are fixtures. The gateway, adapter, native proxy
// and durable admission/completion path run on loopback with fresh keys.
func fixtureGateway(t *testing.T, upstream http.Handler) (string, string) {
	t.Helper()
	dir := t.TempDir()
	env := filepath.Join(dir, "vllm.env")
	if err := vllmkey.Ensure(env); err != nil {
		t.Fatal(err)
	}
	key, err := vllmkey.Read(env)
	if err != nil {
		t.Fatal(err)
	}
	execution, completion, token := fixtureToken(), fixtureToken(), fixtureToken()
	var statusReads, activations, dispatched atomic.Int64
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatched.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get(proxy.ExecutionCredentialHeader) != "" || r.Header.Get(proxy.CompletionCredentialHeader) != "" {
			t.Error("incorrect credential at model boundary")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		for _, secret := range []string{token, execution, completion, key, r.Header.Get(proxy.DefaultRegistrationTokenHeader)} {
			if secret != "" && bytes.Contains(body, []byte(secret)) {
				t.Error("credential included in model input")
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// Reflect the model's headers to exercise the client-side boundary.
		w.Header().Set("Authorization", r.Header.Get("Authorization"))
		for _, name := range []string{proxy.DefaultRegistrationTokenHeader, proxy.DefaultRequestIDHeader, proxy.DefaultFenceIDHeader, proxy.DefaultFenceEpochHeader} {
			if r.Header.Get(name) == "" {
				t.Errorf("missing %s at model boundary", name)
			}
			w.Header().Set(name, r.Header.Get(name))
		}
		upstream.ServeHTTP(w, r)
	}))
	t.Cleanup(native.Close)
	dbPath := filepath.Join(dir, "state.db")
	db, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	catalog, err := db.ReplaceCatalog(t.Context(), "", control.Catalog{Version: 1, Profiles: []control.WorkloadProfile{{
		ID: "coding", Label: "Coding", Adapter: "systemd", Unit: "coding.service", Cgroup: "/user/coding", HealthURL: native.URL + "/health",
		NativeModel: &control.NativeModel{
			Runtime: "vllm", Instance: "local", Model: modelID, Endpoint: native.URL, EnvironmentFile: env,
			LaunchFile: filepath.Join(dir, "coding.service"), LaunchSHA256: strings.Repeat("a", 64),
			ChatTemplate: filepath.Join(dir, "chat_template.jinja"), ChatTemplateSHA256: strings.Repeat("b", 64),
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	state, err := db.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state.ActiveWorkload, state.DesiredWorkload = "coding", "coding"
	state.Health, state.Phase, state.Admission = control.HealthHealthy, control.PhaseStable, control.AdmissionOpen
	state, err = db.UpdateState(t.Context(), state.Version, state)
	if err != nil {
		t.Fatal(err)
	}
	b := broker{operator: func(_ context.Context, req operator.Request) operator.Response {
		status := codingStatus(state, catalog.Revision)
		res := operator.Response{ProtocolVersion: 1, RequestID: req.RequestID, Code: operator.OK, Status: &status}
		switch req.Action {
		case "status":
			statusReads.Add(1)
		case "activate-workload":
			if req.Expected == nil || *req.Expected != status.Expected || req.Target != "coding" {
				t.Error("activation did not match observed coding state")
				return operator.Response{}
			}
			activations.Add(1)
			res.Code = operator.Deferred
			res.LeaseFence = &operator.FenceResponse{Incarnation: state.LeaseFence.Incarnation, Epoch: strconv.FormatUint(state.LeaseFence.Epoch, 10)}
		default:
			t.Error("unexpected operator action")
			return operator.Response{}
		}
		return res
	}}
	target, err := url.Parse(native.URL)
	if err != nil {
		t.Fatal(err)
	}
	h, err := proxy.NewWithContext(t.Context(), db, proxy.Config{
		Upstream: target, Workload: "coding", ExecutionRoutes: []proxy.Route{{Method: http.MethodPost, Path: chatRoute}},
		IngressMode: proxy.IngressAdapter, RequireSupervisorLease: true,
		ExecutionCredential: execution, CompletionCredential: completion,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := httptest.NewServer(h)
	t.Cleanup(func() {
		p.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := h.DrainNativeCompletions(ctx); err != nil {
			t.Error(err)
		}
		rows, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var registered, completed int64
		err = rows.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT registration_token)
			FILTER (WHERE workload='coding' AND completed_at IS NOT NULL AND completion_outcome='completed')
			FROM registered_work`).Scan(&registered, &completed)
		if err != nil {
			t.Fatal(err)
		}
		want := dispatched.Load()
		if want == 0 || statusReads.Load() != want || activations.Load() != want || registered != want || completed != want {
			t.Errorf("status %d, activated %d, dispatched %d, registered %d, completed with distinct tokens %d",
				statusReads.Load(), activations.Load(), want, registered, completed)
		}
	})
	gw := httptest.NewServer(newGateway(b, p.URL, execution, token, approvedArguments))
	t.Cleanup(gw.Close)
	return gw.URL, token
}

func TestGatewayNativeToolConversation(t *testing.T) {
	const (
		prompt = `{"role":"user","content":"Call lookup_color for sky."}`
		tool   = `{"type":"function","function":{"name":"lookup_color","parameters":{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}}}`
		call   = `{"role":"assistant","tool_calls":[{"id":"call_sky","type":"function","function":{"name":"lookup_color","arguments":"{\"item\":\"sky\"}"}}]}`
		result = `{"role":"tool","tool_call_id":"call_sky","content":"blue"}`
	)
	turns := []struct{ history, answer, finish, content string }{
		{`{"role":"user","content":"Reply ready."}`, `{"role":"assistant","content":"ready"}`, "stop", "ready"},
		{prompt, call, "tool_calls", ""},
		{prompt + "," + call + "," + result, `{"role":"assistant","content":"blue"}`, "stop", "blue"},
	}
	var dispatched atomic.Int32
	origin, token := fixtureGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(dispatched.Add(1)) - 1
		if i >= len(turns) {
			t.Error("unexpected replay")
			return
		}
		turn := turns[i]
		var req chatTurn
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Stream || req.Model != modelID {
			t.Error("expected buffered local-coder turn")
			return
		}
		history, err := json.Marshal(req.Messages)
		if err != nil || string(history) != "["+turn.history+"]" || len(req.Tools) != 1 || string(req.Tools[0]) != tool {
			t.Errorf("turn %d changed the conversation or tool", i)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":"local-coder","choices":[{"index":0,"message":%s,"finish_reason":%q}]}`, turn.answer, turn.finish)
	}))
	client := &http.Client{Timeout: 5 * time.Second}
	for i, turn := range turns {
		body := fmt.Sprintf(`{"model":"local-coder","stream":true,"messages":[%s],"tools":[%s],"tool_choice":"auto"}`, turn.history, tool)
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, origin+chatRoute, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("turn %d returned %d, read error %v", i, res.StatusCode, err)
		}
		for _, name := range []string{
			"Authorization", proxy.DefaultRegistrationTokenHeader, proxy.DefaultRequestIDHeader,
			proxy.DefaultFenceIDHeader, proxy.DefaultFenceEpochHeader, proxy.ExecutionCredentialHeader, proxy.CompletionCredentialHeader,
		} {
			if res.Header.Get(name) != "" {
				t.Errorf("turn %d leaked %s", i, name)
			}
		}
		event, prefix := strings.CutPrefix(string(data), "data: ")
		event, done := strings.CutSuffix(event, "\n\ndata: [DONE]\n\n")
		var chunk struct {
			Object  string   `json:"object"`
			Choices []choice `json:"choices"`
		}
		if !prefix || !done || json.Unmarshal([]byte(event), &chunk) != nil || chunk.Object != "chat.completion.chunk" || len(chunk.Choices) != 1 {
			t.Fatalf("turn %d invalid SSE", i)
		}
		c := chunk.Choices[0]
		if c.Finish != turn.finish || c.Delta == nil || c.Delta.Role != "assistant" || c.Delta.Content != turn.content {
			t.Fatalf("turn %d incorrect assistant delta", i)
		}
		if c.Finish == "tool_calls" {
			calls := c.Delta.Calls
			if len(calls) != 1 || calls[0].ID != "call_sky" || calls[0].Function.Name != "lookup_color" || calls[0].Function.Arguments != `{"item":"sky"}` {
				t.Fatal("tool call did not survive the gateway")
			}
		}
	}
	if int(dispatched.Load()) != len(turns) {
		t.Fatal("expected each turn to reach the model once")
	}
}
