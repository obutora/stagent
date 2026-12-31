package scrollback

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// The time index: beside each segment (<start>.seg) a text file
// (<start>.idx) tells when its bytes were written and how large the
// terminal was, one line each:
//
//	t <offset> <unix ms>       the output from offset on was written then
//	s <offset> <cols> <rows>   the terminal had this size from offset on
//
// Every file starts with the size in force at its segment, so an index
// goes with its segment and the output that is left can still be drawn.
// The output is what matters: an index that cannot be written ends, the
// segments go on.

const idxExt = ".idx"

// pointEvery is the least time between two points.
const pointEvery = time.Second

// Point says that the output from Offset on was written At (unix ms), up
// to the next point's, less than pointEvery later or after a silence.
type Point struct{ Offset, At int64 }

// Size is the size the terminal had from Offset on.
type Size struct {
	Offset     int64
	Cols, Rows int
}

// Index is what a session's index files tell of its retained output
// [First, End). Points and Sizes are empty for the output of a holder that
// kept none.
type Index struct {
	First, End int64
	Points     []Point
	Sizes      []Size
}

func (s *Store) idxPath(start int64) string {
	return strings.TrimSuffix(s.segPath(start), segExt) + idxExt
}

// openIndex starts the index of the segment that starts at the stream end
// (s.mu held).
func (s *Store) openIndex() {
	s.closeIndex()
	f, err := os.OpenFile(s.idxPath(s.end), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND|oNoFollow, 0o600)
	if err != nil {
		return
	}
	s.idx = f
	if s.cols > 0 {
		s.writeIndex("s %d %d %d\n", s.end, s.cols, s.rows)
	}
}

func (s *Store) closeIndex() {
	if s.idx != nil {
		s.idx.Close()
		s.idx = nil
	}
}

func (s *Store) writeIndex(format string, args ...any) {
	if s.idx == nil {
		return
	}
	if _, err := fmt.Fprintf(s.idx, format, args...); err != nil {
		s.closeIndex()
	}
}

// stamp adds a point at the stream end when the last one is pointEvery old
// (s.mu held).
func (s *Store) stamp() {
	now := s.now()
	if since := now.Sub(s.stamped); since >= 0 && since < pointEvery {
		return
	}
	s.stamped = now
	s.writeIndex("t %d %d\n", s.end, now.UnixMilli())
}

// Resize records that the output from the stream end on is written to a
// terminal of cols × rows.
func (s *Store) Resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols == s.cols && rows == s.rows {
		return
	}
	s.cols, s.rows = cols, rows
	s.writeIndex("s %d %d %d\n", s.end, cols, rows)
}

// ReadIndex reads the index the store of dir keeps, or left there, without
// opening the store. A directory that does not exist is os.ErrNotExist.
func ReadIndex(dir string) (Index, error) {
	s, err := scan(dir)
	if err != nil {
		return Index{}, err
	}
	ix := Index{First: s.first(), End: s.end}
	for _, sg := range s.segs {
		b, err := os.ReadFile(s.idxPath(sg.start))
		if errors.Is(err, os.ErrNotExist) {
			continue // an older holder's, or dropped since the scan
		}
		if err != nil {
			return Index{}, err
		}
		for line := range bytes.Lines(b) {
			ix.add(string(line))
		}
	}
	return ix, nil
}

// add takes one line of an index file; one cut short (no newline yet) is
// passed over.
func (ix *Index) add(line string) {
	if !strings.HasSuffix(line, "\n") {
		return
	}
	var p Point
	if n, _ := fmt.Sscanf(line, "t %d %d\n", &p.Offset, &p.At); n == 2 {
		ix.Points = append(ix.Points, p)
		return
	}
	var z Size
	if n, _ := fmt.Sscanf(line, "s %d %d %d\n", &z.Offset, &z.Cols, &z.Rows); n != 3 {
		return
	}
	if n := len(ix.Sizes); n > 0 {
		last := &ix.Sizes[n-1]
		if last.Cols == z.Cols && last.Rows == z.Rows {
			return // a segment's first line repeats it
		}
		if last.Offset == z.Offset {
			last.Cols, last.Rows = z.Cols, z.Rows
			return
		}
	}
	ix.Sizes = append(ix.Sizes, z)
}

// Bounds is Store.Bounds of the store of dir, zeros when there is none.
func Bounds(dir string) (first, end int64) {
	s, err := scan(dir)
	if err != nil {
		return 0, 0
	}
	return s.first(), s.end
}
