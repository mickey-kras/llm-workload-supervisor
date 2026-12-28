package opencode_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/operator"
	"github.com/mickey-kras/llm-workload-supervisor/internal/proxy"
)

// The turn names the served model of the run.
var testTurn = strings.Replace(`{"model":"selected","stream":true,"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup_color"}}]}`, `"selected"`, strconv.Quote(modelID), 1)

func observed(active control.Workload) operator.Status {
	s := operator.Status{Owner: control.OwnerSupervisor, ActiveWorkload: active, DesiredWorkload: active, Phase: control.PhaseStable, Health: control.HealthHealthy, Admission: control.AdmissionOpen,
		Expected: operator.Expected{Owner: control.OwnerSupervisor, Version: "6", Incarnation: "store", ConfigurationRevision: "rev"}}
	if active == control.WorkloadIdle {
		s.Admission = control.AdmissionClosed
	}
	return s
}

type policyCase struct {
	name                 string
	source               control.Workload
	cold, activate, pass bool
}

func TestBrokerPolicy(t *testing.T) {
	for _, tc := range []policyCase{
		{"idle", "idle", false, false, false},
		{"cold start", "idle", true, true, true},
		{"active", workload, false, true, true},
		{"concurrent media", "media", true, false, false},
		{"training", "trainer", true, false, false},
		{"user", workload, true, false, false},
		{"recovery", workload, true, false, false},
		{"closed", workload, true, false, false},
		{"handoff", workload, true, true, false},
		{"stale", workload, true, true, false},
		{"changed binding", workload, false, true, false},
		{"deferred idle", "idle", true, true, false},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc policyCase) check(t *testing.T) {
	s := tc.before()
	activated := false
	b := broker{coldStart: tc.cold, operator: func(_ context.Context, r operator.Request) operator.Response {
		res := operator.Response{ProtocolVersion: 1, RequestID: r.RequestID, Code: operator.OK, Status: &s}
		if r.Action == "status" {
			return res
		}
		if activated || r.Action != "activate-workload" || r.Target != workload || r.Expected == nil || *r.Expected != s.Expected {
			t.Fatal("unexpected operator request")
		}
		activated = true
		return tc.activated(res)
	}}
	if got := b.lease(t.Context()); (got != nil) != tc.pass || activated != tc.activate {
		t.Fatal("unexpected lease or activation")
	}
}

// before is the status that the broker observes first.
func (tc policyCase) before() operator.Status {
	s := observed(tc.source)
	switch tc.name {
	case "user":
		s.Owner, s.Expected.Owner = control.OwnerUser, control.OwnerUser
	case "recovery":
		s.Health = control.HealthError
	case "closed":
		s.Admission = control.AdmissionClosed
	}
	return s
}

// activated completes the operator's response to the activation request.
func (tc policyCase) activated(res operator.Response) operator.Response {
	next := observed(workload)
	res.Status = &next
	res.LeaseFence = &operator.FenceResponse{Incarnation: "store", Epoch: "3"}
	switch tc.name {
	case "handoff":
		res.Code = operator.StaleState
	case "active", "deferred idle":
		res.Code = operator.Deferred
	case "stale":
		res.LeaseFence.Incarnation = "previous"
	case "changed binding":
		next.Expected.ConfigurationRevision = "different"
	}
	return res
}

func gatewayRequest(ctx context.Context, h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestGatewayRejectsBeforeActivation(t *testing.T) {
	b := broker{operator: func(context.Context, operator.Request) operator.Response {
		t.Fatal("rejected request reached the operator")
		return operator.Response{}
	}}
	h := newGateway(b, "", "key", "current", approvedArguments)
	for _, tc := range []struct {
		path, token, body string
		code              int
	}{
		{chatRoute, "revoked", testTurn, 401},
		{chatRoute, "current", strings.Replace(testTurn, modelID, "other", 1), 400},
		{chatRoute, "current", strings.Replace(testTurn, "{", `{"model":"other",`, 1), 400},
		{chatRoute, "current", strings.Replace(testTurn, `"user"`, `"tool"`, 1), 400},
		{chatRoute, "current", strings.Replace(testTurn, `"hello"`, `[{"type":"image_url"}]`, 1), 400},
		{chatRoute, "current", strings.Replace(testTurn, `"stream":true`, `"tool_choice":"unsupported"`, 1), 400},
		{chatRoute + "?admin", "current", testTurn, 404},
		{proxy.DefaultCompletionPath, "current", testTurn, 404},
		{"/v1/models", "current", testTurn, 404},
	} {
		if w := gatewayRequest(t.Context(), h, tc.path, tc.token, tc.body); w.Code != tc.code {
			t.Errorf("expected %d, got %d", tc.code, w.Code)
		}
	}
}

func TestGatewayBuffersAndDoesNotReplay(t *testing.T) {
	for _, mode := range []string{"rejected", "timeout", "cancel", "stale fence", "upstream error", "redirect"} {
		t.Run(mode, func(t *testing.T) { refusedTurn(t, mode) })
	}
}

func refusedTurn(t *testing.T, mode string) {
	t.Helper()
	var dispatches atomic.Int32
	start := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dispatches.Add(1) != 1 {
			t.Error("replay")
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		unapprovedAnswer(w, r, mode, start)
	}))
	defer upstream.Close()
	status := observed(workload)
	b := broker{operator: func(_ context.Context, r operator.Request) operator.Response {
		return operator.Response{ProtocolVersion: 1, RequestID: r.RequestID, Code: operator.OK, Status: &status, LeaseFence: &operator.FenceResponse{Incarnation: "store", Epoch: "6"}}
	}}
	h := newGateway(b, upstream.URL, "exec-key", "agent-token", approvedArguments)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if mode == "cancel" {
		go func() {
			select {
			case <-start:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	w := gatewayRequest(ctx, h, chatRoute, "agent-token", testTurn)
	checkRefusal(t, mode, w, ctx.Err())
	// Construct a fresh gateway on the same endpoint. It must wait for a new authenticated turn.
	restarted := newGateway(b, upstream.URL, "exec-key", "new-token", approvedArguments)
	if gatewayRequest(t.Context(), restarted, chatRoute, "agent-token", testTurn).Code != 401 || dispatches.Load() != 1 {
		t.Fatal("restart accepted stale access or repeated work")
	}
}

// unapprovedAnswer fails the turn in the given way. It signals start when a
// partial response is on its way to the gateway.
func unapprovedAnswer(w http.ResponseWriter, r *http.Request, mode string, start chan<- struct{}) {
	rejected := strings.Replace(`{"model":"selected","choices":[{"index":0,"message":{"role":"assistant","content":"private","tool_calls":[{"id":"c","type":"function","function":{"name":"lookup_color","arguments":"{\"item\":\"wrong\"}"}}]},"finish_reason":"tool_calls"}]}`, `"selected"`, strconv.Quote(modelID), 1)
	switch mode {
	case "timeout", "cancel":
		_, _ = io.WriteString(w, rejected[:80])
		w.(http.Flusher).Flush()
		start <- struct{}{}
		<-r.Context().Done()
	case "stale fence":
		w.WriteHeader(http.StatusConflict)
	case "upstream error":
		http.Error(w, "private", 500)
	case "redirect":
		http.Redirect(w, r, chatRoute, http.StatusTemporaryRedirect)
	default:
		_, _ = io.WriteString(w, rejected)
	}
}

func checkRefusal(t *testing.T, mode string, w *httptest.ResponseRecorder, ctxErr error) {
	t.Helper()
	if w.Code < 400 || w.Header().Get("X-Should-Retry") != "false" || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "data:") {
		t.Fatal("released an unapproved response")
	}
	if mode == "rejected" && w.Code != 422 || mode == "stale fence" && w.Code != 409 {
		t.Fatal("wrong refusal status")
	}
	if mode == "cancel" && ctxErr != context.Canceled || mode == "timeout" && ctxErr != context.DeadlineExceeded {
		t.Fatal("lost cancellation or deadline")
	}
}

func TestCancellationDuringActivation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := broker{coldStart: true, operator: func(run context.Context, req operator.Request) operator.Response {
		status := observed("idle")
		res := operator.Response{ProtocolVersion: 1, RequestID: req.RequestID, Code: operator.OK, Status: &status}
		if req.Action == "activate-workload" {
			cancel()
			if run.Err() != nil {
				t.Error("client cancellation interrupted the operator")
			}
			status = observed(workload)
			res.LeaseFence = &operator.FenceResponse{Incarnation: "store", Epoch: "7"}
		}
		return res
	}}
	if b.lease(ctx) != nil || ctx.Err() == nil {
		t.Fatal("canceled client received activation")
	}
}

func TestLiveGatewayOnlyAllowsFixtureRead(t *testing.T) {
	var call functionCall
	call.Function.Name = "read"
	call.Function.Arguments = `{"path":"fixture.txt"}`
	if !liveRead(call) {
		t.Fatal("fixture read refused")
	}
	call.Function.Arguments = `{"path":"answer.go"}`
	if liveRead(call) || !fixtureEdit(call) {
		t.Fatal("incorrect read policy for the edit fixture")
	}
	call.Function.Name = "shell"
	call.Function.Arguments = `{"command":"go test ./..."}`
	if liveRead(call) || !fixtureEdit(call) {
		t.Fatal("incorrect command policy for the edit fixture")
	}
	call.Function.Arguments = `{"command":"go version"}`
	if fixtureEdit(call) {
		t.Fatal("unapproved command accepted")
	}
}
