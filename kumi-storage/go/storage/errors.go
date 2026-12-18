package storage

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound    = errors.New("object or bucket not found")
	ErrExists      = errors.New("object already exists")
	ErrLocked      = errors.New("object is under retention or legal hold")
	ErrUnavailable = errors.New("storage provider unavailable")
	ErrRejected    = errors.New("storage provider rejected the operation")
)

func NotFoundf(format string, args ...any) error {
	return wrapf(ErrNotFound, format, args...)
}

func Existsf(format string, args ...any) error {
	return wrapf(ErrExists, format, args...)
}

func Lockedf(format string, args ...any) error {
	return wrapf(ErrLocked, format, args...)
}

func Unavailablef(format string, args ...any) error {
	return wrapf(ErrUnavailable, format, args...)
}

func Rejectf(format string, args ...any) error {
	return wrapf(ErrRejected, format, args...)
}

func wrapf(kind error, format string, args ...any) error {
	return fmt.Errorf("storage: %s: %w", fmt.Sprintf(format, args...), kind)
}
