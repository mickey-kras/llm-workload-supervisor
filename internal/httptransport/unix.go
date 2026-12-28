package httptransport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/platform"
)

// ErrUntrustedSocket reports a Unix socket that this user does not own
// alone. The transport sends nothing to it.
var ErrUntrustedSocket = errors.New("the Unix socket is not private to this user")

// MaxSocketPath is the longest socket path that the kernel accepts, without
// the final zero byte.
const MaxSocketPath = 107

// currentUID is the user that must own the socket, its folder and its
// server. Tests replace it.
var currentUID = os.Getuid

// NewUnix returns a direct transport that sends each request to the Unix
// socket at path, whatever host the request URL names. Before each
// connection it requires a socket that this user owns, in a folder that
// only this user can enter. After the connection it requires that a process
// of this user accepted it.
func NewUnix(path string) *http.Transport {
	transport := NewDirect()
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		if err := CheckSocket(path); err != nil {
			return nil, err
		}
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err != nil {
			return nil, err
		}
		if err := checkPeer(conn); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
	// The server speaks HTTP/1.1 without TLS on the socket.
	transport.ForceAttemptHTTP2 = false
	return transport
}

// CheckSocket requires an absolute clean path to a socket that this user
// owns, in a folder that this user owns and that no other user can enter.
// It follows no link at the socket or at its folder.
func CheckSocket(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > MaxSocketPath {
		return fmt.Errorf("%w: invalid socket path", ErrUntrustedSocket)
	}
	uid := currentUID()
	folder, err := os.Lstat(filepath.Dir(path))
	if err != nil || !folder.IsDir() || owner(folder) != uid || folder.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: its folder is not a private folder of this user", ErrUntrustedSocket)
	}
	socket, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: no socket", ErrUntrustedSocket)
	}
	if socket.Mode().Type() != os.ModeSocket || owner(socket) != uid {
		return fmt.Errorf("%w: not a socket of this user", ErrUntrustedSocket)
	}
	return nil
}

// owner returns the user that owns the file, or -1.
func owner(info os.FileInfo) int {
	uid, ok := platform.FileOwner(info)
	if !ok {
		return -1
	}
	return int(uid)
}

// checkPeer requires that a process of this user holds the other end of
// the connection.
func checkPeer(conn net.Conn) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("%w: not a Unix connection", ErrUntrustedSocket)
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUntrustedSocket, err)
	}
	peer := -1
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		var cred *syscall.Ucred
		if cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); credErr == nil {
			peer = int(cred.Uid)
		}
	}); err != nil || credErr != nil {
		return fmt.Errorf("%w: the peer of the socket is unknown", ErrUntrustedSocket)
	}
	if peer != currentUID() {
		return fmt.Errorf("%w: another user holds the socket", ErrUntrustedSocket)
	}
	return nil
}
