//go:build unix

package apis

import (
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	listenerEnv   = "PB_LISTENER"
	listenerPause = 250 * time.Millisecond
)

var keptListener *os.File // prevents closing it by the GC

// pausableListener is a listener that can stop accepting connections without refusing them.
type pausableListener struct {
	*net.TCPListener
	paused    atomic.Bool
	closed    chan struct{}
	closeOnce sync.Once
}

func newPausableListener(l net.Listener) net.Listener {
	tcp, ok := l.(*net.TCPListener)
	if !ok {
		return l
	}
	return &pausableListener{TCPListener: tcp, closed: make(chan struct{})}
}

func (l *pausableListener) Accept() (net.Conn, error) {
	conn, err := l.TCPListener.Accept()
	if err != nil && l.paused.Load() {
		<-l.closed
		return nil, net.ErrClosed
	}
	return conn, err
}

func (l *pausableListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return l.TCPListener.Close()
}

// keepListener makes the listener socket to remain open after app.Restart().
//
// The new connections wait in its queue until they are accepted by the restarted app.
//
// It must be called before server.Shutdown() because it drops the connections
// that were accepted but whose request is still not read.
func keepListener(l net.Listener) error {
	pl, ok := l.(*pausableListener)
	if !ok {
		return nil
	}

	f, err := pl.File() // a copy that is not closed on server shutdown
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
	if err := os.Setenv(listenerEnv, fmt.Sprintf("%d:%d", os.Getpid(), fd)); err != nil {
		return err
	}

	pl.paused.Store(true)
	if err := pl.SetDeadline(time.Now()); err != nil { // wake up the blocked Accept()
		return err
	}
	time.Sleep(listenerPause)

	return nil
}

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
