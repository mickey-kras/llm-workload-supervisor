package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/httptransport"
)

// ErrModelSleeping reports a vLLM that holds its weights in host memory.
// It answers /health, and a chat request waits until the model wakes.
var ErrModelSleeping = errors.New("the model sleeps")

// sleepLaunch reports an owned launch with sleep mode. Its vLLM listens
// only on the Unix socket of its unit.
func sleepLaunch(n *control.NativeModel) bool {
	return n != nil && n.HasSleepMode()
}

// socketRouter sends each request for the address of a launch with sleep
// mode to the Unix socket of that launch. Other requests use the direct
// transport. The address of a launch stays its name in each request URL.
type socketRouter struct {
	direct  http.RoundTripper
	sockets map[string]http.RoundTripper
}

func (r *socketRouter) RoundTrip(request *http.Request) (*http.Response, error) {
	if socket, found := r.sockets[request.URL.Host]; found {
		return socket.RoundTrip(request)
	}
	return r.direct.RoundTrip(request)
}

// newSocketTransport is a test hook for the transport of one socket.
var newSocketTransport = func(path string) http.RoundTripper {
	transport := httptransport.NewUnix(path)
	// The client bounds each complete request, as for the direct transport.
	transport.ResponseHeaderTimeout = 0
	return transport
}

// withOwnedSockets returns client, or a copy that reaches each launch with
// sleep mode in the catalog through its socket.
func withOwnedSockets(client *http.Client, catalog *control.Catalog) (*http.Client, error) {
	sockets := map[string]http.RoundTripper{}
	for _, p := range catalog.Profiles {
		if !sleepLaunch(p.NativeModel) {
			continue
		}
		endpoint, err := url.Parse(p.NativeModel.Endpoint)
		if err != nil || endpoint.Host == "" {
			return nil, fmt.Errorf("workload %s: invalid endpoint for a launch with sleep mode", p.ID)
		}
		path, err := OwnedSocketPath(*p.NativeModel)
		if err != nil {
			return nil, fmt.Errorf("workload %s: %w", p.ID, err)
		}
		sockets[endpoint.Host] = newSocketTransport(path)
	}
	if len(sockets) == 0 {
		return client, nil
	}
	routed := *client
	direct := client.Transport
	if direct == nil {
		direct = http.DefaultTransport
	}
	routed.Transport = &socketRouter{direct: direct, sockets: sockets}
	return &routed, nil
}

// errSleepStatusUnknown reports an answer of /is_sleeping that does not
// state the sleep status.
var errSleepStatusUnknown = errors.New("the sleep status is unknown")

// sleepStatus reads whether the vLLM of a launch with sleep mode holds its
// weights in host memory.
func (m *SystemdManager) sleepStatus(ctx context.Context, n control.NativeModel) (bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, n.Endpoint+"/is_sleeping", nil)
	if err != nil {
		return false, err
	}
	response, err := m.client.Do(request)
	if err != nil {
		return false, &safeHTTPRequestError{cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("sleep status %d", response.StatusCode)
	}
	var status struct {
		Sleeping *bool `json:"is_sleeping"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &status) != nil || status.Sleeping == nil {
		return false, errSleepStatusUnknown
	}
	return *status.Sleeping, nil
}

// checkAwake requires that the vLLM of a launch with sleep mode holds its
// weights on the GPU. A reply that does not say so counts as sleeping.
func (m *SystemdManager) checkAwake(ctx context.Context, n control.NativeModel) error {
	sleeping, err := m.sleepStatus(ctx, n)
	if sleeping || errors.Is(err, errSleepStatusUnknown) {
		return ErrModelSleeping
	}
	return err
}
