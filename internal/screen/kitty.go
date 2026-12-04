package screen

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"io"
	"slices"
	"strconv"
)

// Kitty graphics queries (APC G, a=q; https://sw.kovidgoyal.net/kitty/
// graphics-protocol/) are answered here while the size owner's terminal
// shows images (SetCellSize): the app does not answer queries in a kept
// shell, so a program asking whether the terminal shows images (kitten
// icat) would hear nothing. The checks are the app's (ssh_term_core
// kitty_graphics.dart and image_data.dart), so the answer is the one the
// app would give: direct transmission (t=d) only, PNG / RGB / RGBA, zlib or
// not, the size and the data checked whole.
//
// Other commands are only followed through their chunks (m=1), so that a
// later chunk is not taken for a command of its own. The app draws them;
// their answers are not sent from a kept shell. A command longer than
// parserDataSize never gets here (stringGuard drops it), so it goes
// unanswered where the app answers EINVAL.

const (
	kittyQuota        = 64 << 20 // TerminalGraphics.defaultQuota
	kittyMaxDimension = 10000    // TerminalGraphics.maxImageDimension
)

// kittyQueries follows the graphics commands of one screen (s.mu held).
type kittyQueries struct {
	transfer *kittyTransfer // the chunked transmission (m=1) in progress
}

// handle takes the body of an APC that starts with G, without the G, and
// returns the answer to send, or nil.
func (k *kittyQueries) handle(body []byte) []byte {
	control, payload, _ := bytes.Cut(body, []byte{';'})
	cmd, ok := parseKittyCommand(control)
	if t := k.transfer; t != nil {
		// Later chunks carry only m= (and q=); their other keys do not count.
		if ok {
			t.quiet = max(t.quiet, cmd.integer('q'))
		}
		t.add(payload)
		if ok && cmd.more() {
			return nil
		}
		k.transfer = nil
		return t.finish()
	}
	if !ok {
		return nil // malformed: nothing to answer to
	}
	switch cmd.action() {
	case 'p', 'd':
		return nil // never chunked
	}
	t := &kittyTransfer{cmd: cmd, quiet: cmd.integer('q'), ignored: cmd.action() != 'q'}
	if !t.ignored {
		if medium := cmd.char('t'); medium != 0 && medium != 'd' {
			t.fail("EINVAL:only direct transmission (t=d) is supported")
		} else {
			t.add(payload)
		}
	}
	if cmd.more() {
		k.transfer = t
		return nil
	}
	return t.finish()
}

// kittyCommand holds the keys of one graphics command.
type kittyCommand map[byte]string

// parseKittyCommand parses `key=value,key=value`; false when malformed.
func parseKittyCommand(control []byte) (kittyCommand, bool) {
	cmd := kittyCommand{}
	if len(control) == 0 {
		return cmd, true
	}
	for pair := range bytes.SplitSeq(control, []byte{','}) {
		if bytes.IndexByte(pair, '=') != 1 {
			return nil, false
		}
		cmd[pair[0]] = string(pair[2:])
	}
	return cmd, true
}

func (c kittyCommand) action() byte {
	if a := c.char('a'); a != 0 {
		return a
	}
	return 't'
}

func (c kittyCommand) more() bool { return c.integer('m') == 1 }

// char is the first character of key's value, 0 when absent or empty.
func (c kittyCommand) char(key byte) byte {
	if v := c[key]; v != "" {
		return v[0]
	}
	return 0
}

// integer is key's value as a number, 0 when absent, not a number or
// negative.
func (c kittyCommand) integer(key byte) int {
	n, err := strconv.Atoi(c[key])
	if err != nil {
		return 0
	}
	return max(n, 0)
}

// kittyTransfer is the data of a transmission, gathered chunk by chunk.
type kittyTransfer struct {
	cmd     kittyCommand
	quiet   int
	ignored bool   // not a query: its chunks are read and dropped
	err     string // the first error, which the answer reports
	data    []byte
}

func (t *kittyTransfer) fail(msg string) {
	if t.err == "" {
		t.err = msg
	}
	t.data = nil
}

func (t *kittyTransfer) add(chunk []byte) {
	if t.ignored || t.err != "" || len(chunk) == 0 {
		return
	}
	// Some programs leave out the = padding. The chunk is the parser's
	// buffer: padding goes into a copy.
	if r := len(chunk) % 4; r != 0 {
		chunk = append(chunk[:len(chunk):len(chunk)], "==="[:4-r]...)
	}
	start := len(t.data)
	t.data = slices.Grow(t.data, base64.StdEncoding.DecodedLen(len(chunk)))
	n, err := base64.StdEncoding.Decode(t.data[start:cap(t.data)], chunk)
	if err != nil {
		t.fail("EINVAL:bad base64 data")
		return
	}
	if start+n > kittyQuota {
		t.fail("EINVAL:image too large")
		return
	}
	t.data = t.data[:start+n]
}

// finish returns the answer to the query, or nil when there is none to
// send: without i= or I=, OK with q=1, anything with q=2.
func (t *kittyTransfer) finish() []byte {
	id, number := t.cmd.integer('i'), t.cmd.integer('I')
	if t.ignored || id == 0 && number == 0 || t.quiet >= 2 {
		return nil
	}
	msg := t.err
	if msg == "" {
		msg = checkKittyImage(t.cmd, t.data)
	}
	if msg == "" {
		if t.quiet >= 1 {
			return nil
		}
		msg = "OK"
	}
	b := []byte("\x1b_G")
	if id != 0 {
		b = append(b, "i="...)
		b = strconv.AppendInt(b, int64(id), 10)
	}
	if number != 0 {
		if id != 0 {
			b = append(b, ',')
		}
		b = append(b, "I="...)
		b = strconv.AppendInt(b, int64(number), 10)
	}
	b = append(b, ';')
	b = append(b, msg...)
	return append(b, "\x1b\\"...)
}

// checkKittyImage checks the data of a transmission as the app would
// before storing it: "" when it is fine, else the error to answer with.
func checkKittyImage(cmd kittyCommand, data []byte) string {
	var bytesPerPixel int // 0: PNG
	switch cmd.integer('f') {
	case 0, 32:
		bytesPerPixel = 4
	case 24:
		bytesPerPixel = 3
	case 100:
	default:
		return "EINVAL:unsupported format"
	}
	var compressed bool
	switch cmd.char('o') {
	case 0:
	case 'z':
		compressed = true
	default:
		return "EINVAL:unsupported compression"
	}
	if bytesPerPixel == 0 {
		header := data
		if compressed {
			var msg string
			if header, _, msg = inflateLimited(data, 24); msg != "" {
				return msg
			}
		}
		w, h, msg := pngSize(header)
		if msg == "" {
			msg = checkImageSize(w, h)
		}
		if msg != "" {
			return msg
		}
		png := data
		if compressed {
			var cut bool
			if png, cut, msg = inflateLimited(data, kittyQuota); msg != "" {
				return msg
			}
			if cut {
				return "EINVAL:image too large"
			}
		}
		return checkPNG(png)
	}
	w, h := cmd.integer('s'), cmd.integer('v')
	if msg := checkImageSize(w, h); msg != "" {
		return msg
	}
	size := w * h * bytesPerPixel
	if size > kittyQuota {
		return "EINVAL:image too large"
	}
	if compressed {
		// Inflated pixels must be exactly the image, as kitty wants.
		pixels, cut, msg := inflateLimited(data, size)
		if msg != "" {
			return msg
		}
		if cut || len(pixels) != size {
			return "EINVAL:image data size does not match"
		}
		return ""
	}
	if len(data) < size {
		return "EINVAL:insufficient image data"
	}
	return "" // pixels past the image size are ignored, as kitty does
}

func checkImageSize(w, h int) string {
	if w <= 0 || h <= 0 {
		return "EINVAL:image size missing"
	}
	if w > kittyMaxDimension || h > kittyMaxDimension {
		return "EINVAL:image too large"
	}
	return ""
}

// inflateLimited inflates zlib data, keeping at most limit bytes; cut
// tells whether there was more. Inflating stops right after the limit, so
// a zlib bomb costs little.
func inflateLimited(data []byte, limit int) (out []byte, cut bool, msg string) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false, "EINVAL:bad zlib data"
	}
	out, err = io.ReadAll(io.LimitReader(zr, int64(limit)+1))
	if err != nil {
		return nil, false, "EINVAL:bad zlib data"
	}
	if len(out) > limit {
		return out[:limit], true, ""
	}
	return out, false, ""
}

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

const (
	pngIHDR = 0x49484452
	pngPLTE = 0x504C5445
	pngIDAT = 0x49444154
	pngIEND = 0x49454E44
)

// pngSize reads the width and height from the start of a PNG file
// (signature and IHDR).
func pngSize(data []byte) (w, h int, msg string) {
	if len(data) < 24 || !bytes.HasPrefix(data, pngSignature) || binary.BigEndian.Uint32(data[12:]) != pngIHDR {
		return 0, 0, "EINVAL:not a PNG file"
	}
	return int(binary.BigEndian.Uint32(data[16:])), int(binary.BigEndian.Uint32(data[20:])), ""
}

// checkPNG reports what is wrong with png unless it is a whole PNG file:
// every chunk intact (lengths and CRCs), IHDR first and valid, the IDAT
// chunks consecutive and inflating to exactly the bytes the image size
// needs, IEND at the end. The pixels are counted, not kept.
func checkPNG(png []byte) string {
	w, h, msg := pngSize(png)
	if msg != "" {
		return msg
	}
	want, msg := pngDataBytes(png, w, h)
	if msg != "" {
		return msg
	}
	const (
		before = iota
		inside
		after
	)
	var idat []io.Reader
	state, palette := before, false
	for offset := len(pngSignature); ; {
		typ, start, end, msg := readPNGChunk(png, offset)
		if msg != "" {
			return msg
		}
		offset = end + 4
		if typ == pngIEND {
			break
		}
		if typ == pngIDAT {
			if state == after {
				return "EINVAL:IDAT chunks not consecutive"
			}
			state = inside
			idat = append(idat, bytes.NewReader(png[start:end]))
		} else if state == inside {
			state = after
		}
		if typ == pngPLTE {
			palette = true
		}
	}
	if state == before {
		return "EINVAL:PNG without image data"
	}
	if png[25] == 3 && !palette {
		return "EINVAL:PNG without palette"
	}
	zr, err := zlib.NewReader(io.MultiReader(idat...))
	if err != nil {
		return "EINVAL:bad PNG image data"
	}
	n, err := io.Copy(io.Discard, io.LimitReader(zr, want+1))
	if err != nil {
		return "EINVAL:bad PNG image data"
	}
	if n != want {
		return "EINVAL:PNG image data size does not match"
	}
	return ""
}

// readPNGChunk reads the chunk at offset and checks its CRC. It returns
// the chunk's type and where its data starts and ends.
func readPNGChunk(png []byte, offset int) (typ uint32, start, end int, msg string) {
	if offset+12 > len(png) {
		return 0, 0, 0, "EINVAL:PNG file cut short"
	}
	length := uint64(binary.BigEndian.Uint32(png[offset:]))
	start = offset + 8
	if length > uint64(len(png)-start-4) {
		return 0, 0, 0, "EINVAL:PNG file cut short"
	}
	end = start + int(length)
	if crc32.ChecksumIEEE(png[offset+4:end]) != binary.BigEndian.Uint32(png[end:]) {
		return 0, 0, 0, "EINVAL:PNG chunk with a bad CRC"
	}
	typ = binary.BigEndian.Uint32(png[offset+4:])
	if offset == len(pngSignature) && (typ != pngIHDR || length != 13) {
		return 0, 0, 0, "EINVAL:not a PNG file"
	}
	return typ, start, end, ""
}

// pngChannels are the samples per pixel of each colour type, pngDepths the
// bit depths it allows.
var (
	pngChannels = map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
	pngDepths   = map[byte][]byte{0: {1, 2, 4, 8, 16}, 2: {8, 16}, 3: {1, 2, 4, 8}, 4: {8, 16}, 6: {8, 16}}
)

// pngPasses are the Adam7 passes: first column, first row, column step,
// row step.
var pngPasses = [...][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}}

// pngDataBytes returns the size of the inflated pixel data IHDR asks for:
// rows of a filter byte and pixels.
func pngDataBytes(png []byte, w, h int) (int64, string) {
	if len(png) < 33 || w == 0 || h == 0 {
		return 0, "EINVAL:not a PNG file"
	}
	depth, colorType := png[24], png[25]
	if !slices.Contains(pngDepths[colorType], depth) || png[26] != 0 || png[27] != 0 || png[28] > 1 {
		return 0, "EINVAL:unsupported PNG header"
	}
	bits := int64(pngChannels[colorType]) * int64(depth)
	rows := func(w, h int) int64 { return int64(h) * (1 + (int64(w)*bits+7)/8) }
	if png[28] == 0 {
		return rows(w, h), ""
	}
	var n int64
	for _, p := range pngPasses {
		pw, ph := 0, 0
		if w > p[0] {
			pw = (w - p[0] + p[2] - 1) / p[2]
		}
		if h > p[1] {
			ph = (h - p[1] + p[3] - 1) / p[3]
		}
		if pw > 0 && ph > 0 {
			n += rows(pw, ph)
		}
	}
	return n, ""
}
