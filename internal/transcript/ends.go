package transcript

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// endsRead bounds how much of a transcript ReadEnds reads from each of its
// ends: a turn longer than that gives its request, or its reply, alone.
const endsRead = 16 << 20

// Exchange is what the user asked and what the agent last said about it.
type Exchange struct {
	User  string // messages sent with no reply between them, joined
	Reply string // the agent's last text before the user's next message
}

// Ends are the two ends of a conversation.
type Ends struct {
	First, Last Exchange
	// Single: the conversation has one exchange (First and Last are it).
	Single bool
	// Question is what the agent asked last and nobody answered ("" when
	// it waits for no answer).
	Question string
	// LastUserKey tells the user's last message from another.
	LastUserKey string
}

// record is one record of a transcript as ReadEnds reads it.
type record struct {
	user     string // what the user wrote (an answer to a question is not)
	userAt   int64
	command  bool   // user is a command (Entry.command)
	reply    string // the agent's text
	worked   bool   // the agent did something: a text, or a tool call
	question string // the agent's question
	answered bool   // a question was answered or dismissed
}

func readRecord(harness string, line []byte) record {
	var r record
	var user, reply []string
	for _, e := range parseEntries(harness, line, nil) {
		switch {
		case e.Ask != nil && e.Ask.Kind == wire.AskAnswer:
			r.answered = true
		case e.Ask != nil && e.Ask.Kind == wire.AskQuestion:
			r.question, r.worked = e.Text, true
		case e.Role == RoleUser:
			if t := withImageRows(e.Text, len(e.Images)); t != "" {
				user, r.userAt, r.command = append(user, t), e.Time, e.command
			}
		case e.Role == RoleAssistant:
			r.worked = true
			if e.Text != "" {
				reply = append(reply, e.Text)
			}
		case e.Role == RoleTool:
			r.worked = true
		}
	}
	r.user, r.reply = strings.Join(user, "\n\n"), strings.Join(reply, "\n\n")
	return r
}

// LastUserKey is ReadEnds' Ends.LastUserKey, without the first exchange.
func LastUserKey(path, harness string) (key string, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	var ends Ends
	_, ok, err = ends.readLast(f, harness, completeEnd(f, st.Size()))
	return ends.LastUserKey, ok, err
}

// ReadEnds reads the first and the last exchange of harness's transcript at
// path, from its two ends: a long conversation costs what those turns do. A
// command the agent did not work on (/model, /exit) is in no exchange.
// ok is false when the user wrote nothing in what was read of its end.
func ReadEnds(path, harness string) (ends Ends, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return Ends{}, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Ends{}, false, err
	}
	end := completeEnd(f, st.Size())
	lastAt, ok, err := ends.readLast(f, harness, end)
	if err != nil || !ok {
		return Ends{}, false, err
	}
	firstAt, err := ends.readFirst(f, harness, end)
	if err != nil {
		return Ends{}, false, err
	}
	if firstAt < 0 || firstAt >= lastAt {
		ends.First, ends.Single = ends.Last, true
	}
	return ends, true, nil
}

// readLast reads the last exchange, backwards from end, and returns the
// offset of its first record; ok is false when no user message is there.
func (x *Ends) readLast(f io.ReaderAt, harness string, end int64) (at int64, ok bool, err error) {
	var user []string // newest first
	worked := false   // the agent did something after what was read so far
	settled := false  // something came after a question, so it waits no more
	sc := newReverseScanner(f, end)
	for {
		line, start, more, err := sc.prev()
		if err != nil {
			return 0, false, err
		}
		if !more || end-start > endsRead {
			break
		}
		r := readRecord(harness, line)
		if len(user) > 0 && r.worked {
			break
		}
		if r.command && (!worked || len(user) > 0) {
			continue
		}
		worked = worked || r.worked
		if r.question != "" && !settled {
			x.Question = r.question
		}
		if r.user != "" || r.answered || r.worked {
			settled = true
		}
		if len(user) == 0 && x.Last.Reply == "" {
			x.Last.Reply = r.reply
		}
		if r.user != "" {
			if len(user) == 0 {
				x.LastUserKey = userKey(r.userAt, r.user)
			}
			user, at = append(user, r.user), start
		}
	}
	slices.Reverse(user)
	x.Last.User = strings.Join(user, "\n\n")
	return at, len(user) > 0, nil
}

// readFirst reads the first exchange and returns the offset of its first
// record (-1: no user message there).
func (x *Ends) readFirst(f io.ReaderAt, harness string, end int64) (int64, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(f, 0, min(end, endsRead)), readChunk)
	at, pos := int64(-1), int64(0)
	var user []string
	worked, command := false, false // command: user is one
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		r := readRecord(harness, bytes.TrimSpace(line))
		if r.user != "" {
			if worked && len(user) > 0 {
				break
			}
			if command {
				user = nil
			}
			command = r.command
			if len(user) == 0 {
				at = pos
			}
			user = append(user, r.user)
		}
		if len(user) > 0 {
			worked = worked || r.worked
			if r.reply != "" {
				x.First.Reply = r.reply
			}
		}
		pos += int64(len(line))
		if err != nil {
			break
		}
	}
	x.First.User = strings.Join(user, "\n\n")
	return at, nil
}

func userKey(at int64, text string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s", at, text))
	return hex.EncodeToString(sum[:8])
}
