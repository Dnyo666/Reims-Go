//go:build !windows

package packetbridge

func AcquireVMStart() (func(), error) { return func() {}, nil }
