package ports

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// listenerEnv makes the test binary a child that listens on the address in
// it, prints the port and waits for its stdin to close. The socket is of
// the address's family: "tcp" on 0.0.0.0 would be a dual-stack socket on
// :: on Linux.
const listenerEnv = "STAGENT_PORTS_TEST_LISTEN"

func TestMain(m *testing.M) {
	if addr := os.Getenv(listenerEnv); addr != "" {
		network := "tcp6"
		if netip.MustParseAddrPort(addr).Addr().Is4() {
			network = "tcp4"
		}
		l, err := net.Listen(network, addr)
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println(l.Addr().(*net.TCPAddr).Port)
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// startListener starts a child of the test process listening on addr and
// returns its pid and port.
func startListener(t *testing.T, addr string) (int, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), listenerEnv+"="+addr)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(line[:len(line)-1])
	if err != nil {
		t.Fatalf("listener: %q", line)
	}
	return cmd.Process.Pid, port
}

func TestOfFindsThePortsTheTreeListensOn(t *testing.T) {
	own, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	ownPort := own.Addr().(*net.TCPAddr).Port
	childPID, childPort := startListener(t, "127.0.0.1:0")

	got, err := Of([]int{os.Getpid(), childPID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Of: %d results for 2 roots", len(got))
	}
	// The test process's tree holds its own listener and its child's.
	for _, want := range []wire.Port{{Port: ownPort, Host: "127.0.0.1"}, {Port: childPort, Host: "127.0.0.1"}} {
		if !slices.Contains(got[0], want) {
			t.Errorf("tree of the test process: %v lacks %v", got[0], want)
		}
	}
	// The child's tree holds only its own.
	if want := []wire.Port{{Port: childPort, Host: "127.0.0.1"}}; !slices.Equal(got[1], want) {
		t.Errorf("tree of the child: %v, want %v", got[1], want)
	}
}

func TestOfReportsHowToReachEachListener(t *testing.T) {
	if l, err := net.Listen("tcp6", "[::1]:0"); err != nil {
		t.Skip("no IPv6 loopback:", err)
	} else {
		l.Close()
	}
	v6PID, v6Port := startListener(t, "[::1]:0")
	anyPID, anyPort := startListener(t, "0.0.0.0:0")

	got, err := Of([]int{v6PID, anyPID})
	if err != nil {
		t.Fatal(err)
	}
	// Only on ::1: reached there. On every IPv4 address: reached on the
	// IPv4 loopback.
	if want := []wire.Port{{Port: v6Port, Host: "::1"}}; !slices.Equal(got[0], want) {
		t.Errorf("listener on ::1: %v, want %v", got[0], want)
	}
	if want := []wire.Port{{Port: anyPort, Host: "127.0.0.1"}}; !slices.Equal(got[1], want) {
		t.Errorf("listener on 0.0.0.0: %v, want %v", got[1], want)
	}
}

func TestOfWithoutListeners(t *testing.T) {
	got, err := Of([]int{1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0]) != 0 {
		t.Errorf("Of(no such process) = %v, want one empty result", got)
	}
}
