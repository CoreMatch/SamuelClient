//go:build !linux && !windows

package desktopipc

import (
	"context"
	"net"
)

func Listen() (net.Listener, error)          { return nil, ErrVersion }
func dial(context.Context) (net.Conn, error) { return nil, ErrVersion }
func authenticate(net.Conn, string) error    { return ErrVersion }
