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
		Workloads: []operator.Workload{{ID: control.WorkloadIdle, Label: "Idle"}, {ID: workload, Label: "Coding"}},
	}
}

// gatewayFixture holds the fresh keys and counts the work at each boundary.
type gatewayFixture struct {
	dir, env                             string
	key, execution, completion, token    string
	statusReads, activations, dispatched atomic.Int64
}

func newGatewayFixture(t *testing.T) *gatewayFixture {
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
	return &gatewayFixture{dir: dir, env: env, key: key, execution: fixtureToken(), completion: fixtureToken(), token: fixtureToken()}
}

func (f *gatewayFixture) database() string { return filepath.Join(f.dir, "state.db") }

// The operator and model are fixtures. The gateway, adapter, native proxy
// and durable admission/completion path run on loopback with fresh keys.
func fixtureGateway(t *testing.T, upstream http.Handler) (string, string) {
	t.Helper()
	f := newGatewayFixture(t)
	native := httptest.NewServer(f.nativeModel(t, upstream))
	t.Cleanup(native.Close)
	db, state, revision := f.openStore(t, native.URL)
	target, err := url.Parse(native.URL)
	if err != nil {
		t.Fatal(err)
	}
	h, err := proxy.NewWithContext(t.Context(), db, proxy.Config{
		Upstream: target, Workload: workload, ExecutionRoutes: []proxy.Route{{Method: http.MethodPost, Path: chatRoute}},
		IngressMode: proxy.IngressAdapter, RequireSupervisorLease: true,
		ExecutionCredential: f.execution, CompletionCredential: f.completion,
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
		f.checkCompletions(ctx, t)
	})
	gw := httptest.NewServer(newGateway(f.broker(t, state, revision), p.URL, f.execution, f.token, approvedArguments))
	t.Cleanup(gw.Close)
	return gw.URL, f.token
}

// nativeModel checks the credentials at the model boundary before upstream answers.
func (f *gatewayFixture) nativeModel(t *testing.T, upstream http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.dispatched.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+f.key || r.Header.Get(proxy.ExecutionCredentialHeader) != "" || r.Header.Get(proxy.CompletionCredentialHeader) != "" {
			t.Error("incorrect credential at model boundary")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if f.leaked(body, r.Header.Get(proxy.DefaultRegistrationTokenHeader)) {
			t.Error("credential included in model input")
			return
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
	}
}

// leaked reports whether the model input contains a fixture key or the
// registration token of its request.
func (f *gatewayFixture) leaked(body []byte, registration string) bool {
	for _, secret := range []string{f.token, f.execution, f.completion, f.key, registration} {
		if secret != "" && bytes.Contains(body, []byte(secret)) {
			return true
		}
	}
	return false
}

// openStore opens a store in which the coding workload is active and admitted.
func (f *gatewayFixture) openStore(t *testing.T, nativeURL string) (*store.Store, control.State, string) {
	t.Helper()
	db, err := store.Open(t.Context(), f.database())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	catalog, err := db.ReplaceCatalog(t.Context(), "", control.Catalog{Version: 1, Profiles: []control.WorkloadProfile{{
		ID: workload, Label: "Coding", Adapter: "systemd", Unit: "coding.service", Cgroup: "/user/coding", HealthURL: nativeURL + "/health",
		NativeModel: &control.NativeModel{
			Runtime: "vllm", Instance: "local", Model: modelID, Endpoint: nativeURL, EnvironmentFile: f.env,
			LaunchFile: filepath.Join(f.dir, "coding.service"), LaunchSHA256: strings.Repeat("a", 64),
			ChatTemplate: filepath.Join(f.dir, "chat_template.jinja"), ChatTemplateSHA256: strings.Repeat("b", 64),
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	state, err := db.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state.ActiveWorkload, state.DesiredWorkload = workload, workload
	state.Health, state.Phase, state.Admission = control.HealthHealthy, control.PhaseStable, control.AdmissionOpen
	state, err = db.UpdateState(t.Context(), state.Version, state)
	if err != nil {
		t.Fatal(err)
	}
	return db, state, catalog.Revision
}

func (f *gatewayFixture) broker(t *testing.T, state control.State, revision string) broker {
	return broker{operator: func(_ context.Context, req operator.Request) operator.Response {
		status := codingStatus(state, revision)
		res := operator.Response{ProtocolVersion: 1, RequestID: req.RequestID, Code: operator.OK, Status: &status}
		switch req.Action {
		case "status":
			f.statusReads.Add(1)
		case "activate-workload":
			if req.Expected == nil || *req.Expected != status.Expected || req.Target != workload {
				t.Error("activation did not match observed coding state")
				return operator.Response{}
			}
			f.activations.Add(1)
			res.Code = operator.Deferred
			res.LeaseFence = &operator.FenceResponse{Incarnation: state.LeaseFence.Incarnation, Epoch: strconv.FormatUint(state.LeaseFence.Epoch, 10)}
		default:
			t.Error("unexpected operator action")
			return operator.Response{}
		}
		return res
	}}
}

// checkCompletions requires one status read, activation, registration and
// completion for each turn that reached the model.
func (f *gatewayFixture) checkCompletions(ctx context.Context, t *testing.T) {
	t.Helper()
	rows, err := sql.Open("sqlite", "file:"+f.database()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var registered, completed int64
	err = rows.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT registration_token)
		FILTER (WHERE workload=? AND completed_at IS NOT NULL AND completion_outcome='completed')
		FROM registered_work`, string(workload)).Scan(&registered, &completed)
	if err != nil {
		t.Fatal(err)
	}
	want := f.dispatched.Load()
	if want == 0 || f.statusReads.Load() != want || f.activations.Load() != want || registered != want || completed != want {
		t.Errorf("status %d, activated %d, dispatched %d, registered %d, completed with distinct tokens %d",
			f.statusReads.Load(), f.activations.Load(), want, registered, completed)
	}
}

const (
	lookupTool = `{"type":"function","function":{"name":"lookup_color","parameters":{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}}}`
	lookupCall = `{"role":"assistant","tool_calls":[{"id":"call_sky","type":"function","function":{"name":"lookup_color","arguments":"{\"item\":\"sky\"}"}}]}`
)

type conversationTurn struct{ history, answer, finish, content string }

func TestGatewayNativeToolConversation(t *testing.T) {
	const (
		prompt = `{"role":"user","content":"Call lookup_color for sky."}`
		result = `{"role":"tool","tool_call_id":"call_sky","content":"blue"}`
	)
	turns := []conversationTurn{
		{`{"role":"user","content":"Reply ready."}`, `{"role":"assistant","content":"ready"}`, "stop", "ready"},
		{prompt, lookupCall, "tool_calls", ""},
		{prompt + "," + lookupCall + "," + result, `{"role":"assistant","content":"blue"}`, "stop", "blue"},
	}
	var dispatched atomic.Int32
	origin, token := fixtureGateway(t, conversationModel(t, turns, &dispatched))
	client := &http.Client{Timeout: 5 * time.Second}
	for i, turn := range turns {
		checkConversationTurn(t, i, turn, sendTurn(t, client, origin, token, i, turn.history))
	}
	if int(dispatched.Load()) != len(turns) {
		t.Fatal("expected each turn to reach the model once")
	}
}

// conversationModel answers each turn once, if it arrives unchanged.
func conversationModel(t *testing.T, turns []conversationTurn, dispatched *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i := int(dispatched.Add(1)) - 1
		if i >= len(turns) {
			t.Error("unexpected replay")
			return
		}
		turn := turns[i]
		var req chatTurn
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Stream || req.Model != modelID {
			t.Error("expected a buffered turn for the served model")
			return
		}
		history, err := json.Marshal(req.Messages)
		if err != nil || string(history) != "["+turn.history+"]" || len(req.Tools) != 1 || string(req.Tools[0]) != lookupTool {
			t.Errorf("turn %d changed the conversation or tool", i)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"index":0,"message":%s,"finish_reason":%q}]}`, modelID, turn.answer, turn.finish)
	}
}

// sendTurn sends one streamed turn and returns the body of its response.
func sendTurn(t *testing.T, client *http.Client, origin, token string, i int, history string) string {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,"stream":true,"temperature":0,"messages":[%s],"tools":[%s],"tool_choice":"auto"}`, modelID, history, lookupTool)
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
	return string(data)
}

// decodeTurn returns the one choice of a streamed gateway response.
func decodeTurn(t *testing.T, i int, data string) choice {
	t.Helper()
	event, prefix := strings.CutPrefix(data, "data: ")
	event, done := strings.CutSuffix(event, "\n\ndata: [DONE]\n\n")
	var chunk struct {
		Object  string   `json:"object"`
		Choices []choice `json:"choices"`
	}
	if !prefix || !done || json.Unmarshal([]byte(event), &chunk) != nil || chunk.Object != "chat.completion.chunk" || len(chunk.Choices) != 1 {
		t.Fatalf("turn %d invalid SSE", i)
	}
	c := chunk.Choices[0]
	if c.Delta == nil || c.Delta.Role != "assistant" {
		t.Fatalf("turn %d has no assistant delta", i)
	}
	return c
}

func checkConversationTurn(t *testing.T, i int, turn conversationTurn, data string) {
	t.Helper()
	c := decodeTurn(t, i, data)
	if c.Finish != turn.finish || c.Delta.Content != turn.content {
		t.Fatalf("turn %d incorrect assistant delta", i)
	}
	if c.Finish == "tool_calls" {
		calls := c.Delta.Calls
		if len(calls) != 1 || calls[0].ID != "call_sky" || calls[0].Function.Name != "lookup_color" || calls[0].Function.Arguments != `{"item":"sky"}` {
			t.Fatal("tool call did not survive the gateway")
		}
	}
}
