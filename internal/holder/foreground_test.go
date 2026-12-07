package holder

import (
	"errors"
	"testing"

	"github.com/obutora/stagent/internal/ptable"
)

// procs is a fake host: argv and cwd per pid, nothing else.
type procs struct {
	argv map[int][]string
	cwd  map[int]string
}

func (p procs) Argv(pid int) ([]string, error) {
	if v, ok := p.argv[pid]; ok {
		return v, nil
	}
	return nil, errors.New("gone")
}
func (p procs) Cwd(pid int) (string, error) {
	if v, ok := p.cwd[pid]; ok {
		return v, nil
	}
	return "", errors.New("denied")
}
func (procs) Exe(int) (string, error)         { return "", errors.ErrUnsupported }
func (procs) Env(int) ([]string, error)       { return nil, errors.ErrUnsupported }
func (procs) OpenFiles(int) ([]string, error) { return nil, errors.ErrUnsupported }
func (procs) Owner(int) (string, error)       { return "", errors.ErrUnsupported }

// The session's shell is pid 10 (process group 10) in /home/u/app; fg is
// the terminal's foreground process group.
func shellAnd(fg int, others ...ptable.Proc) []ptable.Proc {
	return append([]ptable.Proc{{PID: 10, PPID: 1, Name: "zsh", Pgrp: 10, Tpgid: fg}}, others...)
}

func TestForegroundProgram(t *testing.T) {
	cases := []struct {
		name    string
		table   []ptable.Proc
		src     procs
		program string
		cwd     string
	}{
		{
			name:    "shell at its prompt",
			table:   shellAnd(10),
			src:     procs{argv: map[int][]string{10: {"-zsh"}}, cwd: map[int]string{10: "/home/u/app"}},
			program: "zsh", cwd: "/home/u/app",
		},
		{
			name: "nvim with its language server",
			table: shellAnd(20,
				ptable.Proc{PID: 20, PPID: 10, Name: "nvim", Pgrp: 20, Tpgid: 20},
				ptable.Proc{PID: 21, PPID: 20, Name: "gopls", Pgrp: 20, Tpgid: 20}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}, 20: {"nvim", "main.go"}, 21: {"gopls"}},
				cwd:  map[int]string{10: "/home/u/app", 20: "/home/u/app/src", 21: "/home/u/app"},
			},
			program: "nvim", cwd: "/home/u/app/src",
		},
		{
			name: "npm run dev starting vite",
			table: shellAnd(30,
				ptable.Proc{PID: 30, PPID: 10, Name: "node", Pgrp: 30, Tpgid: 30},
				ptable.Proc{PID: 31, PPID: 30, Name: "sh", Pgrp: 30, Tpgid: 30},
				ptable.Proc{PID: 32, PPID: 31, Name: "node", Pgrp: 30, Tpgid: 30}),
			src: procs{
				// npm writes its title over its arguments.
				argv: map[int][]string{10: {"-zsh"}, 30: {"npm run dev"}, 31: {"sh", "-c", "vite"},
					32: {"node", "/home/u/app/web/node_modules/.bin/vite"}},
				cwd: map[int]string{10: "/home/u/app", 30: "/home/u/app/web", 31: "/home/u/app/web", 32: "/home/u/app/web"},
			},
			program: "vite", cwd: "/home/u/app/web",
		},
		{
			name: "native claude, whose executable is named by its version",
			table: shellAnd(40,
				ptable.Proc{PID: 40, PPID: 10, Name: "2.1.3", Pgrp: 40, Tpgid: 40}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}, 40: {"claude"}},
				cwd:  map[int]string{10: "/home/u/app", 40: "/home/u/app"},
			},
			program: "claude", cwd: "/home/u/app",
		},
		{
			name: "claude installed with npm",
			table: shellAnd(50,
				ptable.Proc{PID: 50, PPID: 10, Name: "node", Pgrp: 50, Tpgid: 50}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}, 50: {"node", "--no-warnings", "/usr/local/bin/claude", "--resume"}},
				cwd:  map[int]string{10: "/home/u/app", 50: "/home/u/app"},
			},
			program: "claude", cwd: "/home/u/app",
		},
		{
			name: "python module",
			table: shellAnd(60,
				ptable.Proc{PID: 60, PPID: 10, Name: "python3.12", Pgrp: 60, Tpgid: 60}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}, 60: {"/usr/bin/python3", "-m", "http.server", "8000"}},
				cwd:  map[int]string{10: "/home/u/app", 60: "/home/u/app"},
			},
			program: "http.server", cwd: "/home/u/app",
		},
		{
			name: "another user's program keeps the shell's directory",
			table: shellAnd(70,
				ptable.Proc{PID: 70, PPID: 10, Name: "top", Pgrp: 70, Tpgid: 70}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}},
				cwd:  map[int]string{10: "/home/u/app"},
			},
			program: "top", cwd: "/home/u/app",
		},
		{
			name: "pipeline whose first program exited",
			table: shellAnd(80,
				ptable.Proc{PID: 81, PPID: 10, Name: "less", Pgrp: 80, Tpgid: 80}),
			src: procs{
				argv: map[int][]string{10: {"-zsh"}, 81: {"less"}},
				cwd:  map[int]string{10: "/home/u/app", 81: "/home/u/app"},
			},
			program: "less", cwd: "/home/u/app",
		},
		{
			name:  "no terminal to tell",
			table: []ptable.Proc{{PID: 10, PPID: 1, Name: "pwsh.exe"}},
			src:   procs{argv: map[int][]string{10: {"pwsh.exe"}}, cwd: map[int]string{10: `C:\src`}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			program, cwd := foreground(ptable.New(c.table, c.src), 10, nil)
			if program != c.program || cwd != c.cwd {
				t.Fatalf("foreground = %q in %q, want %q in %q", program, cwd, c.program, c.cwd)
			}
		})
	}
}

// tableWalks counts the reads that need the whole process table.
type tableWalks struct {
	procView
	walks int
}

func (t *tableWalks) PIDs() []int            { t.walks++; return t.procView.PIDs() }
func (t *tableWalks) Children(pid int) []int { t.walks++; return t.procView.Children(pid) }

// A launcher whose program keeps running (npm run dev) is resolved from
// the whole table once; later looks reuse the program it settled on while
// that process lives, and resolve again once it is gone.
func TestForegroundRemembersALaunchersProgram(t *testing.T) {
	src := procs{
		argv: map[int][]string{10: {"-zsh"}, 30: {"npm run dev"}, 31: {"sh", "-c", "vite"},
			32: {"node", "/home/u/app/web/node_modules/.bin/vite"}, 33: {"node", "/home/u/app/web/node_modules/.bin/next"}},
		cwd: map[int]string{30: "/home/u/app/web", 32: "/home/u/app/web", 33: "/home/u/app/web"},
	}
	npm := ptable.Proc{PID: 30, PPID: 10, Name: "node", Pgrp: 30, Tpgid: 30}
	sh := ptable.Proc{PID: 31, PPID: 30, Name: "sh", Pgrp: 30, Tpgid: 30}
	vite := ptable.Proc{PID: 32, PPID: 31, Name: "node", Pgrp: 30, Tpgid: 30}
	var memo fgMemo
	look := func(table []ptable.Proc) (string, int) {
		v := &tableWalks{procView: ptable.New(table, src)}
		program, _ := foreground(v, 10, &memo)
		return program, v.walks
	}
	if program, walks := look(shellAnd(30, npm, sh, vite)); program != "vite" || walks == 0 {
		t.Fatalf("first look = %q with %d walks, want vite from the table", program, walks)
	}
	if program, walks := look(shellAnd(30, npm, sh, vite)); program != "vite" || walks != 0 {
		t.Fatalf("second look = %q with %d walks, want vite without walking", program, walks)
	}
	next := ptable.Proc{PID: 33, PPID: 31, Name: "node", Pgrp: 30, Tpgid: 30}
	if program, _ := look(shellAnd(30, npm, sh, next)); program != "next" {
		t.Fatalf("after the program restarted = %q, want next", program)
	}
}
