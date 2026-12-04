package screen

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func zlibbed(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

func pngFile(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// The answers the app gives to the queries programs send to detect
// support, and to broken ones.
func TestKittyQueryAnswers(t *testing.T) {
	rgb := b64([]byte{1, 2, 3})
	file := pngFile(t, 3, 2)
	badCRC := bytes.Clone(file)
	badCRC[len(badCRC)-1] ^= 1 // IEND's CRC
	for _, tc := range []struct {
		name, body, want string
	}{
		{"kitten icat's direct query", "i=31,s=1,v=1,a=q,t=d,f=24;" + rgb, "\x1b_Gi=31;OK\x1b\\"},
		{"a file is refused", "i=32,s=1,v=1,a=q,t=f,f=24;" + b64([]byte("/tmp/x")), "\x1b_Gi=32;EINVAL:only direct transmission (t=d) is supported\x1b\\"},
		{"a temp file is refused", "i=33,a=q,t=t,f=100;" + b64([]byte("/tmp/tty-graphics-protocol-x")), "\x1b_Gi=33;EINVAL:only direct transmission (t=d) is supported\x1b\\"},
		{"unpadded base64", "i=1,s=1,v=1,a=q,f=24;" + strings.TrimRight(b64([]byte{1, 2, 3, 4}), "="), "\x1b_Gi=1;OK\x1b\\"},
		{"image number", "I=7,s=1,v=1,a=q,f=32;" + b64([]byte{1, 2, 3, 4}), "\x1b_GI=7;OK\x1b\\"},
		{"q=1 silences OK", "i=1,s=1,v=1,a=q,f=24,q=1;" + rgb, ""},
		{"q=1 still reports errors", "i=1,s=2,v=1,a=q,f=24,q=1;" + rgb, "\x1b_Gi=1;EINVAL:insufficient image data\x1b\\"},
		{"q=2 silences errors", "i=1,s=2,v=1,a=q,f=24,q=2;" + rgb, ""},
		{"no id, no answer", "s=1,v=1,a=q,f=24;" + rgb, ""},
		{"size missing", "i=1,a=q,f=24;" + rgb, "\x1b_Gi=1;EINVAL:image size missing\x1b\\"},
		{"unknown format", "i=1,s=1,v=1,a=q,f=8;" + rgb, "\x1b_Gi=1;EINVAL:unsupported format\x1b\\"},
		{"bad base64", "i=1,s=1,v=1,a=q,f=24;@@@@", "\x1b_Gi=1;EINVAL:bad base64 data\x1b\\"},
		{"zlib pixels", "i=1,s=1,v=1,a=q,f=24,o=z;" + b64(zlibbed(t, []byte{1, 2, 3})), "\x1b_Gi=1;OK\x1b\\"},
		{"zlib pixels too many", "i=1,s=1,v=1,a=q,f=24,o=z;" + b64(zlibbed(t, []byte{1, 2, 3, 4})), "\x1b_Gi=1;EINVAL:image data size does not match\x1b\\"},
		{"PNG", "i=1,a=q,f=100;" + b64(file), "\x1b_Gi=1;OK\x1b\\"},
		{"zlib PNG", "i=1,a=q,f=100,o=z;" + b64(zlibbed(t, file)), "\x1b_Gi=1;OK\x1b\\"},
		{"PNG with a bad CRC", "i=1,a=q,f=100;" + b64(badCRC), "\x1b_Gi=1;EINVAL:PNG chunk with a bad CRC\x1b\\"},
		{"PNG cut short", "i=1,a=q,f=100;" + b64(file[:len(file)-20]), "\x1b_Gi=1;EINVAL:PNG file cut short\x1b\\"},
		{"not a PNG", "i=1,a=q,f=100;" + b64([]byte(strings.Repeat("x", 40))), "\x1b_Gi=1;EINVAL:not a PNG file\x1b\\"},
		{"transmissions are not answered", "i=1,s=1,v=1,a=T,f=24;" + rgb, ""},
		{"malformed", "i=1,aq;" + rgb, ""},
	} {
		var k kittyQueries
		if got := string(k.handle([]byte(tc.body))); got != tc.want {
			t.Errorf("%s: answer %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A chunked query is answered once its last chunk arrives; the chunks of
// an image being shown are not taken for commands of their own.
func TestKittyChunks(t *testing.T) {
	file := b64(pngFile(t, 4, 4))
	var k kittyQueries
	half := len(file) / 2 / 4 * 4
	if got := k.handle([]byte("i=5,a=q,f=100,m=1;" + file[:half])); got != nil {
		t.Fatalf("answer %q before the last chunk", got)
	}
	if got := string(k.handle([]byte("m=0;" + file[half:]))); got != "\x1b_Gi=5;OK\x1b\\" {
		t.Fatalf("chunked query answer %q", got)
	}

	// An image shown in chunks, the last of which looks like a query.
	if got := k.handle([]byte("i=6,a=T,f=100,m=1;" + file[:half])); got != nil {
		t.Fatalf("transmission answered: %q", got)
	}
	if got := k.handle([]byte("i=7,a=q,m=0;" + file[half:])); got != nil {
		t.Fatalf("the last chunk of a transmission was answered as a query: %q", got)
	}
	// Commands go on as usual after it.
	if got := string(k.handle([]byte("i=8,s=1,v=1,a=q,f=24;AAAA"))); got != "\x1b_Gi=8;OK\x1b\\" {
		t.Fatalf("query after a transmission: %q", got)
	}
}

// The screen answers image queries, in the order of the program's queries,
// only while the size owner's cell size is known (a client that shows
// images gave pixels).
func TestImageQueriesAnsweredWithCellSize(t *testing.T) {
	replies := make(chan []byte, 8)
	s := New(80, 24, func(b []byte) { replies <- b })
	defer s.Close()
	queries := "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\\x1b[14t\x1b[16t\x1b[c"
	read := func() string {
		var got []byte
		for !bytes.HasSuffix(got, []byte("c")) {
			select {
			case r := <-replies:
				got = append(got, r...)
			case <-time.After(2 * time.Second):
				t.Fatalf("replies so far %q, no DA1", got)
			}
		}
		return string(got)
	}

	s.Write([]byte(queries))
	if got := read(); strings.Contains(got, "_G") || strings.Contains(got, "t") {
		t.Fatalf("answered image queries without a cell size: %q", got)
	}

	s.SetCellSize(10, 20)
	s.Write([]byte(queries))
	want := "\x1b_Gi=31;OK\x1b\\\x1b[4;480;800t\x1b[6;20;10t\x1b[?"
	if got := read(); !strings.HasPrefix(got, want) {
		t.Fatalf("replies %q, want %q then DA1", got, want)
	}

	s.SetCellSize(0, 0) // a client without pixels took the size
	s.Write([]byte(queries))
	if got := read(); strings.Contains(got, "_G") || strings.Contains(got, "t") {
		t.Fatalf("answered image queries after the cell size went: %q", got)
	}
}
