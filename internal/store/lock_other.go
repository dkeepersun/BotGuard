//go:build !linux && !darwin

package store

import (
	"os"
	"time"
)

func lockDir(string, bool, time.Duration) (*os.File, error) { return nil, nil }

func syncDir(string) error { return nil }
