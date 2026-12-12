//go:build !linux

package du

import (
	"context"
	"errors"
)

var errNotLinux = errors.New("du: disk usage scans run on Linux only")

// Scan is unavailable off Linux: the walk depends on descriptor-relative calls
// and the kernel's mount table.
func Scan(context.Context, string, Options) (Result, error) { return Result{}, errNotLinux }

// Mounts is unavailable off Linux.
func Mounts() ([]Mount, error) { return nil, errNotLinux }

// MountOf is unavailable off Linux.
func MountOf(string) (string, error) { return "", errNotLinux }

// IoprioClass is unavailable off Linux.
func IoprioClass(int) (int, error) { return 0, errNotLinux }
