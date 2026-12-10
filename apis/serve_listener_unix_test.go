//go:build unix

package apis

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ensures that a connection made while the app is restarting is not refused.
func TestListenerSurvivesRestart(t *testing.T) {
	const env = "TEST_LISTENER_STEP"

	switch os.Getenv(env) {
	case "1": // before restart
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		l = newPausableListener(l)
		accepted := make(chan error, 1)
		go func() {
			_, err := l.Accept()
			accepted <- err
		}()
		if err := keepListener(l); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-accepted:
			t.Fatal("Expected Accept to block", err)
		default:
		}
		l.Close()
		if err := <-accepted; !errors.Is(err, net.ErrClosed) {
			t.Fatal("Expected Accept to be closed", err)
		}

		conn, err := net.Dial("tcp", l.Addr().String()) // there is nobody to accept it yet
		if err != nil {
			t.Fatal(err)
		}
		_ = conn
		_ = os.Setenv(env, "2")
		t.Fatal(syscall.Exec(os.Args[0], os.Args, os.Environ()))
	case "2": // after restart
		l := inheritedListener()
		if l == nil || os.Getenv(listenerEnv) != "" {
			t.Fatal("Expected an inherited listener")
		}
		_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := l.Accept(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ACCEPTED")
	default:
		if inheritedListener() != nil {
			t.Fatal("Expected no inherited listener")
		}
		t.Setenv(listenerEnv, "1:3") // from another process
		if inheritedListener() != nil {
			t.Fatal("Expected no inherited listener from another process")
		}

		cmd := exec.Command(os.Args[0], "-test.run=^TestListenerSurvivesRestart$")
		cmd.Env = append(os.Environ(), env+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ACCEPTED") {
			t.Fatalf("%v: %s", err, out)
		}
	}
}
