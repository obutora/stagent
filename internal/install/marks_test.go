package install

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

var markRe = regexp.MustCompile(`\x1b\]133;([^\x07\x1b]*)(?:\x07|\x1b\\)`)

// typeAtPrompts runs argv on a new terminal, types each line once the
// prompt ("$ ") is shown for it, and returns the OSC 133 marks of the
// output (their parameters, "D;1"). It answers the terminal queries fish
// waits for.
func typeAtPrompts(t *testing.T, argv, env, lines []string) []string {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	f, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var mu sync.Mutex
	var out []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				mu.Lock()
				out = append(out, buf[:n]...)
				mu.Unlock()
				if bytes.Contains(buf[:n], []byte("\x1b[6n")) {
					f.Write([]byte("\x1b[1;1R"))
				}
				if bytes.Contains(buf[:n], []byte("\x1b[c")) || bytes.Contains(buf[:n], []byte("\x1b[0c")) {
					f.Write([]byte("\x1b[?62;22c"))
				}
			}
			if err != nil {
				return
			}
		}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for i, l := range lines {
		for {
			mu.Lock()
			shown := bytes.Count(out, []byte("$ "))
			mu.Unlock()
			if shown > i {
				break
			}
			if time.Now().After(deadline) {
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("prompt %d not shown; output %q", i+1, out)
			}
			time.Sleep(20 * time.Millisecond)
		}
		f.Write([]byte(l + "\r"))
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the shell did not exit")
	}
	cmd.Wait()
	var marks []string
	for _, m := range markRe.FindAllSubmatch(out, -1) {
		marks = append(marks, string(m[1]))
	}
	return marks
}

// bashHasPS0 reports whether bash is 4.4 or later (PS0, which marks C).
func bashHasPS0(t *testing.T, bin string) bool {
	out, err := exec.Command(bin, "-c", `echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	var major, minor int
	if f := strings.Fields(string(out)); len(f) == 2 {
		major, _ = strconv.Atoi(f[0])
		minor, _ = strconv.Atoi(f[1])
	}
	return major > 4 || major == 4 && minor >= 4
}

// The wrapper makes bash and zsh mark each prompt (A), its command line
// (B), the command's output (C) and its end with the exit code (D), and
// leaves a shell whose prompt marks already alone.
func TestPromptMarksInBashAndZsh(t *testing.T) {
	lines := []string{"false", "true", "exit"}
	for _, sh := range []struct {
		name string
		// rc writes the startup file with pre before the block and
		// returns the shell's argv.
		rc     func(dir, bin, pre, block string) []string
		marked string // a PS1 that marks its prompts already
	}{
		{"bash", func(dir, bin, pre, block string) []string {
			rc := filepath.Join(dir, "rc")
			writeFile(t, rc, pre+block)
			return []string{bin, "--noprofile", "--rcfile", rc, "-i"}
		}, `PS1='\[\e]133;A\a\]$ '` + "\n"},
		{"zsh", func(dir, bin, pre, block string) []string {
			writeFile(t, filepath.Join(dir, ".zshrc"), pre+block)
			return []string{bin, "-i"}
		}, `PS1=$'%{\e]133;A\a%}$ '` + "\n"},
	} {
		t.Run(sh.name, func(t *testing.T) {
			bin, err := exec.LookPath(sh.name)
			if err != nil {
				t.Skip(sh.name + " not available")
			}
			dir, stagent := fakePrograms(t)
			env := []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir, "ZDOTDIR=" + dir, "TERM=xterm-256color"}
			got := typeAtPrompts(t, sh.rc(dir, bin, "PS1='$ '\n", posixBlock(stagent)), env, lines)
			want := []string{"D;0", "A", "B", "C", "D;1", "A", "B", "C", "D;0", "A", "B", "C"}
			if sh.name == "bash" && !bashHasPS0(t, bin) {
				want = slices.DeleteFunc(want, func(m string) bool { return m == "C" })
			}
			if !slices.Equal(got, want) {
				t.Errorf("marks %q, want %q", got, want)
			}

			got = typeAtPrompts(t, sh.rc(dir, bin, sh.marked, posixBlock(stagent)), env, lines)
			if want := []string{"A", "A", "A"}; !slices.Equal(got, want) {
				t.Errorf("prompt marked already: marks %q, want only its own %q", got, want)
			}

			dumb := append(slices.Clip(env[:3]), "TERM=dumb")
			if got := typeAtPrompts(t, sh.rc(dir, bin, "PS1='$ '\n", posixBlock(stagent)), dumb, lines); len(got) != 0 {
				t.Errorf("TERM=dumb: marks %q, want none", got)
			}
		})
	}
}

// fish 4 marks its prompts itself and is left alone; fish 3 gets the
// marks from the wrapper, B after the prompt (forced here on a fish 4 to
// check them).
func TestPromptMarksInFish(t *testing.T) {
	bin, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not available")
	}
	out, err := exec.Command(bin, "-c", "echo $FISH_VERSION").Output()
	if err != nil {
		t.Fatal(err)
	}
	fish4 := !regexp.MustCompile(`^[0-3]\.`).Match(out)
	dir, stagent := fakePrograms(t)
	rc := filepath.Join(dir, "rc.fish")
	env := []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir, "TERM=xterm-256color"}
	run := func(extra string) []string {
		writeFile(t, rc, "function fish_prompt; echo -n '$ '; end\n"+fishFile(stagent)+extra)
		return typeAtPrompts(t, []string{bin, "--no-config", "-i", "-C", "source " + fishQuote(rc)}, env, []string{"false", "true", "exit"})
	}
	ours := func(marks []string) []string {
		return slices.DeleteFunc(slices.Clone(marks), func(m string) bool { return m != "A" && m != "B" && m != "C" })
	}
	got := run("")
	if fish4 {
		// fish 4's own B is bare too: one per prompt.
		if o := ours(got); !slices.Equal(o, []string{"B", "B", "B"}) {
			t.Fatalf("fish 4: the wrapper added marks %q to the shell's own %q", o, got)
		}
		// Forced as on fish 3: its marks come on top of fish's own.
		got = run("__stagent_marks_install\n")
		if want := []string{"A", "B", "B", "C", "A", "B", "B", "C", "A", "B", "B", "C"}; !slices.Equal(ours(got), want) {
			t.Errorf("forced: marks %q, want bare A, B (besides fish's) and C %q", got, want)
		}
		if n := slices.Index(got, "D;1"); n < 0 || !slices.Contains(got[n+1:], "D;1") {
			t.Errorf("forced: marks %q, want the wrapper's D;1 besides fish's", got)
		}
		return
	}
	if want := []string{"A", "B", "C", "A", "B", "C", "A", "B", "C"}; !slices.Equal(ours(got), want) || !slices.Contains(got, "D;1") {
		t.Errorf("fish 3: marks %q", got)
	}
}
