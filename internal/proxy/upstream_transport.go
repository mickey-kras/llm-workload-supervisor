package proxy

import (
	"net/http"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/httptransport"
	"github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

// upstreamTransport returns the configured or direct transport. For a native
// model it verifies the upstream peer of each connection and adds the vLLM
// API key. The ingress transport, when used, wraps it
// and strips client credentials first.
//
// The vLLM of a launch with sleep mode listens only on the Unix socket of
// its unit. The socket transport makes the peer check there, and the
// upstream URL stays the name of the workload.
func upstreamTransport(config Config, native *control.NativeModel) (http.RoundTripper, error) {
	transport := config.Transport
	if transport == nil {
		direct, err := directTransport(native)
		if err != nil {
			return nil, err
		}
		if config.ResponseHeaderTimeout > 0 {
			direct.ResponseHeaderTimeout = config.ResponseHeaderTimeout
		}
		transport = direct
	}
	if native != nil {
		transport = upstreamKeyTransport{keyFile: native.EnvironmentFile, name: vllmkey.NameFor(native.Runtime), base: transport}
	}
	return transport, nil
}

func directTransport(native *control.NativeModel) (*http.Transport, error) {
	if native != nil && native.HasSleepMode() {
		socket, err := runtime.OwnedSocketPath(*native)
		if err != nil {
			return nil, err
		}
		return httptransport.NewUnix(socket), nil
	}
	direct := httptransport.NewDirect()
	if native != nil {
		direct.DialContext = ownedPeerDial(direct.DialContext)
	}
	return direct, nil
}
