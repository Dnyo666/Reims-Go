//go:build !windows

package packetbridge

import "context"

func ListAdapters(context.Context) ([]Adapter, error) { return nil, Available() }
