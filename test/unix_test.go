package test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func unixSocketPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket mode requires Unix directory permissions")
	}
	// The socket path on macOS is limited to 103 bytes.
	dir, err := os.MkdirTemp("/tmp", "comlink-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "cli.sock")
}

func TestCodexUnixRelaysToPrefixedEndpoint(t *testing.T) {
	path := unixSocketPath(t)
	env, home, state := sessionEnv(t)
	server := newServerUpstream(t)
	base := wsURLOf(server.Server) + "/agents/example"
	tokenFile := filepath.Join(home, "token")
	if err := os.WriteFile(tokenFile, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := buildComlink(t)
	up := startUp(t, bin, env, "", base, "--listen-unix", path, "--token-file", tokenFile)
	if !strings.Contains(up.ready, "codex --remote \"unix://"+path+"\"") || !strings.Contains(up.ready, base+"/codex") {
		t.Fatalf("unexpected ready output: %s", up.ready)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket permissions: %v, %v", info, err)
	}
	_, stderr, code := runBinary(t, bin, env, "", "codex", "--server", base, "--listen-unix", path)
	if code == 0 || !strings.Contains(stderr, "listen on Unix socket") {
		t.Fatalf("second listener: exit %d, stderr %q", code, stderr)
	}

	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := dialOverConn(t, conn)
	t.Cleanup(func() { _ = client.CloseNow() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	message := `{"id":1,"method":"initialize"}`
	if err := client.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := client.Read(ctx); err != nil || kind != websocket.MessageText || string(data) != message {
		t.Fatalf("round trip: %v %q %v", kind, data, err)
	}
	paths, auths := server.seen()
	if len(paths) != 1 || paths[0] != "/agents/example/codex" || len(auths) != 1 || auths[0] != "Bearer "+testToken {
		t.Fatalf("unexpected upstream requests: paths %v, auth count %d", paths, len(auths))
	}

	// Stop while an upgraded connection and an unfinished handshake are open.
	pending, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pending.Close() })
	up.stop(t, syscall.SIGTERM)
	for _, p := range []string{path, filepath.Join(home, ".ssh"), filepath.Join(state, "comlink")} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q should be absent: %v", p, err)
		}
	}
	if strings.Contains(up.ready+up.stderr.String(), testToken) {
		t.Fatal("relay printed the token")
	}
}

func TestCodexUnixRejectsSharedDirectoryAndExistingFile(t *testing.T) {
	path := unixSocketPath(t)
	env, _, _ := sessionEnv(t)
	bin := buildComlink(t)
	if err := os.WriteFile(path, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runBinary(t, bin, env, "", "codex", "--server", "ws://example.test", "--listen-unix", path)
	if code == 0 || !strings.Contains(stderr, "listen on Unix socket") {
		t.Fatalf("existing file: exit %d, stderr %q", code, stderr)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep me" {
		t.Fatalf("existing file changed: %q %v", b, err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runBinary(t, bin, env, "", "codex", "--server", "ws://example.test", "--listen-unix", path)
	if code == 0 || !strings.Contains(stderr, "must be private") {
		t.Fatalf("shared directory: exit %d, stderr %q", code, stderr)
	}
}
