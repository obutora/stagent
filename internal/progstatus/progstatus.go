// Package progstatus implements `stagent status`: it writes one program
// status report (OSC 7501) to the terminal, so a shell script can say what
// it is doing. The holder of a stagent session reads it like any program's
// report (PROTOCOL.md "Program status").
package progstatus

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/detect"
	"github.com/obutora/stagent/internal/wire"
)

const usage = `usage: stagent status [--id ID] [--kind permission|question|auth] [--progress N]
                      [--app NAME] [--title TEXT] <state> [message]

Writes a program status report (OSC 7501) to standard output.
  state     idle | working | done | blocked | error | clear
  message   one line of what the program is doing, waiting for or finished
`

// Main runs `stagent status` with args.
func Main(args []string) int {
	return run(args, os.Stdout, os.Stderr)
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	id := fs.String("id", "", "the record's id (`a/b`: b is a child of a); none: the root record")
	kind := fs.String("kind", "", "with blocked: what it waits for")
	progress := fs.Int("progress", -1, "with working or blocked: 0 to 100")
	app := fs.String("app", "", "the program's identifier (cargo, terraform)")
	title := fs.String("title", "", "a short label for the record")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fs.Usage()
		return 2
	}
	msg := ""
	if fs.NArg() == 2 {
		msg = fs.Arg(1)
	}
	seq, err := report(fs.Arg(0), *id, *kind, *progress, *app, *title, msg)
	if err != nil {
		fmt.Fprintf(stderr, "stagent status: %v\n", err)
		return 2
	}
	if _, err := io.WriteString(stdout, seq); err != nil {
		fmt.Fprintf(stderr, "stagent status: %v\n", err)
		return 1
	}
	return 0
}

// report builds the sequence, refusing what a terminal would discard or
// drop (the protocol's limits).
func report(state, id, kind string, progress int, app, title, msg string) (string, error) {
	if !detect.ValidProgramState(state) {
		return "", fmt.Errorf("unknown state %q (idle, working, done, blocked, error, clear)", state)
	}
	pairs := []string{"state=" + state}
	if id != "" {
		if !detect.ValidProgramID(id) {
			return "", fmt.Errorf("invalid id %q: segments of 1–32 of A-Z a-z 0-9 _ . + -, joined by /, at most 8 deep and 128 bytes", id)
		}
		pairs = append(pairs, "id="+id)
	}
	if kind != "" {
		if state != wire.ProgramBlocked {
			return "", errors.New("--kind goes with blocked only")
		}
		switch kind {
		case wire.ProgramKindPermission, wire.ProgramKindQuestion, wire.ProgramKindAuth:
		default:
			return "", fmt.Errorf("unknown kind %q (permission, question, auth)", kind)
		}
		pairs = append(pairs, "kind="+kind)
	}
	if progress != -1 {
		if state != wire.ProgramWorking && state != wire.ProgramBlocked {
			return "", errors.New("--progress goes with working and blocked only")
		}
		if progress < 0 || progress > 100 {
			return "", fmt.Errorf("progress %d is not 0 to 100", progress)
		}
		pairs = append(pairs, "progress="+strconv.Itoa(progress))
	}
	if app != "" {
		if !detect.ValidProgramName(app) {
			return "", fmt.Errorf("invalid app %q: 1–32 of A-Z a-z 0-9 _ . + -", app)
		}
		pairs = append(pairs, "app="+app)
	}
	for _, f := range []struct {
		key, text string
		max       int
	}{{"title", title, detect.MaxProgramTitle}, {"msg", msg, detect.MaxProgramMsg}} {
		if f.text == "" {
			continue
		}
		if len(f.text) > f.max {
			return "", fmt.Errorf("%s is over %d bytes", f.key, f.max)
		}
		if !utf8.ValidString(f.text) {
			return "", fmt.Errorf("%s is not UTF-8", f.key)
		}
		if strings.ContainsFunc(f.text, unicode.IsControl) {
			return "", fmt.Errorf("%s has a control character (a newline or a tab?): one line only", f.key)
		}
		pairs = append(pairs, f.key+"="+base64.StdEncoding.EncodeToString([]byte(f.text)))
	}
	return "\x1b]7501;" + strings.Join(pairs, ":") + "\x1b\\", nil
}
