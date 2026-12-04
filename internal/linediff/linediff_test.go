package linediff

import (
	"strconv"
	"strings"
	"testing"
)

func TestUnified(t *testing.T) {
	cases := []struct {
		name     string
		old, new []byte
		want     string
	}{
		{"equal", []byte("a\n"), []byte("a\n"), ""},
		{"create", nil, []byte("x\ny\n"), "--- /dev/null\n+++ f\n@@ -0,0 +1,2 @@\n+x\n+y\n"},
		{"delete", []byte("x\n"), nil, "--- f\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n"},
		{"modify with context", []byte("1\n2\n3\n4\n5\n6\n7\n8\n9\n"), []byte("1\n2\n3\n4\nFIVE\n6\n7\n8\n9\n10\n"),
			"--- f\n+++ f\n@@ -2,8 +2,9 @@\n 2\n 3\n 4\n-5\n+FIVE\n 6\n 7\n 8\n 9\n+10\n"},
		{"separate hunks", []byte("a\n1\n2\n3\n4\n5\n6\n7\n8\nb\n"), []byte("A\n1\n2\n3\n4\n5\n6\n7\n8\nB\n"),
			"--- f\n+++ f\n@@ -1,4 +1,4 @@\n-a\n+A\n 1\n 2\n 3\n@@ -7,4 +7,4 @@\n 6\n 7\n 8\n-b\n+B\n"},
		{"missing final newline", []byte("a\nb"), []byte("a\nb\n"),
			"--- f\n+++ f\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Unified("f", c.old, c.new); got != c.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// Beyond maxDiffD the middle is replaced wholesale, still a valid diff.
func TestUnifiedLargeRewrite(t *testing.T) {
	var a, b strings.Builder
	for i := range 2000 {
		a.WriteString("old " + strconv.Itoa(i) + "\n")
		b.WriteString("new " + strconv.Itoa(i) + "\n")
	}
	d := Unified("f", []byte(a.String()), []byte(b.String()))
	if !strings.HasPrefix(d, "--- f\n+++ f\n@@ -1,2000 +1,2000 @@\n-old 0\n") || strings.Count(d, "\n+new ") != 2000 {
		t.Fatalf("unexpected diff head: %.80q", d)
	}
}

// Hunks are the diff without its file header.
func TestHunks(t *testing.T) {
	if got, want := Hunks([]byte("a\nb\nc\n"), []byte("a\nB\nc\n")), "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"; got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := Hunks([]byte("a\n"), []byte("a\n")); got != "" {
		t.Fatalf("equal texts: %q", got)
	}
}

// Count counts changed lines only, not the context they share.
func TestCount(t *testing.T) {
	cases := []struct {
		old, new       string
		added, removed int
	}{
		{"1\n2\n3\n", "1\nTWO\n3\n4\n", 2, 1},
		{"", "x\ny\n", 2, 0},
		{"x\ny\n", "", 0, 2},
		{"same\n", "same\n", 0, 0},
	}
	for _, c := range cases {
		if a, r := Count([]byte(c.old), []byte(c.new)); a != c.added || r != c.removed {
			t.Errorf("Count(%q, %q) = +%d -%d, want +%d -%d", c.old, c.new, a, r, c.added, c.removed)
		}
	}
}
