package codex

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/circlesac/comlink/internal/upstream"
)

// ListenUnix relays local Codex CLI connections until ctx is cancelled.
func (r *Route) ListenUnix(ctx context.Context, path string, ready io.Writer) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve Unix socket path: %w", err)
	}
	// A local connection can use the upstream credential. A private directory
	// limits traversal from the moment bind creates the socket.
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("inspect Unix socket directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("socket directory %q must be private (mode 0700)", dir)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen on Unix socket: %w", err)
	}
	defer func() { _ = listener.Close() }()
	listener.SetUnlinkOnClose(false)
	socket, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect bound Unix socket: %w", err)
	}
	defer func() {
		if current, err := os.Lstat(path); err == nil && os.SameFile(socket, current) {
			_ = os.Remove(path)
		}
	}()
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("restrict Unix socket: %w", err)
	}
	if _, err := fmt.Fprintf(ready, "Codex CLI: codex --remote %q\nUpstream: %s\nPress Ctrl-C to stop.\n", "unix://"+path, upstream.Redact(r.Upstream)); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	var sessions sync.WaitGroup
	defer func() {
		cancel()
		sessions.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept Unix socket: %w", err)
		}
		sessions.Go(func() {
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			r.relayConn(ctx, conn)
		})
	}
}
