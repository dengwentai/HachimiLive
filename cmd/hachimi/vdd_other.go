//go:build !windows

package main

import (
	"context"
	"errors"
)

func installVirtualDisplayDriver(_ context.Context) error {
	return errors.New("virtual display driver installation is only supported on Windows")
}
