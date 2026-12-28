// The qualification peers run outside the supervisor. Keep them out of the
// installed binaries. The only live control interface is llm-operator stdin.
package opencode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/operator"
	"github.com/mickey-kras/llm-workload-supervisor/internal/proxy"
	"github.com/mickey-kras/llm-workload-supervisor/internal/strictjson"
)

type broker struct {
	operator  func(context.Context, operator.Request) operator.Response
	coldStart bool
}

func (b broker) call(ctx context.Context, r operator.Request) operator.Response {
	r.ProtocolVersion = 1
	r.RequestID = uuid.NewString()
	if ctx.Err() != nil {
		return operator.Response{}
	}
	// Once activation starts, let the operator finish its own transition.
	// Killing it on client disconnect can leave recovery work on the GPU.
	run := ctx
	if r.Action == "activate-workload" {
		run = context.WithoutCancel(ctx)
	}
	result := b.operator(run, r)
	if ctx.Err() != nil || result.ProtocolVersion != 1 || result.RequestID != r.RequestID || result.Status == nil {
		return operator.Response{}
	}
	return result
}

func stable(s *operator.Status) bool {
	return s != nil && s.Owner == control.OwnerSupervisor && s.Expected.Owner == s.Owner &&
		s.Phase == control.PhaseStable && s.Health == control.HealthHealthy && s.DesiredWorkload == s.ActiveWorkload
}

// Only Idle may transition. On the already active target, deferred returns
// the committed generation. Never cache a fence or submit again on failure.
func (b broker) lease(ctx context.Context) *operator.FenceResponse {
	current := b.call(ctx, operator.Request{Action: "status"})
	s := current.Status
	if current.Code != operator.OK || !stable(s) {
		return nil
	}
	active := s.ActiveWorkload == workload && s.Admission == control.AdmissionOpen
	idle := s.ActiveWorkload == control.WorkloadIdle && s.Admission == control.AdmissionClosed
	if !active && (!idle || !b.coldStart) {
		return nil
	}
	req := operator.Request{Action: "activate-workload", Expected: &s.Expected, Target: workload}
	result := b.call(ctx, req)
	committed := active && result.Code == operator.Deferred
	if result.Code != operator.OK && !committed {
		return nil
	}
	next, f := result.Status, result.LeaseFence
	if !stable(next) || next.ActiveWorkload != workload || next.Admission != control.AdmissionOpen ||
		next.Expected.ConfigurationRevision != s.Expected.ConfigurationRevision || f == nil || f.Incarnation == "" ||
		f.Incarnation != next.Expected.Incarnation || f.Incarnation != s.Expected.Incarnation {
		return nil
	}
	epoch, err := strconv.ParseUint(f.Epoch, 10, 64)
	if err != nil || epoch == 0 {
		return nil
	}
	return f
}

func localOperator(ctx context.Context, r operator.Request) operator.Response {
	var input, output bytes.Buffer
	if json.NewEncoder(&input).Encode(r) != nil {
		return operator.Response{}
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/llm-operator")
	cmd.Stdin, cmd.Stdout = &input, &output
	var result operator.Response
	if cmd.Run() != nil || strictjson.DecodeLimited(&output, operator.MaxResponseBytes, &result) != nil {
		return operator.Response{}
	}
	return result
}

func privateKey(path string) string {
	file, err := deployment.OpenPrivate(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 66))
	key := strings.TrimSuffix(string(data), "\n")
	if err != nil || !proxy.ValidIngressCredential(key) {
		return ""
	}
	return key
}

func TestServeGateway(t *testing.T) {
	if os.Getenv("LWS_SERVE_GATEWAY") != "1" {
		t.Skip("manual loopback fixture")
	}
	execution := privateKey(os.Getenv("LWS_EXECUTION_FILE"))
	path := os.Getenv("LWS_CLIENT_FILE")
	token := privateKey(path)
	if token == "" || execution == "" || token == execution {
		t.Fatal("two distinct private credentials required")
	}
	if !control.ValidWorkloadID(workload) {
		t.Fatal("LWS_WORKLOAD must name one configured workload")
	}
	b := broker{operator: localOperator, coldStart: os.Getenv("LWS_ALLOW_COLD_START") == "1"}
	allow := liveRead
	if editPath := os.Getenv("LWS_EDIT_FIXTURE_FILE"); editPath != "" {
		editKey := privateKey(editPath)
		if editKey == "" || editKey == token || editKey == execution {
			t.Fatal("the disposable edit credential must be separate")
		}
		path, token, allow = editPath, editKey, fixtureEdit
	}
	handler := newGateway(b, "http://127.0.0.1:9180", execution, token, allow)
	server := &http.Server{Addr: "127.0.0.1:8787", ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 5 * time.Minute, IdleTimeout: time.Minute,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if privateKey(path) != token {
				reject(w, http.StatusUnauthorized)
				return
			}
			handler.ServeHTTP(w, r)
		})}
	t.Fatal(server.ListenAndServe())
}
