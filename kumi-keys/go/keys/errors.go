package keys

import (
	"errors"
	"fmt"
)

var (
	ErrUnavailable       = errors.New("key provider unavailable")
	ErrRejected          = errors.New("key provider rejected the operation")
	ErrInvalidCiphertext = errors.New("invalid ciphertext")
)

func Unavailablef(format string, args ...any) error {
	return fmt.Errorf("keys: %s: %w", fmt.Sprintf(format, args...), ErrUnavailable)
}

func Rejectf(format string, args ...any) error {
	return fmt.Errorf("keys: %s: %w", fmt.Sprintf(format, args...), ErrRejected)
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("keys: %s: %w", fmt.Sprintf(format, args...), ErrInvalidCiphertext)
}
