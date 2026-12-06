package delegate

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// recorder is a daemon that records the calls and answers with res or err.
type recorder struct {
	method string
	params json.RawMessage
	res    any
	err    error
}

func (r *recorder) call(method string, params, result any) error {
	r.method = method
	r.params, _ = json.Marshal(params)
	if r.err != nil {
		return r.err
	}
	b, _ := json.Marshal(r.res)
	return json.Unmarshal(b, result)
}

// `stagent delegate` asks with its flags and words, or the task on stdin;
// show and list read; a refusal is its code and message on stderr.
func TestDelegateCommand(t *testing.T) {
	r := &recorder{res: wire.DelegationOpenResult{DelegationID: "dlg_1", State: wire.DelegationPending}}
	var out, errOut bytes.Buffer
	code := run([]string{"--title", "T", "--isolation", "shared", "--permission", "write", "--id", "r1", "--", "fix", "-the", "bug"},
		strings.NewReader(""), &out, &errOut, r.call)
	var p wire.DelegationOpenParams
	json.Unmarshal(r.params, &p)
	if code != 0 || r.method != wire.MethodDelegationOpen || p.Task != "fix -the bug" || p.Title != "T" ||
		p.Isolation != wire.IsolationShared || p.Permission != wire.PermissionWrite || p.ClientRequestID != "r1" {
		t.Fatalf("code %d, %s %s", code, r.method, r.params)
	}
	if !strings.Contains(out.String(), `"delegation_id": "dlg_1"`) {
		t.Fatalf("out %s", out.String())
	}

	run([]string{"-"}, strings.NewReader("line 1\nline 2\n"), &out, &errOut, r.call)
	json.Unmarshal(r.params, &p)
	if p.Task != "line 1\nline 2\n" {
		t.Fatalf("stdin task %q", p.Task)
	}

	r = &recorder{res: wire.Delegation{ID: "dlg_1"}}
	if run([]string{"show", "dlg_1"}, nil, &out, &errOut, r.call); r.method != wire.MethodDelegationGet || string(r.params) != `{"id":"dlg_1"}` {
		t.Fatalf("show: %s %s", r.method, r.params)
	}
	if run([]string{"list"}, nil, &out, &errOut, r.call); r.method != wire.MethodDelegationList || string(r.params) != `{"mine":true}` {
		t.Fatalf("list: %s %s", r.method, r.params)
	}

	errOut.Reset()
	r = &recorder{err: wire.Errorf(wire.ErrNotInSession, "no session")}
	if code := run([]string{"x"}, nil, &out, &errOut, r.call); code != 1 || errOut.String() != "stagent delegate: not_in_session: no session\n" {
		t.Fatalf("refusal: %d %q", code, errOut.String())
	}
}

// The MCP server lists its two tools, always loaded, and calls the daemon
// with their arguments, also when a client sends them as a JSON string;
// the daemon's refusal is a tool error.
func TestMCPServer(t *testing.T) {
	r := &recorder{res: wire.DelegationOpenResult{DelegationID: "dlg_1", State: wire.DelegationPending}}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"delegate_task","arguments":"{\"task\":\"look\",\"isolation\":\"shared\"}"}}`,
	}, "\n")
	var out bytes.Buffer
	if err := serveMCP(strings.NewReader(in), &out, r.call); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("replies:\n%s", out.String())
	}
	var init struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	json.Unmarshal([]byte(lines[0]), &init)
	if init.Result.ProtocolVersion != "2025-03-26" {
		t.Fatalf("initialize: %s", lines[0])
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name string         `json:"name"`
				Meta map[string]any `json:"_meta"`
			} `json:"tools"`
		} `json:"result"`
	}
	json.Unmarshal([]byte(lines[1]), &list)
	if len(list.Result.Tools) != 2 || list.Result.Tools[0].Name != toolDelegateTask || list.Result.Tools[1].Name != toolDelegationStatus ||
		list.Result.Tools[0].Meta["anthropic/alwaysLoad"] != true {
		t.Fatalf("tools/list: %s", lines[1])
	}
	var p wire.DelegationOpenParams
	json.Unmarshal(r.params, &p)
	if r.method != wire.MethodDelegationOpen || p.Task != "look" || p.Isolation != wire.IsolationShared {
		t.Fatalf("called %s %s", r.method, r.params)
	}
	if !strings.Contains(lines[2], `dlg_1`) || strings.Contains(lines[2], `"isError"`) {
		t.Fatalf("tools/call: %s", lines[2])
	}

	r = &recorder{err: wire.Errorf(wire.ErrTooMany, "5 waiting")}
	out.Reset()
	serveMCP(strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delegation_status","arguments":{"id":"dlg_1"}}}`), &out, r.call)
	if !strings.Contains(out.String(), `"isError":true`) || !strings.Contains(out.String(), "too_many: 5 waiting") || string(r.params) != `{"id":"dlg_1"}` {
		t.Fatalf("refusal: %s (params %s)", out.String(), r.params)
	}
}
