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
func TestQualifyToolGPU(t *testing.T) {
	if os.Getenv("LWS_QUALIFY_GPU") != "1" {
		t.Skip("requires the isolated GPU fixture in docs/TOOL-CALLING.md")
	}
	port, err := strconv.ParseUint(os.Getenv("LWS_PROXY_PORT"), 10, 16)
	var state control.State
	if err != nil || port == 0 || json.Unmarshal([]byte(os.Getenv("LWS_STATUS")), &state) != nil ||
		state.Owner != control.OwnerSupervisor || state.ActiveWorkload != "coding" || state.DesiredWorkload != "coding" ||
		state.Phase != control.PhaseStable || state.Health != control.HealthHealthy || state.Admission != control.AdmissionOpen || state.LeaseFence.Validate() != nil {
		t.Fatal("need a loopback proxy port and fresh, admitted coding status")
	}
	client := &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, stream := range []bool{false, true} {
		callID := ""
		for _, step := range []string{"plain", "tool", "result"} {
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
			body = strings.Replace(body, `"model":"selected"`, `"model":"local-coder","temperature":0,"max_tokens":4096`, 1)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, chatPath), strings.NewReader(body))
			if err != nil {
				t.Fatal("invalid qualification request")
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(DefaultRequestIDHeader, "qualify-"+uuid.NewString())
			req.Header.Set(DefaultFenceIDHeader, state.LeaseFence.Incarnation)
			req.Header.Set(DefaultFenceEpochHeader, strconv.FormatUint(state.LeaseFence.Epoch, 10))
			start := time.Now()
			res, err := client.Do(req)
			if err != nil {
				t.Fatal("proxy request failed; inspect unfinished work before continuing")
			}
			data, err := io.ReadAll(io.LimitReader(res.Body, maxObservedResponseBytes+1))
			res.Body.Close()
			t.Logf("stream=%t turn=%s status=%d latency=%s", stream, step, res.StatusCode, time.Since(start))
			if err != nil || len(data) > maxObservedResponseBytes || res.StatusCode != http.StatusOK || res.Header.Get(DefaultRegistrationTokenHeader) == "" {
				t.Fatal("expected a registered successful turn")
			}
			callID = checkColorTurn(t, data, stream, step)
		}
	}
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

// Reassemble one call. Only a known function with the exact test input
// can receive the constant result, tied to the server's own call ID.
func checkColorTurn(t *testing.T, body []byte, stream bool, step string) string {
	t.Helper()
	var text, id, name, arguments, kind, finish string
	done := false
	events := [][]byte{body}
	if stream {
		events = bytes.Split(body, []byte{'\n'})
	}
	for _, event := range events {
		if stream {
			event = bytes.TrimSpace(event)
			if len(event) == 0 || event[0] == ':' {
				continue
			}
			payload, ok := bytes.CutPrefix(event, []byte("data:"))
			if !ok || done {
				t.Fatal("unexpected stream event")
			}
			event = bytes.TrimSpace(payload)
			if string(event) == "[DONE]" {
				done = true
				continue
			}
		}
		var response struct {
			Choices []struct {
				Message colorMessage `json:"message"`
				Delta   colorMessage `json:"delta"`
				Finish  string       `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal(event, &response) != nil || len(response.Choices) != 1 || finish != "" {
			t.Fatal("invalid chat response")
		}
		c := response.Choices[0]
		msg := c.Message
		if stream {
			msg = c.Delta
		}
		text += msg.Content
		finish = c.Finish
		for _, call := range msg.Calls {
			if call.Index != 0 || (id != "" && call.ID != "") {
				t.Fatal("unexpected extra tool call")
			}
			id += call.ID
			kind += call.Type
			name += call.Function.Name
			arguments += call.Function.Arguments
		}
	}
	if stream && !done {
		t.Fatal("missing stream terminator")
	}
	if step == "tool" {
		var args struct {
			Item string `json:"item"`
		}
		if finish != "tool_calls" || id == "" || kind != "function" || name != "lookup_color" ||
			strictjson.DecodeLimited(strings.NewReader(arguments), 1024, &args) != nil || args.Item != "sky" {
			t.Fatal("unexpected tool call or arguments")
		}
		return id
	}
	expected := "ready"
	if step == "result" {
		expected = "blue"
	}
	if finish != "stop" || id+kind+name+arguments != "" || strings.TrimSpace(text) != expected {
		t.Fatal("unexpected answer or finish reason")
	}
	return ""
}
