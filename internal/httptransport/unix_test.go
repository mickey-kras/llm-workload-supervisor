package httptransport

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serveSocket serves one fixed answer on a socket in a private folder.
func serveSocket(t *testing.T) string {
	t.Helper()
	// t.TempDir can be longer than a socket path allows.
	folder, err := os.MkdirTemp("", "lws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(folder) })
	path := filepath.Join(folder, "vllm.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host+r.URL.Path)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return path
}

func get(t *testing.T, path string) (string, error) {
	t.Helper()
	transport := NewUnix(path)
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Get("http://127.0.0.1:8000/is_sleeping")
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

func TestUnixTransportSendsTheRequestToTheSocket(t *testing.T) {
	path := serveSocket(t)
	// The URL keeps the identity of the workload. The connection goes to
	// the socket: nothing listens on the port.
	body, err := get(t, path)
	if err != nil || body != "127.0.0.1:8000/is_sleeping" {
		t.Fatalf("body = %q, err = %v", body, err)
	}
	if NewUnix(path).Proxy != nil {
		t.Fatal("the socket transport uses an HTTP proxy")
	}
}

func TestUnixTransportRefusesASocketThatIsNotPrivate(t *testing.T) {
	path := serveSocket(t)
	folder := filepath.Dir(path)
	cases := map[string]func(t *testing.T) string{
		"folder that the group can enter": func(t *testing.T) string {
			if err := os.Chmod(folder, 0o750); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(folder, 0o700) })
			return path
		},
		"no socket": func(*testing.T) string { return filepath.Join(folder, "missing.sock") },
		"regular file": func(t *testing.T) string {
			file := filepath.Join(folder, "file.sock")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return file
		},
		"link to the socket": func(t *testing.T) string {
			link := filepath.Join(folder, "link.sock")
			if err := os.Symlink(path, link); err != nil {
				t.Fatal(err)
			}
			return link
		},
		"link to the folder": func(t *testing.T) string {
			link := folder + "-link"
			if err := os.Symlink(folder, link); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(link) })
			return filepath.Join(link, "vllm.sock")
		},
		"relative path":          func(*testing.T) string { return "vllm.sock" },
		"path that is not clean": func(*testing.T) string { return folder + "/../" + filepath.Base(folder) + "/vllm.sock" },
		"path that is too long":  func(*testing.T) string { return "/" + strings.Repeat("a", MaxSocketPath) },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			target := build(t)
			if err := CheckSocket(target); !errors.Is(err, ErrUntrustedSocket) {
				t.Fatalf("CheckSocket = %v", err)
			}
			if _, err := get(t, target); !errors.Is(err, ErrUntrustedSocket) {
				t.Fatalf("request = %v", err)
			}
		})
	}
	if err := CheckSocket(path); err != nil {
		t.Fatalf("the private socket: %v", err)
	}
}

func TestUnixTransportRefusesASocketOfAnotherUser(t *testing.T) {
	path := serveSocket(t)
	actual := currentUID
	t.Cleanup(func() { currentUID = actual })
	// The files and the server belong to this user. The transport expects
	// a different user, so each owner check fails.
	currentUID = func() int { return actual() + 1 }
	if _, err := get(t, path); !errors.Is(err, ErrUntrustedSocket) {
		t.Fatalf("request = %v", err)
	}
	// The files pass and the server does not: the transport closes the
	// connection and sends nothing.
	calls := 0
	currentUID = func() int {
		calls++
		if calls == 1 {
			return actual()
		}
		return actual() + 1
	}
	if _, err := get(t, path); !errors.Is(err, ErrUntrustedSocket) || calls != 2 {
		t.Fatalf("request = %v after %d owner checks", err, calls)
	}
	currentUID = func() int { return actual() + 1 }
	// The peer check alone.
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := checkPeer(conn); !errors.Is(err, ErrUntrustedSocket) {
		t.Fatalf("peer check = %v", err)
	}
	currentUID = actual
	if err := checkPeer(conn); err != nil {
		t.Fatalf("peer check for this user = %v", err)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	other, err := net.Dial("tcp", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := checkPeer(other); !errors.Is(err, ErrUntrustedSocket) {
		t.Fatalf("peer check of a TCP connection = %v", err)
	}
}

func TestUnixTransportReportsASocketWithNoServer(t *testing.T) {
	folder, err := os.MkdirTemp("", "lws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(folder) })
	path := filepath.Join(folder, "vllm.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	// The server is gone and its socket file stays.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	listener.Close()
	if err := CheckSocket(path); err != nil {
		t.Fatal(err)
	}
	if _, err := get(t, path); err == nil || errors.Is(err, ErrUntrustedSocket) {
		t.Fatalf("request = %v", err)
	}
}
