package ports

import (
	"bufio"
	"bytes"
	"net"
	"strconv"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// pageTimeout bounds one ServesPage: connecting, asking and reading the
// status line.
const pageTimeout = time.Second

// ServesPage reports whether p answers `GET /` over HTTP with a page: any
// status but 400, 404, 405 and 426, which an agent's API, MCP or IDE server
// answers at / (a dev server's error page or login still is a page). No
// HTTP answer within a second — another protocol, TLS, silence, nobody
// listening — is no page.
func ServesPage(p wire.Port) bool {
	deadline := time.Now().Add(pageTimeout)
	d := net.Dialer{Deadline: deadline}
	c, err := d.Dial("tcp", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)))
	if err != nil {
		return false
	}
	defer c.Close()
	if err := c.SetDeadline(deadline); err != nil {
		return false
	}
	req := "GET / HTTP/1.1\r\nHost: localhost:" + strconv.Itoa(p.Port) + "\r\nConnection: close\r\n\r\n"
	if _, err := c.Write([]byte(req)); err != nil {
		return false
	}
	line, err := bufio.NewReaderSize(c, 256).ReadSlice('\n')
	if err != nil {
		return false
	}
	switch status(line) {
	case 0, 400, 404, 405, 426:
		return false
	}
	return true
}

// status is the code of an HTTP/1.x status line ("HTTP/1.1 200 OK\r\n"),
// 0 when line is none.
func status(line []byte) int {
	rest, ok := bytes.CutPrefix(line, []byte("HTTP/1."))
	if !ok || len(rest) < 6 || rest[1] != ' ' {
		return 0
	}
	code, err := strconv.Atoi(string(rest[2:5]))
	if err != nil || code < 100 || code > 599 {
		return 0
	}
	return code
}
