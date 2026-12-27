package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/store"
)

const (
	chatPath      = "/v1/chat/completions"
	colorPrompt   = `{"role":"user","content":"Call lookup_color once for sky. After the result, reply with only the color."}`
	colorTool     = `{"type":"function","function":{"name":"lookup_color","parameters":{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}}}`
	colorCall     = `{"role":"assistant","tool_calls":[{"id":"call_sky","type":"function","function":{"name":"lookup_color","arguments":"{\"item\":\"sky\"}"}}]}`
	colorResult   = `{"role":"tool","tool_call_id":"call_sky","content":"blue"}`
	colorReply    = `{"choices":[{"index":0,"message":` + colorCall + `,"finish_reason":"tool_calls"}]}`
	colorFragment = `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_sky","type":"function","function":{"name":"lookup_color","arguments":"{\"item\":"}}]},"finish_reason":null}]}` + "\n\n"
	colorEvents   = colorFragment + `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"sky\"}"}}]},"finish_reason":null}]}` + "\n\n" +
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"
	chatDone = "data: [DONE]\n\n"
)

func colorRequest(stream, result bool) string {
	history := colorPrompt
	if result {
		history += "," + colorCall + "," + colorResult
	}
	return fmt.Sprintf(`{"model":"selected","messages":[%s],"tools":[%s],"tool_choice":"auto","stream":%t}`, history, colorTool, stream)
}

// Only the ephemeral test binding is synthetic. SQLite owns admission,
// fence checks, registration tokens and completion across restarts.
type chatStore struct {
	*store.Store
	model    control.NativeModel
	finishes atomic.Int32
}

func (s *chatStore) Catalog(context.Context) (control.CatalogSnapshot, error) {
	profile := control.WorkloadProfile{ID: control.WorkloadMedia, NativeModel: &s.model}
	return control.CatalogSnapshot{Catalog: control.Catalog{Version: 1, Profiles: []control.WorkloadProfile{profile}}}, nil
}

func (s *chatStore) FinishWorkToken(ctx context.Context, id string, workload control.Workload, fence control.Fence, token string, outcome store.WorkOutcome) error {
	s.finishes.Add(1)
	return s.Store.FinishWorkToken(ctx, id, workload, fence, token, outcome)
}

func chatServer(t *testing.T, f *contractFixture, upstream string) (*httptest.Server, *chatStore, func()) {
	t.Helper()
	target, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	s := &chatStore{Store: f.store, model: control.NativeModel{Runtime: "vllm", Model: "selected", Endpoint: upstream, EnvironmentFile: proxyKeyFile(t)}}
	h, err := NewWithContext(t.Context(), s, Config{Upstream: target, Workload: control.WorkloadMedia, ExecutionRoutes: []Route{{Method: "POST", Path: chatPath}}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	server.Client().Timeout = 5 * time.Second
	stop := func() { server.Close(); drainNative(t, h) }
	t.Cleanup(stop)
	return server, s, stop
}

func (f *contractFixture) chat(ctx context.Context, server *httptest.Server, id, body string) *http.Response {
	f.t.Helper()
	req := f.request(ctx, server.URL, id)
	req.URL.Path = chatPath
	req.Header.Set("Content-Type", "application/json")
	req.Body = io.NopCloser(strings.NewReader(body))
	req.ContentLength = int64(len(body))
	res, err := server.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

type toolTurn struct{ id, request, reply, events string }

func TestNativeToolTurns(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) { runToolTurns(t, stream) })
	}
}

// toolTurns returns the three turns of a tool conversation and the content
// type of their replies.
func toolTurns(stream bool) ([]toolTurn, string) {
	turns := []toolTurn{
		{"plain", fmt.Sprintf(`{"model":"selected","stream":%t,"messages":[{"role":"user","content":"Reply with only ready."}]}`, stream),
			`{"choices":[{"index":0,"message":{"role":"assistant","content":"ready"},"finish_reason":"stop"}]}`,
			`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"ready"},"finish_reason":"stop"}]}` + "\n\n"},
		{"tool", colorRequest(stream, false), colorReply, colorEvents},
		{"result", colorRequest(stream, true),
			`{"choices":[{"index":0,"message":{"role":"assistant","content":"blue"},"finish_reason":"stop"}]}`,
			`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"blue"},"finish_reason":"stop"}]}` + "\n\n"},
	}
	if !stream {
		return turns, "application/json"
	}
	for i, turn := range turns {
		turns[i].reply = turn.events + chatDone
	}
	return turns, "text/event-stream"
}

// toolTurnModel answers each turn once, if it arrives unchanged.
func toolTurnModel(t *testing.T, f *contractFixture, turns []toolTurn, contentType string, dispatched *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i := int(dispatched.Add(1)) - 1
		if i >= len(turns) {
			t.Error("unexpected replay")
			return
		}
		turn := turns[i]
		f.assertWork(turn.id, r.Header.Get(DefaultRegistrationTokenHeader), false)
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != turn.request || r.Header.Get(DefaultRequestIDHeader) != turn.id {
			t.Errorf("%s request changed in transit", turn.id)
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, turn.reply)
	}
}

func runToolTurns(t *testing.T, stream bool) {
	t.Helper()
	f := newContractFixture(t)
	turns, contentType := toolTurns(stream)
	var dispatched atomic.Int32
	upstream := httptest.NewServer(toolTurnModel(t, f, turns, contentType, &dispatched))
	t.Cleanup(upstream.Close)
	server, s, stop := chatServer(t, f, upstream.URL)
	tokens := make(map[string]string)
	for _, turn := range turns {
		res := f.chat(t.Context(), server, turn.id, turn.request)
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || string(body) != turn.reply || res.Header.Get("Content-Type") != contentType {
			t.Fatalf("%s response changed in transit, status %d", turn.id, res.StatusCode)
		}
		if id := checkColorTurn(t, body, stream, turn.id); turn.id == "tool" && id != "call_sky" {
			t.Fatal("tool correlation changed")
		}
		tokens[turn.id] = res.Header.Get(DefaultRegistrationTokenHeader)
	}
	stop()
	for id, token := range tokens {
		f.assertWork(id, token, true)
	}
	var registered, completed int
	if err := f.rows.QueryRow("SELECT COUNT(*), COUNT(DISTINCT registration_token) FILTER (WHERE completion_outcome='completed') FROM registered_work").Scan(&registered, &completed); err != nil {
		t.Fatal(err)
	}
	if registered != len(turns) || completed != registered || int(s.finishes.Load()) != registered || int(dispatched.Load()) != registered {
		t.Errorf("registrations=%d complete=%d finishes=%d dispatches=%d", registered, completed, s.finishes.Load(), dispatched.Load())
	}
}

func TestNativeToolTerminalEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		stream     bool
		finishes   int
	}{
		{"argument fragment", colorFragment, true, 0},
		{"tool finish without DONE", colorEvents, true, 0},
		{"duplicate DONE", colorEvents + chatDone + chatDone, true, 1},
		{"truncated JSON", strings.TrimSuffix(colorReply, "}"), false, 0},
		{"duplicate finish key", strings.Replace(colorReply, `"finish_reason":`, `"finish_reason":null,"finish_reason":`, 1), false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contentType := "application/json"
			if tc.stream {
				contentType = "text/event-stream"
			}
			f := newTerminalFixture(t, "vllm", chatPath, contentType, tc.body)
			w := f.execute(t, chatPath, colorRequest(tc.stream, false))
			if w.Code != http.StatusOK || w.Body.String() != tc.body || len(f.store.admitted) != 1 || len(f.store.finished) != tc.finishes {
				t.Fatalf("status=%d registrations=%d finishes=%d", w.Code, len(f.store.admitted), len(f.store.finished))
			}
		})
	}
}

func TestNativeToolCancellationAndRecovery(t *testing.T) {
	f := newContractFixture(t)
	canceled := make(chan struct{})
	var dispatched atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dispatched.Add(1) != 1 {
			t.Error("interrupted turn replayed")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, colorFragment)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(canceled)
	}))
	t.Cleanup(upstream.Close)
	server, s, stop := chatServer(t, f, upstream.URL)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := colorRequest(true, false)
	res := f.chat(ctx, server, "interrupted", request)
	defer res.Body.Close()
	fragment := make([]byte, len(colorFragment))
	if _, err := io.ReadFull(res.Body, fragment); err != nil || string(fragment) != colorFragment {
		t.Fatal("missing tool argument fragment")
	}
	token := res.Header.Get(DefaultRegistrationTokenHeader)
	f.assertWork("interrupted", token, false)
	cancel()
	awaitNative(t, canceled)
	stop()
	if s.finishes.Load() != 0 {
		t.Fatal("cancellation completed interrupted tool turn")
	}
	f.reopen()
	f.assertWork("interrupted", token, false)
	restarted, _, _ := chatServer(t, f, upstream.URL)
	duplicate := f.chat(t.Context(), restarted, "interrupted", request)
	duplicate.Body.Close()
	if duplicate.StatusCode != http.StatusConflict || dispatched.Load() != 1 {
		t.Fatal("restart allowed duplicate dispatch")
	}
	// Explicit recovery wins even if the original completion arrives late.
	finish := finishRequest{"interrupted", token, f.state.LeaseFence, store.WorkAbandoned}
	f.finish(restarted.URL, finish, http.StatusNoContent)
	finish.Outcome = store.WorkCompleted
	f.finish(restarted.URL, finish, http.StatusNoContent)
	f.assertWork("interrupted", token, true)
	var outcome store.WorkOutcome
	if err := f.rows.QueryRow("SELECT completion_outcome FROM registered_work WHERE request_id='interrupted'").Scan(&outcome); err != nil || outcome != store.WorkAbandoned {
		t.Fatalf("recovery outcome=%q err=%v", outcome, err)
	}
}
