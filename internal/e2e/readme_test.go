//go:build linux || darwin

package e2e

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/pathstest"
	"github.com/obutora/stagent/internal/wire"
)

// readmeBlocks returns the ```sh blocks of the README's section heading.
func readmeBlocks(t *testing.T, heading string) []string {
	t.Helper()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("README.md has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var blocks []string
	for _, p := range strings.Split(section, "```sh\n")[1:] {
		code, _, _ := strings.Cut(p, "```")
		blocks = append(blocks, code)
	}
	return blocks
}

// readmeTerminal is a terminal window: an interactive shell on a PTY.
type readmeTerminal struct {
	t    *testing.T
	ptmx *os.File
	cmd  *exec.Cmd
	out  string
}

func openReadmeTerminal(t *testing.T, shell, home string, env []string) *readmeTerminal {
	t.Helper()
	cmd := exec.Command(shell, "-i")
	cmd.Dir, cmd.Env = home, env
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 200})
	if err != nil {
		t.Fatal(err)
	}
	w := &readmeTerminal{t: t, ptmx: ptmx, cmd: cmd}
	t.Cleanup(func() {
		w.ptmx.Close()
		cmd.Process.Kill()
		cmd.Wait()
	})
	return w
}

// send types s and forgets what was shown before it.
func (w *readmeTerminal) send(s string) {
	w.t.Helper()
	w.out = ""
	if _, err := unix.Write(int(w.ptmx.Fd()), []byte(s)); err != nil {
		w.t.Fatal(err)
	}
}

// wait reads the terminal until done holds for what it showed since send.
// It polls: a master a goroutine is blocked reading would not hang up when
// closed.
func (w *readmeTerminal) wait(what string, done func(out string) bool) {
	w.t.Helper()
	defer runtime.KeepAlive(w.ptmx)
	fd := int(w.ptmx.Fd())
	buf := make([]byte, 32<<10)
	for deadline := time.Now().Add(waitLong); !done(w.out); {
		if time.Now().After(deadline) {
			w.t.Fatalf("the terminal never showed %s; it showed:\n%s", what, w.out)
		}
		if n, _ := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 100); n > 0 {
			n, _ := unix.Read(fd, buf)
			w.out += string(buf[:max(n, 0)])
		}
	}
}

func (w *readmeTerminal) waitText(text string) {
	w.t.Helper()
	w.wait(fmt.Sprintf("%q", text), func(out string) bool { return strings.Contains(out, text) })
}

var clockTime = regexp.MustCompile(`\d\d:\d\d:\d\d`)

// The README's "Try it in a terminal", pasted block by block into bash and
// zsh with nothing but a home directory: only the download is a local build.
func TestReadmeTryIt(t *testing.T) {
	const heading = "Try it in a terminal"
	blocks := readmeBlocks(t, heading)
	if len(blocks) != 5 {
		t.Fatalf("%q has %d sh blocks, want install, run, ls and attach, attach again, uninstall", heading, len(blocks))
	}
	install, run, back, again, uninstall := blocks[0], blocks[1], blocks[2], blocks[3], blocks[4]

	built, err := os.ReadFile(compileStagent(t))
	if err != nil {
		t.Fatal(err)
	}
	dist, stubs := t.TempDir(), t.TempDir()
	asset := "stagent-" + runtime.GOOS + "-" + runtime.GOARCH
	curl := "#!/bin/sh\nfor url; do :; done\nexec cp '" + dist + "'/\"${url##*/}\" .\n"
	for path, content := range map[string][]byte{
		filepath.Join(dist, asset):        built,
		filepath.Join(dist, "SHA256SUMS"): fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(built), asset),
		filepath.Join(stubs, "curl"):      []byte(curl),
	} {
		if err := os.WriteFile(path, content, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"bash", "zsh"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s not installed", name)
			}
			home := t.TempDir()
			for _, rc := range []string{".bashrc", ".zshrc"} {
				if err := os.WriteFile(filepath.Join(home, rc), []byte("PS1='ready> '\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			l := pathstest.SetHome(t, home)
			env := []string{
				"HOME=" + home, "STAGENT_HOME=" + home, "TMPDIR=" + os.TempDir(), "SHELL=" + shell,
				"PATH=" + stubs + ":/usr/bin:/bin:/usr/sbin:/sbin", "TERM=xterm-256color", "LC_ALL=C",
			}
			t.Cleanup(func() {
				ls := exec.Command(l.Bin, "ls", "--json")
				ls.Env = env
				out, _ := ls.Output()
				var left wire.SessionsListResult
				json.Unmarshal(out, &left)
				for _, s := range left.Sessions {
					syscall.Kill(s.HolderPID, syscall.SIGKILL)
				}
				shutdownDaemon(l)
			})

			first := openReadmeTerminal(t, shell, home, env)
			first.send(install)
			first.waitText(asset + ": OK")
			first.send(run)
			first.wait("the program's output", clockTime.MatchString)

			first.ptmx.Close()
			closed := time.Now()
			time.Sleep(3 * time.Second)
			reopened := time.Now()

			second := openReadmeTerminal(t, shell, home, env)
			second.send(back)
			second.wait("the kept session in stagent ls", regexp.MustCompile(`(?m)^[0-9a-f]{16} +detached `).MatchString)
			second.wait("a time from while no terminal was open", func(out string) bool {
				for at := closed.Add(time.Second); at.Before(reopened); at = at.Add(time.Second) {
					if strings.Contains(out, at.Format(time.TimeOnly)) {
						return true
					}
				}
				return false
			})
			second.send("\x1d")
			// What is typed before the prompt is back is dropped with the
			// terminal's mode.
			second.wait("the prompt after detaching", regexp.MustCompile(`(?s)\[detached\].*ready> `).MatchString)

			second.send(again)
			second.wait("the program's output again", clockTime.MatchString)
			second.send("\x03")
			second.wait("the prompt after the session's end", regexp.MustCompile(`(?s)\[session ended.*ready> `).MatchString)

			second.send(uninstall)
			second.wait("the uninstall report", regexp.MustCompile(`"remaining": \[\]`).MatchString)
			for _, p := range []string{filepath.Join(home, ".ssh-term"), l.RunDir} {
				if _, err := os.Lstat(p); !os.IsNotExist(err) {
					t.Errorf("%s is left after the uninstall (%v)", p, err)
				}
			}
			if c, err := daemonclient.Dial(l, time.Second); err == nil {
				c.Close()
				t.Error("a daemon still answers after the uninstall")
			}
		})
	}
}
