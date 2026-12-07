// Package openurl is `stagent open URL`: it opens a URL in the browser of
// the machine the app runs on, through the daemon (browser.open) and the
// app's watch. Kept shells have it as their BROWSER (bridge/browser.go),
// so a program run on the host that opens a page — a login, a dev server —
// opens it where the user is.
package openurl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

const (
	usage = "usage: stagent open URL\n"
	// callTimeout bounds reaching the daemon and its answer.
	callTimeout = 5 * time.Second
)

// errNoDaemon: no daemon runs, so no app watches.
var errNoDaemon = errors.New("the stagent daemon is not running")

type caller func(method string, params, result any) error

// Main runs `stagent open`.
func Main(args []string) int {
	return run(args, os.Getenv(wire.EnvSessionID), os.Stderr, call)
}

func call(method string, params, result any) error {
	l, err := paths.Resolve()
	if err != nil {
		return err
	}
	// No daemon is started: one that was not running has no app watching.
	conn, err := daemonclient.Dial(l, time.Second)
	if err != nil {
		return errNoDaemon
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return c.Call(ctx, method, params, result)
}

// run sends the URL for the apps to open; session is the session it runs
// in ("" outside one). It fails, naming the URL for the user to open by
// hand, when no app takes it: the program that asked then shows it too.
func run(args []string, session string, stderr io.Writer, call caller) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	url := args[0]
	var res wire.BrowserOpenResult
	err := call(wire.MethodBrowserOpen, wire.BrowserOpenParams{URL: url, SessionID: session}, &res)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "stagent open: %v; open it yourself: %s\n", err, url)
		return 1
	case res.Apps == 0:
		fmt.Fprintf(stderr, "stagent open: no app is connected to this host; open it yourself: %s\n", url)
		return 1
	}
	return 0
}
