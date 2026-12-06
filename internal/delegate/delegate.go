// Package delegate is the agents' way into delegation requests (ADR 0030):
// `stagent delegate`, a command any harness with a shell can run, and
// `stagent mcp`, an MCP stdio server with the tools delegate_task and
// delegation_status. Both call the daemon's delegation.open and
// delegation.get from the agent's own process tree, which is how the
// daemon tells the agent and the session that ask.
package delegate

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

const usage = `usage:
  stagent delegate [--title T] [--role R] [--harness claude|codex|omp] [--model M]
                   [--isolation worktree|shared] [--permission read|write]
                   [--id CLIENT_REQUEST_ID] [--] <task…>
                      ask the user to start another agent on <task> (read from
                      stdin when it is - or missing); answers at once with the
                      request's id; the outcome comes back as a message later
  stagent delegate show <id>
                      the request: its state, the child's session, task and
                      branch, and the child's last reply
  stagent delegate list
                      the requests of this agent's conversation
`

// daemonWait bounds reaching the daemon (starting it when needed), callWait
// one request.
const (
	daemonWait = 10 * time.Second
	callWait   = 30 * time.Second
)

// Main is `stagent delegate`.
func Main(args []string) int {
	return run(args, os.Stdin, os.Stdout, os.Stderr, call)
}

// caller calls a daemon method.
type caller func(method string, params, result any) error

// call calls the daemon on a connection of its own.
func call(method string, params, result any) error {
	l, err := paths.Resolve()
	if err != nil {
		return err
	}
	conn, err := daemonclient.DialOrStart(l, daemonWait)
	if err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), callWait)
	defer cancel()
	return c.Call(ctx, method, params, result)
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer, call caller) int {
	if len(args) > 0 {
		switch args[0] {
		case "show":
			if len(args) != 2 {
				fmt.Fprint(stderr, usage)
				return 2
			}
			var res wire.Delegation
			return reply(stdout, stderr, call(wire.MethodDelegationGet, wire.DelegationRef{ID: args[1]}, &res), res)
		case "list":
			if len(args) != 1 {
				fmt.Fprint(stderr, usage)
				return 2
			}
			var res wire.DelegationListResult
			return reply(stdout, stderr, call(wire.MethodDelegationList, wire.DelegationListParams{Mine: true}, &res), res)
		case "help", "-h", "--help":
			fmt.Fprint(stdout, usage)
			return 0
		}
	}
	fs := flag.NewFlagSet("stagent delegate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	var p wire.DelegationOpenParams
	fs.StringVar(&p.Title, "title", "", "")
	fs.StringVar(&p.Role, "role", "", "")
	fs.StringVar(&p.Harness, "harness", "", "")
	fs.StringVar(&p.Model, "model", "", "")
	fs.StringVar(&p.Isolation, "isolation", "", "")
	fs.StringVar(&p.Permission, "permission", "", "")
	fs.StringVar(&p.ClientRequestID, "id", "", "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p.Task = strings.Join(fs.Args(), " ")
	if p.Task == "" || p.Task == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, wire.DelegationTaskMax+1))
		if err != nil {
			fmt.Fprintln(stderr, "stagent delegate:", err)
			return 1
		}
		p.Task = string(b)
	}
	var res wire.DelegationOpenResult
	return reply(stdout, stderr, call(wire.MethodDelegationOpen, p, &res), res)
}

// reply prints res as JSON, or err.
func reply(stdout, stderr io.Writer, err error, res any) int {
	if err != nil {
		if we, ok := errors.AsType[*wire.Error](err); ok {
			fmt.Fprintf(stderr, "stagent delegate: %s: %s\n", we.Code, we.Message)
		} else {
			fmt.Fprintln(stderr, "stagent delegate:", err)
		}
		return 1
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Fprintf(stdout, "%s\n", b)
	return 0
}
