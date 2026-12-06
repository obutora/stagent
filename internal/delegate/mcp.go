package delegate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/obutora/stagent/internal/version"
	"github.com/obutora/stagent/internal/wire"
)

// `stagent mcp` speaks MCP over stdio (newline-delimited JSON-RPC 2.0).
// The harness starts it outside its sandbox (Claude Code sandboxes only
// its tools' commands), so a sandboxed agent reaches the daemon through it
// without opening the daemon's socket to the sandbox. Its tools are always
// loaded (anthropic/alwaysLoad) and described in a few words.

// mcpProtocol is the MCP revision answered to a client that names none.
const mcpProtocol = "2025-06-18"

// Tool names.
const (
	toolDelegateTask     = "delegate_task"
	toolDelegationStatus = "delegation_status"
)

// MCPMain is `stagent mcp`.
func MCPMain(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: stagent mcp (an MCP stdio server; harnesses start it)")
		return 2
	}
	if err := serveMCP(os.Stdin, os.Stdout, call); err != nil {
		fmt.Fprintln(os.Stderr, "stagent mcp:", err)
		return 1
	}
	return 0
}

type mcpMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON-RPC error codes.
const (
	rpcParseError     = -32700
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
)

// serveMCP answers the requests read from r on w until r ends.
func serveMCP(r io.Reader, w io.Writer, call caller) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	enc := json.NewEncoder(w)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m mcpMsg
		if err := json.Unmarshal(line, &m); err != nil {
			if err := enc.Encode(mcpMsg{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &mcpError{rpcParseError, err.Error()}}); err != nil {
				return err
			}
			continue
		}
		if len(m.ID) == 0 || m.Method == "" {
			continue // a notification, or a response to nothing we asked
		}
		res, rerr := handleMCP(m, call)
		out := mcpMsg{JSONRPC: "2.0", ID: m.ID, Result: res, Error: rerr}
		if rerr == nil && res == nil {
			out.Result = struct{}{}
		}
		if err := enc.Encode(out); err != nil {
			return err
		}
	}
	return sc.Err()
}

func handleMCP(m mcpMsg, call caller) (any, *mcpError) {
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = mcpProtocol
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "stagent", "version": version.Version},
		}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools()}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &mcpError{rpcInvalidParams, err.Error()}
		}
		args, err := toolArguments(p.Arguments)
		if err != nil {
			return toolError(err), nil
		}
		switch p.Name {
		case toolDelegateTask:
			var q wire.DelegationOpenParams
			if err := json.Unmarshal(args, &q); err != nil {
				return toolError(err), nil
			}
			var res wire.DelegationOpenResult
			return toolResult(call(wire.MethodDelegationOpen, q, &res), res), nil
		case toolDelegationStatus:
			var q wire.DelegationRef
			if err := json.Unmarshal(args, &q); err != nil {
				return toolError(err), nil
			}
			var res wire.Delegation
			return toolResult(call(wire.MethodDelegationGet, q, &res), res), nil
		}
		return nil, &mcpError{rpcInvalidParams, "unknown tool " + p.Name}
	}
	return nil, &mcpError{rpcMethodNotFound, "unknown method " + m.Method}
}

// toolArguments are a call's arguments as a JSON object: some clients send
// the object encoded as a JSON string.
func toolArguments(raw json.RawMessage) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("{}"), nil
	}
	if raw[0] != '"' {
		return raw, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if !json.Valid([]byte(s)) {
		return nil, errors.New("arguments is a string that is not JSON")
	}
	return json.RawMessage(s), nil
}

func toolResult(err error, res any) map[string]any {
	if err != nil {
		return toolError(err)
	}
	b, _ := json.Marshal(res)
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": res,
	}
}

func toolError(err error) map[string]any {
	msg := err.Error()
	if we, ok := errors.AsType[*wire.Error](err); ok {
		msg = we.Code + ": " + we.Message
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": msg}},
		"isError": true,
	}
}

// mcpTools are the tools, always loaded.
func mcpTools() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	enum := func(desc string, vs ...string) map[string]any {
		return map[string]any{"type": "string", "enum": vs, "description": desc}
	}
	meta := map[string]any{"anthropic/alwaysLoad": true}
	return []map[string]any{
		{
			"name": toolDelegateTask,
			"description": "Ask the user to start another coding agent on a task. Returns at once; " +
				"the user approves or refuses in SSH Term and the outcome comes to you as a message later. Do not poll.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task":              str("Instructions for the other agent (its first prompt)"),
					"title":             str("One line, up to 80 characters"),
					"role":              str("Shown to the user only, up to 40 characters"),
					"harness":           enum("Default: yours", wire.ScheduleHarnesses...),
					"model":             str("Passed to the harness's --model"),
					"isolation":         enum("worktree (default): own branch from your HEAD; shared: your directory", wire.IsolationWorktree, wire.IsolationShared),
					"permission":        enum("Default read; never more than yours", wire.PermissionRead, wire.PermissionWrite),
					"client_request_id": str("Repeat it to get the same request back"),
				},
				"required": []string{"task"},
			},
			"_meta": meta,
		},
		{
			"name":        toolDelegationStatus,
			"description": "Read a delegation request: its state, the other agent's branch and last reply.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"id": str("The delegation_id delegate_task returned")},
				"required":   []string{"id"},
			},
			"_meta": meta,
		},
	}
}
