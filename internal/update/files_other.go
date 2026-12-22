//go:build !linux && !darwin

package update

import (
	"context"
	"errors"
)

// Run refuses on a system this was not run on.

func (j fileJob) measure(context.Context) (int64, error) { return 0, errors.ErrUnsupported }

func copyTree(context.Context, string, string) error { return errors.ErrUnsupported }

func flushDisk(string) error { return nil }

func syncDir(string) error { return nil }

func freeSpace(string) (int64, error) { return 0, errors.ErrUnsupported }

func giveTo(string, string) error { return nil }
