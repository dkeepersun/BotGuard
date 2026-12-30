//go:build !linux && !darwin

package store

func freeBytes(string) (uint64, bool) { return 0, false }
