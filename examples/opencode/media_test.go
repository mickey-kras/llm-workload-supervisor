package opencode_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/operator"
	"github.com/mickey-kras/llm-workload-supervisor/internal/proxy"
	"github.com/mickey-kras/llm-workload-supervisor/internal/store"
)

// mediaFixture runs the gateway and the native proxy on one durable store,
// so that a test can give the GPU to a media job between two chat turns.
type mediaFixture struct {
	*gatewayFixture
	db       *store.Store
	revision string
	proxyURL string
}

func newMediaFixture(t *testing.T) *mediaFixture {
	t.Helper()
	f := &mediaFixture{gatewayFixture: newGatewayFixture(t)}
	native := httptest.NewServer(f.nativeModel(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"ready"},"finish_reason":"stop"}]}`, modelID)
	})))
	t.Cleanup(native.Close)
	f.db, _, f.revision = f.openStore(t, native.URL)
	target, err := url.Parse(native.URL)
	if err != nil {
		t.Fatal(err)
	}
	h, err := proxy.NewWithContext(t.Context(), f.db, proxy.Config{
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
	})
	f.proxyURL = p.URL
	return f
}

// gateway returns a gateway whose broker reads the status that observe gives,
// and the count of the leases that its broker asked for.
func (f *mediaFixture) gateway(t *testing.T, observe func(context.Context) control.State) (string, *atomic.Int64) {
	t.Helper()
	var leases atomic.Int64
	b := broker{operator: func(ctx context.Context, req operator.Request) operator.Response {
		state := observe(ctx)
		status := codingStatus(state, f.revision)
		res := operator.Response{ProtocolVersion: 1, RequestID: req.RequestID, Code: operator.OK, Status: &status}
		if req.Action == "activate-workload" {
			leases.Add(1)
			res.Code = operator.Deferred
			res.LeaseFence = &operator.FenceResponse{Incarnation: state.LeaseFence.Incarnation, Epoch: strconv.FormatUint(state.LeaseFence.Epoch, 10)}
		}
		return res
	}}
	gw := httptest.NewServer(newGateway(b, f.proxyURL, f.execution, f.token, approvedArguments))
	t.Cleanup(gw.Close)
	return gw.URL, &leases
}

func (f *mediaFixture) state(ctx context.Context, t *testing.T) control.State {
	t.Helper()
	state, err := f.db.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// activate commits active as the stable workload, as a finished switch does.
func (f *mediaFixture) activate(t *testing.T, active control.Workload) {
	t.Helper()
	state := f.state(t.Context(), t)
	state.ActiveWorkload, state.DesiredWorkload = active, active
	if _, err := f.db.UpdateState(t.Context(), state.Version, state); err != nil {
		t.Fatal(err)
	}
}

// turn sends one chat turn and returns the status code of its response.
func (f *mediaFixture) turn(t *testing.T, origin string) int {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, origin+chatRoute, strings.NewReader(testTurn))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.Header.Get("X-Should-Retry") != "false" {
		t.Errorf("refusal %d permits a retry", res.StatusCode)
	}
	return res.StatusCode
}

// TestGatewayRefusesChatDuringMediaJob gives the GPU to a media job between
// chat turns. A broker with the current status asks for no lease. A broker
// with the status from before the job gets a refusal from the proxy. No turn
// reaches the model until the coding workload is active again.
func TestGatewayRefusesChatDuringMediaJob(t *testing.T) {
	f := newMediaFixture(t)
	before := f.state(t.Context(), t)
	current, asked := f.gateway(t, func(ctx context.Context) control.State { return f.state(ctx, t) })
	stale, staleAsked := f.gateway(t, func(context.Context) control.State { return before })

	if code := f.turn(t, current); code != http.StatusOK || f.dispatched.Load() != 1 {
		t.Fatalf("turn before the media job = %d, dispatched %d", code, f.dispatched.Load())
	}
	f.activate(t, "media")
	if code := f.turn(t, current); code != http.StatusConflict || asked.Load() != 1 {
		t.Fatalf("current status: turn during the media job = %d, leases %d", code, asked.Load())
	}
	// The stale broker gets a lease, so the proxy is the one that refuses.
	if code := f.turn(t, stale); code != http.StatusConflict || staleAsked.Load() != 1 {
		t.Fatalf("stale status: turn during the media job = %d, leases %d", code, staleAsked.Load())
	}
	if f.dispatched.Load() != 1 {
		t.Fatalf("a turn reached the model during the media job: dispatched %d", f.dispatched.Load())
	}
	f.activate(t, workload)
	if code := f.turn(t, current); code != http.StatusOK || f.dispatched.Load() != 2 {
		t.Fatalf("turn after the media job = %d, dispatched %d", code, f.dispatched.Load())
	}
}
