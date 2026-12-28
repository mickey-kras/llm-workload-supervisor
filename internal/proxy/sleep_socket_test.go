package proxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

// sleepNative returns a native model with sleep mode whose TCP address has
// no listener, and the socket path of its unit.
func sleepNative(t *testing.T) (control.NativeModel, string) {
	t.Helper()
	// A socket path is short, so the runtime directory is not under the
	// test directory.
	root, err := os.MkdirTemp("", "r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("XDG_RUNTIME_DIR", root)
	n := control.NativeModel{Runtime: "vllm", Model: "selected", Endpoint: "http://127.0.0.1:9", EnvironmentFile: proxyKeyFile(t),
		LaunchFile: "/home/u/.config/systemd/user/lws-owned-media.service",
		Owned:      &control.OwnedLaunch{Serving: control.ServingOptions{Version: control.ServingOptionsVersion, SleepMode: true}}}
	socket, err := runtime.OwnedSocketPath(n)
	if err != nil {
		t.Fatal(err)
	}
	return n, socket
}

func sleepHandler(t *testing.T, n control.NativeModel) (*Handler, error) {
	t.Helper()
	u, _ := url.Parse(n.Endpoint)
	s := &nativeStore{fakeStore: fakeStore{state: admittedState(control.OwnerSupervisor)}, catalog: control.CatalogSnapshot{Revision: "one", Catalog: control.Catalog{Version: control.CatalogVersionSleep, Profiles: []control.WorkloadProfile{{ID: "media", NativeModel: &n}}}}}
	return NewWithContext(context.Background(), s, Config{Upstream: u, Workload: "media", ExecutionRoutes: []Route{{Method: "POST", Path: "/v1/completions"}}, ReadOnlyRoutes: []Route{{Method: "GET", Path: "/v1/models"}}})
}

func TestNativeProxyReachesALaunchWithSleepModeThroughItsSocket(t *testing.T) {
	n, socket := sleepNative(t)
	if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"data":[{"id":"selected"}]}`)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	h, err := sleepHandler(t, n)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer client-secret")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	// No process listens on the TCP address. The socket server gets the key.
	if response.Code != http.StatusOK || len(seen) != 1 || seen[0] != "/v1/models Bearer "+proxyTestKey {
		t.Fatalf("status %d, the socket server saw %q", response.Code, seen)
	}
}

func TestNativeProxyWithSleepModeNeedsTheSocket(t *testing.T) {
	n, _ := sleepNative(t)
	// No server made the socket: the proxy does not use the TCP address.
	h, err := sleepHandler(t, n)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if response.Code != http.StatusBadGateway {
		t.Fatalf("status %d", response.Code)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/"+strings.Repeat("d", 100))
	if _, err := sleepHandler(t, n); err == nil {
		t.Fatal("a runtime directory that is too long for a socket path is accepted")
	}
}
