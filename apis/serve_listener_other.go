//go:build !unix

package apis

import "net"

func newPausableListener(l net.Listener) net.Listener { return l }

func keepListener(l net.Listener) error { return nil }

func inheritedListener() net.Listener { return nil }
