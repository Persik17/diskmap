// Command diskmap-app is the window.
//
// Double-click it: a window opens, you point it at a folder, and it shows
// where the space went as a treemap with every directory classified. It
// measures and nothing else, never deleting or moving a file.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Persik17/diskmap/internal/ui"
)

// version is stamped in at build time with -ldflags.
var version = "dev"

const (
	// idleLimit is how long the server waits after the heartbeat stops
	// before shutting down. Closing the window stops the pings.
	idleLimit = 20 * time.Second
	idleCheck = 2 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("diskmap-app", flag.ContinueOnError)
	fs.SetOutput(stderr)

	port := fs.Int("port", 0, "port to listen on, 0 picks a free one")
	noWindow := fs.Bool("no-window", false, "only serve, do not open a window")
	keepAlive := fs.Bool("keep-alive", false, "do not exit when the window closes")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "diskmap-app %s\n\n", version)
		fmt.Fprintln(stderr, "  Opens a window showing where disk space went.")
		fmt.Fprintln(stderr, "\nFlags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr, "\nNothing is deleted or changed. This only measures.")
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	// Loopback only: the server will happily measure any folder it is
	// asked about, so nothing off this machine gets to ask.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(stderr, "error: cannot listen:", err)
		return 1
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
	server := ui.NewServer(version)
	defer server.Close()

	httpSrv := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()

	fmt.Fprintln(stdout, "diskmap", version)
	fmt.Fprintln(stdout, "serving", url)

	if !*noWindow {
		if err := ui.Open(url); err != nil {
			fmt.Fprintln(stderr, "note:", err, "- falling back to the default browser")
			if err := ui.OpenDefault(url); err != nil {
				fmt.Fprintln(stderr, "error: could not open a window:", err)
				fmt.Fprintln(stderr, "open this address yourself:", url)
			}
		}
	}

	reason := wait(ctx, errCh, server, *noWindow || *keepAlive)
	fmt.Fprintln(stdout, "shutting down:", reason)

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)

	return 0
}

// wait blocks until something says it is time to stop, and reports which.
func wait(ctx context.Context, errCh <-chan error, server *ui.Server, ignoreIdle bool) string {
	ticker := time.NewTicker(idleCheck)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "interrupted"

		case err := <-errCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				return "server error: " + err.Error()
			}
			return "server stopped"

		case <-ticker.C:
			if ignoreIdle {
				continue
			}
			if server.Idle() > idleLimit {
				return "window closed"
			}
		}
	}
}
