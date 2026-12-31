package scrollback

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// clocked is a store of 10-byte segments, at most 3, whose clock the test
// moves (unix ms).
func clocked(t *testing.T) (*Store, string, *int64) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sess")
	s, err := open(dir, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := new(int64)
	s.now = func() time.Time { return time.UnixMilli(*now) }
	return s, dir, now
}

func readIndex(t *testing.T, dir string) Index {
	t.Helper()
	ix, err := ReadIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func writeAt(t *testing.T, s *Store, now *int64, at int64, p string) {
	t.Helper()
	*now = at
	if _, err := s.Write([]byte(p)); err != nil {
		t.Fatal(err)
	}
}

func TestIndexKeepsAtMostOnePointASecond(t *testing.T) {
	s, dir, now := clocked(t)
	writeAt(t, s, now, 5000, "a")
	writeAt(t, s, now, 5400, "b")
	writeAt(t, s, now, 5999, "c")
	writeAt(t, s, now, 6000, "d")
	writeAt(t, s, now, 6900, "e")
	writeAt(t, s, now, 90000, "f")
	want := []Point{{0, 5000}, {3, 6000}, {5, 90000}}
	if ix := readIndex(t, dir); !reflect.DeepEqual(ix.Points, want) || ix.First != 0 || ix.End != 6 {
		t.Fatalf("index %+v, want points %v of [0,6)", ix, want)
	}
}

func TestIndexGoesWithItsSegments(t *testing.T) {
	s, dir, now := clocked(t)
	s.Resize(80, 24)
	// Ten bytes every two seconds: a segment each; three are kept.
	for i := range int64(5) {
		writeAt(t, s, now, 2000*i, "0123456789")
	}
	ix := readIndex(t, dir)
	if want := []Point{{20, 4000}, {30, 6000}, {40, 8000}}; !reflect.DeepEqual(ix.Points, want) {
		t.Fatalf("points %v, want %v", ix.Points, want)
	}
	// The size the retained output starts in stays known.
	if want := []Size{{20, 80, 24}}; !reflect.DeepEqual(ix.Sizes, want) || ix.First != 20 || ix.End != 50 {
		t.Fatalf("index %+v, want sizes %v of [20,50)", ix, want)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 6 {
		t.Fatalf("%d files left, want 3 segments and their indexes", len(files))
	}
}

func TestIndexKeepsSizeChanges(t *testing.T) {
	s, dir, now := clocked(t)
	s.Resize(80, 24)
	writeAt(t, s, now, 1000, "abc")
	s.Resize(100, 30)
	s.Resize(40, 60)                       // nothing written in between: only the last one shows anything
	writeAt(t, s, now, 1100, "0123456789") // into the second segment
	s.Resize(80, 24)
	s.Resize(80, 24)
	want := []Size{{0, 80, 24}, {3, 40, 60}, {13, 80, 24}}
	if ix := readIndex(t, dir); !reflect.DeepEqual(ix.Sizes, want) {
		t.Fatalf("sizes %v, want %v", ix.Sizes, want)
	}
}

// The daemon reads the index while the holder writes it, and that of a
// session whose holder was cut off mid-write.
func TestReadIndexSkipsACutLine(t *testing.T) {
	s, dir, now := clocked(t)
	writeAt(t, s, now, 1000, "abc")
	f, err := os.OpenFile(s.idxPath(0), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("t 3 20")
	f.Close()
	if ix := readIndex(t, dir); !reflect.DeepEqual(ix.Points, []Point{{0, 1000}}) {
		t.Fatalf("points %v", ix.Points)
	}
}

// A session of an older holder has segments and no index.
func TestReadIndexWithoutIndexFiles(t *testing.T) {
	s, dir, now := clocked(t)
	writeAt(t, s, now, 1000, "abc")
	if err := os.Remove(s.idxPath(0)); err != nil {
		t.Fatal(err)
	}
	if ix := readIndex(t, dir); len(ix.Points) != 0 || len(ix.Sizes) != 0 || ix.End != 3 {
		t.Fatalf("index %+v", ix)
	}
}
