package ports

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// serve listens on the IPv4 loopback and answers each connection with
// answer (nil: accept and say nothing); it returns the port.
func serve(t *testing.T, answer func(net.Conn)) wire.Port {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		l.Close()
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if answer == nil {
					<-done
					return
				}
				answer(c)
			}()
		}
	}()
	return wire.Port{Port: l.Addr().(*net.TCPAddr).Port, Host: "127.0.0.1"}
}

// serveHTTP answers every request with status.
func serveHTTP(t *testing.T, status int) wire.Port {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			w.Header().Set("Location", "/app/")
		}
		w.WriteHeader(status)
		fmt.Fprintln(w, "page")
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return wire.Port{Port: l.Addr().(*net.TCPAddr).Port, Host: "127.0.0.1"}
}

// A port is a page when it answers HTTP at / with a status that is not
// "nothing here" (400, 404, 405, 426): a dev server's error page or login
// still is a page; an agent's API or MCP server, a TLS or other protocol
// server and one that stays silent are not.
func TestServesPage(t *testing.T) {
	for _, tc := range []struct {
		name string
		port wire.Port
		want bool
	}{
		{"200", serveHTTP(t, http.StatusOK), true},
		{"302", serveHTTP(t, http.StatusFound), true},
		{"401", serveHTTP(t, http.StatusUnauthorized), true},
		{"500", serveHTTP(t, http.StatusInternalServerError), true},
		{"400", serveHTTP(t, http.StatusBadRequest), false},
		{"404", serveHTTP(t, http.StatusNotFound), false},
		{"405", serveHTTP(t, http.StatusMethodNotAllowed), false},
		{"426", serveHTTP(t, http.StatusUpgradeRequired), false},
		{"garbage", serve(t, func(c net.Conn) { c.Write([]byte("\x16\x03\x01 not http\r\n")) }), false},
		{"silent", serve(t, nil), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			if got := ServesPage(tc.port); got != tc.want {
				t.Fatalf("ServesPage = %v, want %v", got, tc.want)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("ServesPage took %v", d)
			}
		})
	}
}

// A port nobody listens on is no page.
func TestServesPageRefused(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if ServesPage(wire.Port{Port: port, Host: "127.0.0.1"}) {
		t.Fatal("a closed port serves a page")
	}
}
