package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

func projectContent(c *wire.Config) { c.Notify.Content = wire.ContentProject }

// At notify.content project a title is the host, the harness and the
// project's folder: none of the names that come from an instruction or that
// a program gives itself.
func TestProjectContentTitles(t *testing.T) {
	const words = "secret-plan"
	home := t.TempDir()
	mkdir := func(p string) string {
		t.Helper()
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// A linked worktree no task knows (claude --worktree, git worktree add).
	linked := mkdir(filepath.Join(home, "elsewhere", words, "sub"))
	gitdir := mkdir(filepath.Join(home, "app", ".git", "worktrees", words))
	if err := os.WriteFile(filepath.Join(home, "elsewhere", words, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := mkdir(filepath.Join(home, "worktrees"))

	for _, c := range []struct {
		name, cwd, title string
		setup            func(e *testEnv, s *wire.Session)
		then             func(e *testEnv)
	}{
		{name: "nickname from the first prompt", cwd: abs("/home/u/proj"), title: "box · claude · proj", then: func(e *testEnv) {
			e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "UserPromptSubmit", SessionID: sid,
				Payload: json.RawMessage(`{"hook_event_name":"UserPromptSubmit","prompt":"` + words + ` for the launch"}`)})
			e.d.mu.Lock()
			defer e.d.mu.Unlock()
			if got := e.d.sessions[sid].s; !strings.Contains(got.Nickname, words) || !got.NicknameAuto {
				t.Fatalf("not named by its prompt: %+v", got)
			}
		}},
		{name: "nickname set", cwd: abs("/home/u/proj"), title: "box · claude · proj", then: func(e *testEnv) {
			c, _ := e.client()
			call(t, c, wire.MethodSessionSetNickname, setNickname(sid, words), nil)
		}},
		{name: "a task's worktree and name", cwd: abs("/home/u/wt/" + words), title: "box · claude · repo", setup: func(e *testEnv, s *wire.Session) {
			c, _ := e.client()
			p := issueTask(abs("/home/u/repo"), 0, "00000000000000a1")
			p.Kind, p.Name, p.Branch, p.Worktree = wire.TaskKindName, words, words, abs("/home/u/wt/"+words)
			registerTask(t, c, p)
		}},
		{name: "the worktree folder", cwd: filepath.Join(folder, "app2", words), title: "box · claude · app2"},
		{name: "a linked worktree", cwd: linked, title: "box · claude · app"},
		{name: "a program's own name", cwd: abs("/home/u/proj"), title: "box · other · proj", setup: func(_ *testEnv, s *wire.Session) {
			s.Harness, s.Command = "", []string{"bash"}
			s.Program = &wire.ProgramStatus{Root: &wire.StatusRecord{App: words, Title: words, State: wire.ProgramWorking}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, reqs := pushEnv(t, func(cfg *wire.Config) {
				projectContent(cfg)
				cfg.WorktreeFolder = folder
			}, Options{PrepareGrace: time.Minute})
			s := testSession(sid)
			s.Cwd = c.cwd
			if c.setup != nil {
				c.setup(e, &s)
			}
			h := e.register(s)
			if c.then != nil {
				c.then(e)
			}
			h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sid, ExitCode: 2})
			if r := wantPush(t, reqs, c.name, sid, "Exited with code 2"); r.title != c.title {
				t.Errorf("titled %q, want %q", r.title, c.title)
			}
		})
	}
}
