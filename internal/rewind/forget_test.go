package rewind

import (
	"context"
	"strings"
	"testing"
	"time"
)

const (
	sessionA = "00000000000000a1"
	sessionB = "00000000000000b2"
)

// newRepoWithStates is a repository with a branch, a tag, another tool's ref
// and states of sessionA and sessionB. It returns the repository's directory
// too (Tree.Repo).
func newRepoWithStates(t *testing.T) (r *repo, dir string) {
	t.Helper()
	r = newRepo(t)
	r.write("a", "1")
	r.commit()
	r.git("branch", "topic")
	r.git("tag", "v1")
	for _, ref := range []string{
		TurnRef(sessionA, 1), RestoreRef(sessionA, 1), TurnRef(sessionB, 1), "refs/stagent-relay/x",
	} {
		r.git("update-ref", ref, "HEAD")
	}
	return r, r.open().Repo
}

func (r *repo) refs() string {
	r.t.Helper()
	return r.git("for-each-ref", "--format=%(refname)")
}

func TestForgetDeletesOnlyTheStatesOfTheSessions(t *testing.T) {
	r, dir := newRepoWithStates(t)
	if err := Forget(context.Background(), dir, sessionA); err != nil {
		t.Fatal(err)
	}
	want := "refs/heads/main\nrefs/heads/topic\nrefs/stagent-relay/x\n" + TurnRef(sessionB, 1) + "\nrefs/tags/v1"
	if got := r.refs(); got != want {
		t.Fatalf("refs %q, want %q", got, want)
	}
}

// What is no session id names no state, and might reach further than one
// session: the user's branches and tags must survive any such call.
func TestForgetWithoutASessionIDDeletesNothing(t *testing.T) {
	for name, sessions := range map[string][]string{
		"none":           nil,
		"empty":          {""},
		"star":           {"*"},
		"stars":          {strings.Repeat("*", 16)},
		"slash":          {"/"},
		"parent":         {"../../heads"},
		"part of an id":  {sessionA[:15]},
		"below an id":    {sessionA + "/1"},
		"uppercase":      {strings.ToUpper(sessionA)},
		"beside a right": {sessionA, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, dir := newRepoWithStates(t)
			before := r.refs()
			if err := Forget(context.Background(), dir, sessions...); err == nil {
				t.Error("no error")
			}
			if got := r.refs(); got != before {
				t.Fatalf("refs %q, want all of %q", got, before)
			}
		})
	}
}

// A state goes for its age only when its session is named: another
// installation may keep its own longer in the same repository.
func TestPruneDeletesOnlyOldStatesOfTheSessions(t *testing.T) {
	r, dir := newRepoWithStates(t)
	before := r.refs()
	if err := Prune(context.Background(), dir, time.Now().Add(-time.Hour), sessionA); err != nil || r.refs() != before {
		t.Fatalf("pruning what is an hour old left %q (%v), want %q", r.refs(), err, before)
	}
	if err := Prune(context.Background(), dir, time.Now().Add(time.Hour), sessionA); err != nil {
		t.Fatal(err)
	}
	want := "refs/heads/main\nrefs/heads/topic\nrefs/stagent-relay/x\n" + TurnRef(sessionB, 1) + "\nrefs/tags/v1"
	if got := r.refs(); got != want {
		t.Fatalf("refs %q, want %q", got, want)
	}
}
