//go:build !unix

package apis

import "net"

func keepListener(l net.Listener) error { return nil }

func inheritedListener() net.Listener { return nil }
