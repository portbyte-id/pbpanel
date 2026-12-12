//go:build !linux

package isolation

import (
	"context"
	"errors"
)

// ErrNotLinux is returned by the tree walk on hosts the panel does not run on.
var ErrNotLinux = errors.New("isolation: changing a site's tree needs Linux")

// ChownTree is unavailable off Linux.
func ChownTree(context.Context, string, int, int, uint32, uint32, *Journal, func(int)) (int, error) {
	return 0, ErrNotLinux
}

// ReturnTree is unavailable off Linux.
func ReturnTree(context.Context, string, int, int, int, uint32, uint32, *Journal, func(int)) (int, error) {
	return 0, ErrNotLinux
}

// Owner is unavailable off Linux.
func Owner(string) (int, int, error) { return 0, 0, ErrNotLinux }
