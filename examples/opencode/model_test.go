package opencode_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// modelURLVariable names the loopback origin of a vLLM server that serves
// LWS_MODEL. When it is set, that server replaces the scripted model of the
// fixture. The gateway, the adapter and the proxy stay the same.
const modelURLVariable = "LWS_MODEL_URL"

// realModel sends each buffered turn to the real server and relays its
// complete response. LWS_MODEL_KEY_FILE names the private key file of a
// server that requires a key.
func realModel(t *testing.T) http.Handler {
	t.Helper()
	origin, err := url.Parse(os.Getenv(modelURLVariable))
	if err != nil || origin.Scheme != "http" || origin.Hostname() != "127.0.0.1" || origin.Port() == "" || strings.Trim(origin.Path, "/") != "" || origin.RawQuery != "" || origin.User != nil {
		t.Fatalf("%s must be a loopback origin such as http://127.0.0.1:8000", modelURLVariable)
	}
	key := ""
	if path := os.Getenv("LWS_MODEL_KEY_FILE"); path != "" {
		if key = privateKey(path); key == "" {
			t.Fatal("LWS_MODEL_KEY_FILE must name a private key file")
		}
	}
	client := &http.Client{Timeout: 4 * time.Minute, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://"+origin.Host+chatRoute, r.Body)
		if err != nil {
			reject(w, 502)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Error("the model server did not answer")
			reject(w, 502)
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
		if err != nil || res.StatusCode != http.StatusOK {
			t.Errorf("the model server returned status %d", res.StatusCode)
			reject(w, 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
}

// TestGatewayModel sends a plain turn, a tool call and its result through
// the gateway, the adapter and the proxy to a real model. It runs no tool.
func TestGatewayModel(t *testing.T) {
	if os.Getenv(modelURLVariable) == "" {
		t.Skip("set LWS_MODEL_URL to a loopback vLLM server that serves LWS_MODEL")
	}
	const prompt = `{"role":"user","content":"Call lookup_color once for sky. After the result, reply with only the color."}`
	origin, token := fixtureGateway(t, realModel(t))
	client := &http.Client{Timeout: 5 * time.Minute}
	turn := func(i int, history string) choice {
		start := time.Now()
		c := decodeTurn(t, i, sendTurn(t, client, origin, token, i, history))
		t.Logf("turn %d: %s in %s", i, c.Finish, time.Since(start).Round(10*time.Millisecond))
		return c
	}
	if c := turn(0, `{"role":"user","content":"Reply with only ready."}`); c.Finish != "stop" || len(c.Delta.Calls) != 0 || strings.TrimSpace(c.Delta.Content) != "ready" {
		t.Fatal("unexpected plain answer")
	}
	c := turn(1, prompt)
	if c.Finish != "tool_calls" || len(c.Delta.Calls) != 1 || c.Delta.Calls[0].Function.Name != "lookup_color" {
		t.Fatal("expected one approved tool call")
	}
	call, err := json.Marshal(c.Delta)
	if err != nil || !bytes.Contains(call, []byte(`"tool_calls"`)) {
		t.Fatal("tool call did not survive the gateway")
	}
	result := fmt.Sprintf(`{"role":"tool","tool_call_id":%q,"content":"blue"}`, c.Delta.Calls[0].ID)
	if c := turn(2, prompt+","+string(call)+","+result); c.Finish != "stop" || len(c.Delta.Calls) != 0 || strings.TrimSpace(c.Delta.Content) != "blue" {
		t.Fatal("unexpected answer after the tool result")
	}
}
