// Package askcli is `stagent ask`: a script on the host asks the phone a
// choice question (ホストからの質問) and gets the choice picked on its
// standard output. The question goes to the daemon over local IPC only
// (ask.open), and from there to the app over the bridge, inside SSH.
package askcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// Exit statuses of `stagent ask`.
const (
	ExitChosen     = 0 // a choice was picked: it is on stdout
	ExitDismissed  = 1 // the question was closed without a choice
	ExitTimedOut   = 2 // nobody answered within the timeout
	ExitNoAnswerer = 3 // nobody would see it: no app in the foreground watches the host and questions are not pushed
	ExitRefused    = 4 // refused: a coding agent's process, past the limits, turned off for this host, too many waiting, an unsafe stagent location, Windows
	ExitFailed     = 5 // the question could not be asked: the daemon did not answer or the connection broke
)

// daemonStartWait bounds starting the daemon when none runs.
const daemonStartWait = 5 * time.Second

const usage = `usage: stagent ask <question> --choice <value> --choice <value> [...] [--timeout <seconds>]

Asks the question on the phones running SSH Term that watch this host and
prints the choice picked. A push notification says that a question came
(nothing of it) when no app has the host open in the foreground.

  --choice <value>    a choice (2 to 6, each up to 40 characters)
  --timeout <seconds> how long to wait for an answer (default 600)

exit status: 0 a choice was picked (printed), 1 closed without a choice,
2 timed out, 3 no phone can answer (no app has this host open in the
foreground and questions are not pushed), 4 refused (run by a coding agent, past the limits,
questions from this host turned off, an unsafe stagent location), 5 failed
`

// env is what run uses of the host; tests replace it.
type env struct {
	layout *paths.Layout
	dial   func(l *paths.Layout) (net.Conn, error)
	from   func() wire.AskFrom
	goos   string
}

// Main runs `stagent ask`.
func Main(args []string) int {
	l, err := paths.Resolve()
	if err != nil {
		fmt.Fprintf(os.Stderr, "stagent ask: %v\n", err)
		return ExitFailed
	}
	return run(args, os.Stdout, os.Stderr, env{
		layout: l,
		dial:   func(l *paths.Layout) (net.Conn, error) { return daemonclient.DialOrStart(l, daemonStartWait) },
		from:   caller,
		goos:   runtime.GOOS,
	})
}

func run(args []string, stdout, stderr io.Writer, e env) int {
	p, help, err := parse(args)
	if help {
		fmt.Fprint(stdout, usage)
		return ExitChosen
	}
	if err != nil {
		fmt.Fprintf(stderr, "stagent ask: %v\n\n%s", err, usage)
		return ExitRefused
	}
	if !wire.AsksServedOn(e.goos) {
		fmt.Fprintln(stderr, "stagent ask: questions are asked from Linux and macOS hosts only")
		return ExitRefused
	}
	// The run directory must be ours and private before anything is sent:
	// whoever could reach it could read the question or answer it.
	if err := e.layout.EnsureDirs(); err != nil {
		fmt.Fprintf(stderr, "stagent ask: %v\n", err)
		if refusedLocation(err) {
			return ExitRefused
		}
		return ExitFailed
	}
	conn, err := e.dial(e.layout)
	if err != nil {
		fmt.Fprintf(stderr, "stagent ask: %v\n", err)
		if refusedLocation(err) {
			return ExitRefused
		}
		return ExitFailed
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	p.From = e.from()
	var res wire.AskOpenResult
	if err := c.Call(context.Background(), wire.MethodAskOpen, p, &res); err != nil {
		fmt.Fprintf(stderr, "stagent ask: %v\n", err)
		return exitOf(err)
	}
	switch res.Reason {
	case wire.AskReasonAnswered:
		fmt.Fprintln(stdout, res.Choice)
		return ExitChosen
	case wire.AskReasonExpired:
		fmt.Fprintln(stderr, "stagent ask: nobody answered in time")
		return ExitTimedOut
	}
	return ExitDismissed
}

// refusedLocation reports whether err refuses a stagent location: another
// user's, or ours but not private.
func refusedLocation(err error) bool {
	var unsafe *paths.UnsafeDirError
	return errors.Is(err, paths.ErrForeignOwner) || errors.As(err, &unsafe)
}

// exitOf is the exit status of a failed ask.open.
func exitOf(err error) int {
	var we *wire.Error
	if !errors.As(err, &we) {
		return ExitFailed // the connection broke
	}
	switch we.Code {
	case wire.ErrNoAnswerer:
		return ExitNoAnswerer
	case wire.ErrAgentRefused, wire.ErrBadRequest, wire.ErrRefused, wire.ErrUnsupported, wire.ErrForeignOwner:
		return ExitRefused
	}
	return ExitFailed
}

// parse reads `<question> --choice v ... [--timeout s]`; flags may come
// before or after the question, and "--" ends them.
func parse(args []string) (p wire.AskOpenParams, help bool, err error) {
	var prompt []string
	timeout := int64(wire.AskTimeoutDef / 1000)
	value := func(i *int, name string) (string, error) {
		a := args[*i]
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, nil
		}
		if *i+1 >= len(args) {
			return "", fmt.Errorf("%s needs a value", name)
		}
		*i++
		return args[*i], nil
	}
	flags := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !flags || !strings.HasPrefix(a, "-") || a == "-":
			prompt = append(prompt, a)
		case a == "--":
			flags = false
		case a == "-h" || a == "--help":
			return p, true, nil
		case a == "--choice" || strings.HasPrefix(a, "--choice="):
			v, err := value(&i, "--choice")
			if err != nil {
				return p, false, err
			}
			p.Choices = append(p.Choices, v)
		case a == "--timeout" || strings.HasPrefix(a, "--timeout="):
			v, err := value(&i, "--timeout")
			if err != nil {
				return p, false, err
			}
			if timeout, err = strconv.ParseInt(v, 10, 64); err != nil || timeout < 1 || timeout > wire.AskTimeoutMax/1000 {
				return p, false, fmt.Errorf("--timeout must be 1 to %d seconds", wire.AskTimeoutMax/1000)
			}
		default:
			return p, false, fmt.Errorf("unknown flag %q", a)
		}
	}
	if len(prompt) != 1 {
		return p, false, errors.New("give the question as one argument (quote it)")
	}
	p.Prompt = prompt[0]
	p.TimeoutMs = timeout * 1000
	return p, false, nil
}

// caller is who asks: the command line of the process that ran `stagent
// ask` (the script), the working directory and the stagent session it runs
// in, if any.
func caller() wire.AskFrom {
	var f wire.AskFrom
	f.Cwd, _ = os.Getwd()
	f.SessionID = os.Getenv("STAGENT_SESSION_ID")
	ppid := os.Getppid()
	if argv, err := ptable.Argv(ppid); err == nil && len(argv) > 0 {
		f.Command = strings.Join(argv, " ")
	} else if proc, ok := ptable.Process(ppid); ok {
		f.Command = proc.Name
	}
	return f
}
