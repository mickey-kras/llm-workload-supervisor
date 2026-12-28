package opencode_test

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/operator"
	"github.com/mickey-kras/llm-workload-supervisor/internal/proxy"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

const (
	chatRoute = "/v1/chat/completions"
	maxBody   = 4 << 20
)

// The fixture serves one model of one workload. A live run can name the
// workload and the exact served model of the deployment. Leave both unset
// for the CPU tests.
var (
	modelID  = envOr("LWS_MODEL", "local-coder")
	workload = control.Workload(envOr("LWS_WORKLOAD", "coding"))
)

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func reject(w http.ResponseWriter, status int) {
	w.Header().Set("X-Should-Retry", "false")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":{"message":"Turn refused"}}`)
}

type gateway struct {
	broker                              broker
	client                              *http.Client
	proxyURL, executionKey, clientToken string
	allow                               func(functionCall) bool
}

func newGateway(b broker, proxyURL, executionKey, clientToken string, allow func(functionCall) bool) http.Handler {
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &gateway{b, client, proxyURL, executionKey, clientToken, allow}
}

// The fixture accepts one model and no management routes. Make a new
// request, without client headers, before crossing the adapter boundary.
func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	turn, status := g.accept(w, r)
	if status != http.StatusOK {
		reject(w, status)
		return
	}
	body, err := json.Marshal(turn.buffered())
	if err != nil {
		reject(w, 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	fence := g.broker.lease(ctx)
	if fence == nil {
		reject(w, 409)
		return
	}
	data, status := g.dispatch(ctx, fence, body)
	if status != http.StatusOK {
		reject(w, status)
		return
	}
	reply, ok := approvedReply(data, turn.Tools, g.allow)
	if !ok || bytes.Contains(data, []byte(g.executionKey)) || bytes.Contains(data, []byte(g.clientToken)) {
		reject(w, 422)
		return
	}
	writeAnswer(w, reply, turn.Stream)
}

// accept returns a valid turn from an authenticated client, or the status
// that refuses the request.
func (g *gateway) accept(w http.ResponseWriter, r *http.Request) (chatTurn, int) {
	var turn chatTurn
	if r.Method != http.MethodPost || r.URL.RequestURI() != chatRoute {
		return turn, 404
	}
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 || g.clientToken == "" || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+g.clientToken)) != 1 {
		return turn, 401
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil || control.ValidateModelRequest(raw, modelID) != nil {
		return turn, 400
	}
	if json.Unmarshal(raw, &turn) != nil || !turn.valid() {
		return turn, 400
	}
	return turn, http.StatusOK
}

// dispatch sends one fenced request and reads the complete response. A
// status other than 200 is the one that refuses the turn.
func (g *gateway) dispatch(ctx context.Context, fence *operator.FenceResponse, body []byte) ([]byte, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.proxyURL+chatRoute, bytes.NewReader(body))
	if err != nil {
		return nil, 502
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(proxy.ExecutionCredentialHeader, g.executionKey)
	req.Header.Set(proxy.DefaultRequestIDHeader, uuid.NewString())
	req.Header.Set(proxy.DefaultFenceIDHeader, fence.Incarnation)
	req.Header.Set(proxy.DefaultFenceEpochHeader, fence.Epoch)
	res, err := g.client.Do(req)
	if err != nil {
		return nil, 502
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return nil, 409
	}
	if res.StatusCode != http.StatusOK {
		return nil, 502
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(data) > maxBody || ctx.Err() != nil {
		return nil, 502
	}
	return data, http.StatusOK
}

type chatTurn struct {
	Parallel            bool              `json:"parallel_tool_calls"`
	Model               string            `json:"model"`
	Messages            []json.RawMessage `json:"messages"`
	Tools               []json.RawMessage `json:"tools,omitempty"`
	ToolChoice          string            `json:"tool_choice,omitempty"`
	Temperature         *float64          `json:"temperature,omitempty"`
	MaxTokens           int               `json:"max_tokens"`
	MaxCompletionTokens int               `json:"max_completion_tokens,omitempty"`
	Stream              bool              `json:"stream"`
}

// Always request one buffered response. Forward only supported fields.
func (turn chatTurn) buffered() chatTurn {
	turn.Stream, turn.Parallel = false, false
	if turn.MaxTokens == 0 {
		turn.MaxTokens = turn.MaxCompletionTokens
	}
	if turn.MaxTokens == 0 {
		turn.MaxTokens = 4096
	}
	turn.MaxCompletionTokens = 0
	return turn
}

// This fixture accepts text conversations with a single outstanding call.
// Refuse a mismatched tool result before asking the broker to start a model.
func (turn chatTurn) valid() bool {
	if len(turn.Messages) == 0 || turn.MaxTokens < 0 || turn.MaxTokens > 4096 || turn.MaxCompletionTokens < 0 || turn.MaxCompletionTokens > 4096 ||
		(turn.ToolChoice != "" && (turn.ToolChoice != "auto" || len(turn.Tools) == 0)) {
		return false
	}
	for _, raw := range turn.Tools {
		var tool struct {
			Type     string
			Function struct{ Name string }
		}
		if json.Unmarshal(raw, &tool) != nil || tool.Type != "function" || tool.Function.Name == "" {
			return false
		}
	}
	pending := ""
	for _, raw := range turn.Messages {
		next, ok := nextPending(raw, pending)
		if !ok {
			return false
		}
		pending = next
	}
	return pending == ""
}

// nextPending checks one message against the outstanding call ID. It returns
// the call ID that the next message must answer, if any.
func nextPending(raw json.RawMessage, pending string) (string, bool) {
	var m struct {
		Role     string
		Content  *string
		Calls    []functionCall `json:"tool_calls"`
		ResultID string         `json:"tool_call_id"`
	}
	if json.Unmarshal(raw, &m) != nil || (pending != "") != (m.Role == "tool") || m.ResultID != pending {
		return "", false
	}
	switch m.Role {
	case "assistant", "system", "tool", "user", "developer":
	default:
		return "", false
	}
	if len(m.Calls) == 0 {
		return "", m.Content != nil
	}
	call := m.Calls[0]
	if m.Role != "assistant" || len(m.Calls) != 1 || call.ID == "" || call.Type != "function" || call.Function.Name == "" || !json.Valid([]byte(call.Function.Arguments)) {
		return "", false
	}
	return call.ID, true
}

type functionCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type assistantMessage struct {
	Role    string         `json:"role"`
	Content string         `json:"content,omitempty"`
	Calls   []functionCall `json:"tool_calls,omitempty"`
}
type choice struct {
	Index   int               `json:"index"`
	Message *assistantMessage `json:"message,omitempty"`
	Delta   *assistantMessage `json:"delta,omitempty"`
	Finish  string            `json:"finish_reason"`
}

// Rebuild a single choice from approved fields. Never relay a partial
// response, raw model metadata, upstream error or upstream header.
func approvedReply(data []byte, tools []json.RawMessage, allow func(functionCall) bool) (choice, bool) {
	var result struct {
		Model   string   `json:"model"`
		Choices []choice `json:"choices"`
	}
	if strictjson.Check(json.NewDecoder(bytes.NewReader(data))) != nil || json.Unmarshal(data, &result) != nil || result.Model != modelID || len(result.Choices) != 1 {
		return choice{}, false
	}
	c := result.Choices[0]
	m := c.Message
	if c.Index != 0 || m == nil || m.Role != "assistant" || c.Delta != nil {
		return choice{}, false
	}
	if c.Finish == "stop" {
		return c, len(m.Calls) == 0 && m.Content != ""
	}
	if c.Finish != "tool_calls" || len(m.Calls) != 1 {
		return choice{}, false
	}
	call := m.Calls[0]
	if call.Index != 0 || call.Type != "function" || call.ID == "" || !allow(call) {
		return choice{}, false
	}
	for _, raw := range tools {
		var tool struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(raw, &tool) == nil && tool.Type == "function" && tool.Function.Name == call.Function.Name {
			return c, true
		}
	}
	return choice{}, false
}

// A client cannot widen the default gateway policy by changing its profile.
func liveRead(call functionCall) bool {
	var args struct {
		Path string `json:"path"`
	}
	return call.Function.Name == "read" && strictjson.DecodeLimited(strings.NewReader(call.Function.Arguments), 4096, &args) == nil && args.Path == "fixture.txt"
}

// Only the three exact operations in the one-line edit exercise.
func fixtureEdit(call functionCall) bool {
	switch call.Function.Name {
	case "read":
		var args struct {
			Path string `json:"path"`
		}
		return strictjson.DecodeLimited(strings.NewReader(call.Function.Arguments), 4096, &args) == nil && args.Path == "answer.go"
	case "edit", "shell":
		return approvedArguments(call)
	}
	return false
}

// These values are for the disposable test repository only.
func approvedArguments(call functionCall) bool {
	args := map[string]string{}
	if strictjson.DecodeLimited(strings.NewReader(call.Function.Arguments), 4096, &args) != nil {
		return false
	}
	switch call.Function.Name {
	case "lookup_color":
		return len(args) == 1 && args["item"] == "sky"
	case "read":
		return len(args) == 1 && (args["path"] == "fixture.txt" || args["path"] == "answer.go" || args["path"] == "answer_test.go")
	case "edit":
		return len(args) == 3 && args["path"] == "answer.go" && args["oldString"] == "return 41" && args["newString"] == "return 42"
	case "shell":
		return len(args) == 1 && args["command"] == "go test ./..."
	}
	return false
}

func writeAnswer(w http.ResponseWriter, c choice, stream bool) {
	event := struct {
		ID      string   `json:"id"`
		Object  string   `json:"object"`
		Created int64    `json:"created"`
		Model   string   `json:"model"`
		Choices []choice `json:"choices"`
	}{"chatcmpl-" + uuid.NewString(), "chat.completion", time.Now().Unix(), modelID, []choice{c}}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(event)
		return
	}
	event.Object = "chat.completion.chunk"
	event.Choices[0].Delta, event.Choices[0].Message = c.Message, nil
	data, err := json.Marshal(event)
	if err != nil {
		reject(w, 502)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}
