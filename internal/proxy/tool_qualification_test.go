package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

// TestQualifyToolGPU uses a trusted, same-user proxy on the GPU host only.
// It never activates a workload, runs a model-selected command or retries.
// LWS_WORKLOAD and LWS_MODEL name the workload and the exact served model of
// a deployment. They default to coding and local-coder.
func TestQualifyToolGPU(t *testing.T) {
	if os.Getenv("LWS_QUALIFY_GPU") != "1" {
		t.Skip("requires the isolated GPU fixture in docs/TOOL-CALLING.md")
	}
	q := newQualification(t)
	for _, stream := range []bool{false, true} {
		callID := ""
		for _, step := range []string{"plain", "tool", "result"} {
			data := q.send(t, stream, step, qualificationBody(t, q.model, stream, step, callID))
			callID = checkColorTurn(t, data, stream, step)
		}
	}
}

type qualification struct {
	model  string
	port   uint64
	fence  control.Fence
	client *http.Client
}

func newQualification(t *testing.T) qualification {
	t.Helper()
	workload, model := control.Workload("coding"), "local-coder"
	if value := os.Getenv("LWS_WORKLOAD"); value != "" {
		workload = control.Workload(value)
	}
	if value := os.Getenv("LWS_MODEL"); value != "" {
		model = value
	}
	port, err := strconv.ParseUint(os.Getenv("LWS_PROXY_PORT"), 10, 16)
	var state control.State
	if err != nil || port == 0 || json.Unmarshal([]byte(os.Getenv("LWS_STATUS")), &state) != nil ||
		!control.ValidWorkloadID(workload) || state.Owner != control.OwnerSupervisor || state.ActiveWorkload != workload || state.DesiredWorkload != workload ||
		state.Phase != control.PhaseStable || state.Health != control.HealthHealthy || state.Admission != control.AdmissionOpen || state.LeaseFence.Validate() != nil {
		t.Fatal("need a loopback proxy port and fresh, admitted status of the selected workload")
	}
	client := &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return qualification{model, port, state.LeaseFence, client}
}

func qualificationBody(t *testing.T, model string, stream bool, step, callID string) string {
	t.Helper()
	body := colorRequest(stream, step == "result")
	if step == "plain" {
		body = fmt.Sprintf(`{"model":"selected","stream":%t,"messages":[{"role":"user","content":"Reply with only ready."}]}`, stream)
	}
	if step == "result" {
		encoded, err := json.Marshal(callID)
		if err != nil {
			t.Fatal(err)
		}
		body = strings.ReplaceAll(body, `"call_sky"`, string(encoded))
	}
	name, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(body, `"model":"selected"`, `"model":`+string(name)+`,"temperature":0,"max_tokens":4096`, 1)
}

// send returns the body of one registered, successful turn.
func (q qualification) send(t *testing.T, stream bool, step, body string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", q.port, chatPath), strings.NewReader(body))
	if err != nil {
		t.Fatal("invalid qualification request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(DefaultRequestIDHeader, "qualify-"+uuid.NewString())
	req.Header.Set(DefaultFenceIDHeader, q.fence.Incarnation)
	req.Header.Set(DefaultFenceEpochHeader, strconv.FormatUint(q.fence.Epoch, 10))
	start := time.Now()
	res, err := q.client.Do(req)
	if err != nil {
		t.Fatal("proxy request failed; inspect unfinished work before continuing")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxObservedResponseBytes+1))
	res.Body.Close()
	t.Logf("stream=%t turn=%s status=%d latency=%s", stream, step, res.StatusCode, time.Since(start))
	if err != nil || len(data) > maxObservedResponseBytes || res.StatusCode != http.StatusOK || res.Header.Get(DefaultRegistrationTokenHeader) == "" {
		t.Fatal("expected a registered successful turn")
	}
	return data
}

type colorMessage struct {
	Content string `json:"content"`
	Calls   []struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// colorTurn is one reply, reassembled from its events.
type colorTurn struct{ text, id, name, arguments, kind, finish string }

// add appends one response or stream event. No event may follow the finish reason.
func (turn *colorTurn) add(t *testing.T, event []byte, stream bool) {
	t.Helper()
	var response struct {
		Choices []struct {
			Message colorMessage `json:"message"`
			Delta   colorMessage `json:"delta"`
			Finish  string       `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(event, &response) != nil || len(response.Choices) != 1 || turn.finish != "" {
		t.Fatal("invalid chat response")
	}
	c := response.Choices[0]
	msg := c.Message
	if stream {
		msg = c.Delta
	}
	turn.text += msg.Content
	turn.finish = c.Finish
	for _, call := range msg.Calls {
		if call.Index != 0 || (turn.id != "" && call.ID != "") {
			t.Fatal("unexpected extra tool call")
		}
		turn.id += call.ID
		turn.kind += call.Type
		turn.name += call.Function.Name
		turn.arguments += call.Function.Arguments
	}
}

// streamPayloads returns the data of each event before the terminator, which
// must be present and last.
func streamPayloads(t *testing.T, body []byte) [][]byte {
	t.Helper()
	var payloads [][]byte
	done := false
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		payload, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok || done {
			t.Fatal("unexpected stream event")
		}
		payload = bytes.TrimSpace(payload)
		if string(payload) == "[DONE]" {
			done = true
			continue
		}
		payloads = append(payloads, payload)
	}
	if !done {
		t.Fatal("missing stream terminator")
	}
	return payloads
}

// Reassemble one call. Only a known function with the exact test input
// can receive the constant result, tied to the server's own call ID.
func checkColorTurn(t *testing.T, body []byte, stream bool, step string) string {
	t.Helper()
	events := [][]byte{body}
	if stream {
		events = streamPayloads(t, body)
	}
	var turn colorTurn
	for _, event := range events {
		turn.add(t, event, stream)
	}
	if step == "tool" {
		var args struct {
			Item string `json:"item"`
		}
		if turn.finish != "tool_calls" || turn.id == "" || turn.kind != "function" || turn.name != "lookup_color" ||
			strictjson.DecodeLimited(strings.NewReader(turn.arguments), 1024, &args) != nil || args.Item != "sky" {
			t.Fatal("unexpected tool call or arguments")
		}
		return turn.id
	}
	expected := "ready"
	if step == "result" {
		expected = "blue"
	}
	if turn.finish != "stop" || turn.id+turn.kind+turn.name+turn.arguments != "" || strings.TrimSpace(turn.text) != expected {
		t.Fatal("unexpected answer or finish reason")
	}
	return ""
}
