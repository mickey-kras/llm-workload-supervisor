package runtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/httptransport"
)

// sleepServer serves a vLLM with sleep mode on the socket of a launch. No
// process listens on the TCP address of the launch.
type sleepServer struct {
	binding  control.NativeModel
	sleeping string
	status   int
}

func newSleepServer(t *testing.T) *sleepServer {
	t.Helper()
	// A socket path is short, so the runtime directory is not under the
	// test directory.
	root, err := os.MkdirTemp("", "r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("XDG_RUNTIME_DIR", root)
	s := &sleepServer{sleeping: `{"is_sleeping":false}`, status: http.StatusOK}
	s.binding = servingBinding(t, "http://127.0.0.1:9", "selected")
	s.binding.Owned = &control.OwnedLaunch{ModelPath: filepath.Dir(s.binding.ChatTemplate), Port: 9,
		Serving: control.ServingOptions{Version: control.ServingOptionsVersion, SleepMode: true}}
	socket, err := OwnedSocketPath(s.binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: servingAPI(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/is_sleeping":
			w.WriteHeader(s.status)
			fmt.Fprint(w, s.sleeping)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"selected"}]}`)
		}
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return s
}

func (s *sleepServer) manager(t *testing.T) *SystemdManager {
	t.Helper()
	catalog := &control.Catalog{Profiles: []control.WorkloadProfile{{ID: "chat", NativeModel: &s.binding}}}
	client, err := withOwnedSockets(&http.Client{Timeout: 5 * time.Second}, catalog)
	if err != nil {
		t.Fatal(err)
	}
	return &SystemdManager{client: client}
}

func TestSleepLaunchIsReadyThroughItsSocket(t *testing.T) {
	s := newSleepServer(t)
	// The listener owner check reads TCP listeners. A launch with sleep
	// mode has none, so the check must not run.
	original := checkKeyListener
	t.Cleanup(func() { checkKeyListener = original })
	checkKeyListener = func(string) error { return errors.New("the TCP listener check ran") }
	m := s.manager(t)
	if err := m.nativeReady(context.Background(), s.binding); err != nil {
		t.Fatal(err)
	}
	// The same address without the socket route reaches no server.
	direct := &SystemdManager{client: &http.Client{Timeout: 5 * time.Second}}
	if err := direct.getHealthy(context.Background(), s.binding.Endpoint+"/health"); err == nil {
		t.Fatal("a server answers on the TCP address")
	}
}

func TestSleepingModelIsNotReady(t *testing.T) {
	s := newSleepServer(t)
	m := s.manager(t)
	for name, tc := range map[string]struct {
		body     string
		status   int
		sleeping bool
	}{
		"sleeping":          {`{"is_sleeping":true}`, http.StatusOK, true},
		"no answer":         {`{}`, http.StatusOK, true},
		"not JSON":          {`asleep`, http.StatusOK, true},
		"answer too long":   {`{"is_sleeping":false,"x":"` + strings.Repeat("a", 4096) + `"}`, http.StatusOK, true},
		"no sleep route":    {`{}`, http.StatusNotFound, false},
		"failure of server": {`{}`, http.StatusInternalServerError, false},
	} {
		s.sleeping, s.status = tc.body, tc.status
		err := m.nativeReady(context.Background(), s.binding)
		if err == nil || errors.Is(err, ErrModelSleeping) != tc.sleeping {
			t.Errorf("%s: %v", name, err)
		}
	}
	s.sleeping, s.status = `{"is_sleeping":false}`, http.StatusOK
	if err := m.nativeReady(context.Background(), s.binding); err != nil {
		t.Fatalf("awake again: %v", err)
	}
}

func TestSocketRouteIsOnlyForALaunchWithSleepMode(t *testing.T) {
	s := newSleepServer(t)
	tcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "tcp") }))
	defer tcp.Close()
	m := s.manager(t)
	// A different address uses the direct transport.
	if err := m.getHealthy(context.Background(), tcp.URL+"/health"); err != nil {
		t.Fatal(err)
	}
	// A catalog without sleep mode keeps its client.
	awake := s.binding
	owned := *awake.Owned
	owned.Serving.SleepMode = false
	awake.Owned = &owned
	client := &http.Client{}
	catalog := &control.Catalog{Profiles: []control.WorkloadProfile{{ID: "chat", NativeModel: &awake}, {ID: "comfyui"}}}
	if routed, err := withOwnedSockets(client, catalog); err != nil || routed != client {
		t.Fatalf("client of a catalog without sleep mode = %p, %v", routed, err)
	}
	// A launch whose socket does not exist gets no request.
	other := *s
	other.binding.LaunchFile = filepath.Join(filepath.Dir(s.binding.LaunchFile), "other.service")
	if err := other.manager(t).nativeReady(context.Background(), other.binding); !errors.Is(err, httptransport.ErrUntrustedSocket) {
		t.Fatalf("launch with no socket: %v", err)
	}
	for name, change := range map[string]func(*control.NativeModel){
		"endpoint with no host":   func(n *control.NativeModel) { n.Endpoint = "127.0.0.1:9" },
		"endpoint that is no URL": func(n *control.NativeModel) { n.Endpoint = "http://[::1" },
		"no launch file":          func(n *control.NativeModel) { n.LaunchFile = "" },
	} {
		n := s.binding
		change(&n)
		if _, err := withOwnedSockets(client, &control.Catalog{Profiles: []control.WorkloadProfile{{ID: "chat", NativeModel: &n}}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
