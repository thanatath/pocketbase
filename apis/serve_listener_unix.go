//go:build unix

package apis

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

const listenerEnv = "PB_LISTENER"

// keepListener makes the listener socket to remain open after app.Restart().
//
// The new connections wait in its queue until they are accepted by the restarted app.
func keepListener(l net.Listener) error {
	tcp, ok := l.(*net.TCPListener)
	if !ok {
		return nil
	}

	f, err := tcp.File() // a copy that is not closed on server shutdown
	if err != nil {
		return err
	}

	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}

	var fd uintptr
	var fcntlErr error
	err = conn.Control(func(v uintptr) {
		fd = v
		_, fcntlErr = unix.FcntlInt(v, unix.F_SETFD, 0) // don't close on execve
	})
	if err != nil {
		return err
	}
	if fcntlErr != nil {
		return fcntlErr
	}

	keptListener = f

	// the pid remains the same after execve
	return os.Setenv(listenerEnv, fmt.Sprintf("%d:%d", os.Getpid(), fd))
}

var keptListener *os.File // prevents closing it by the GC

// inheritedListener returns the listener from before app.Restart() (if any).
func inheritedListener() net.Listener {
	var pid int
	var fd uintptr
	_, err := fmt.Sscanf(os.Getenv(listenerEnv), "%d:%d", &pid, &fd)
	_ = os.Unsetenv(listenerEnv)
	if err != nil || pid != os.Getpid() {
		return nil
	}

	f := os.NewFile(fd, "listener")
	defer f.Close()

	l, err := net.FileListener(f)
	if err != nil {
		return nil
	}

	return l
}
