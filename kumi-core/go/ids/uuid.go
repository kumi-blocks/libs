package ids

import (
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

type UUID [16]byte

var Nil UUID

var ErrInvalidUUID = errors.New("ids: invalid uuid")

func Parse(s string) (UUID, error) {
	var u UUID
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return Nil, fmt.Errorf("%w: %q", ErrInvalidUUID, s)
	}
	compact := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	if _, err := hex.Decode(u[:], []byte(compact)); err != nil {
		return Nil, fmt.Errorf("%w: %q", ErrInvalidUUID, s)
	}
	return u, nil
}

func ParseV7(s string) (UUID, error) {
	u, err := Parse(s)
	if err != nil {
		return Nil, err
	}
	if u.Version() != 7 || u[8]&0xC0 != 0x80 {
		return Nil, fmt.Errorf("%w: not a v7 uuid: %q", ErrInvalidUUID, s)
	}
	return u, nil
}

func (u UUID) String() string {
	var buf [36]byte
	hex.Encode(buf[0:8], u[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], u[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], u[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], u[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], u[10:16])
	return string(buf[:])
}

func (u UUID) IsNil() bool { return u == Nil }

func (u UUID) Version() int { return int(u[6] >> 4) }

func (u UUID) Time() time.Time {
	ms := int64(u[0])<<40 | int64(u[1])<<32 | int64(u[2])<<24 | int64(u[3])<<16 | int64(u[4])<<8 | int64(u[5])
	return time.UnixMilli(ms).UTC()
}

func (u UUID) MarshalText() ([]byte, error) { return []byte(u.String()), nil }

func (u *UUID) UnmarshalText(b []byte) error {
	parsed, err := Parse(string(b))
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

func (u UUID) Value() (driver.Value, error) { return u.String(), nil }

func (u *UUID) Scan(src any) error {
	switch v := src.(type) {
	case string:
		return u.UnmarshalText([]byte(v))
	case []byte:
		if len(v) == 16 {
			copy(u[:], v)
			return nil
		}
		return u.UnmarshalText(v)
	default:
		return fmt.Errorf("%w: cannot scan %T", ErrInvalidUUID, src)
	}
}
