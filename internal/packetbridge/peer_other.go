//go:build !windows

package packetbridge

import (
	"context"
	"net"
)

func authorizePeer(context.Context, net.Conn, Config) error { return Available() }
