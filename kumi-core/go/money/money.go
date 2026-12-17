package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
)

var (
	ErrInvalidAsset  = errors.New("money: invalid asset")
	ErrInvalidAmount = errors.New("money: invalid amount")
	ErrAssetMismatch = errors.New("money: asset mismatch")
	ErrOverflow      = errors.New("money: overflow")
)

var (
	assetPattern  = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,15}$`)
	amountPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
)

type Asset string

func ParseAsset(s string) (Asset, error) {
	if !assetPattern.MatchString(s) {
		return "", fmt.Errorf("%w: %q", ErrInvalidAsset, s)
	}
	return Asset(s), nil
}

type Money struct {
	amount int64
	asset  Asset
}

func New(amount int64, asset Asset) (Money, error) {
	if _, err := ParseAsset(string(asset)); err != nil {
		return Money{}, err
	}
	return Money{amount: amount, asset: asset}, nil
}

func Zero(asset Asset) (Money, error) { return New(0, asset) }

func Parse(amount, asset string) (Money, error) {
	a, err := ParseAsset(asset)
	if err != nil {
		return Money{}, err
	}
	if !amountPattern.MatchString(amount) || amount == "-0" {
		return Money{}, fmt.Errorf("%w: %q", ErrInvalidAmount, amount)
	}
	v, err := strconv.ParseInt(amount, 10, 64)
	if err != nil {
		return Money{}, fmt.Errorf("%w: %q", ErrOverflow, amount)
	}
	return Money{amount: v, asset: a}, nil
}

func (m Money) Amount() int64 { return m.amount }

func (m Money) Asset() Asset { return m.asset }

func (m Money) IsZero() bool { return m.amount == 0 }

func (m Money) IsNegative() bool { return m.amount < 0 }

func (m Money) IsPositive() bool { return m.amount > 0 }

func (m Money) Add(o Money) (Money, error) {
	if err := m.requireSameAsset(o); err != nil {
		return Money{}, err
	}
	if (o.amount > 0 && m.amount > math.MaxInt64-o.amount) || (o.amount < 0 && m.amount < math.MinInt64-o.amount) {
		return Money{}, fmt.Errorf("%w: %d + %d", ErrOverflow, m.amount, o.amount)
	}
	return Money{amount: m.amount + o.amount, asset: m.asset}, nil
}

func (m Money) Sub(o Money) (Money, error) {
	neg, err := o.Negate()
	if err != nil {
		return Money{}, err
	}
	return m.Add(neg)
}

func (m Money) Negate() (Money, error) {
	if m.amount == math.MinInt64 {
		return Money{}, fmt.Errorf("%w: cannot negate %d", ErrOverflow, m.amount)
	}
	return Money{amount: -m.amount, asset: m.asset}, nil
}

func (m Money) Compare(o Money) (int, error) {
	if err := m.requireSameAsset(o); err != nil {
		return 0, err
	}
	switch {
	case m.amount < o.amount:
		return -1, nil
	case m.amount > o.amount:
		return 1, nil
	default:
		return 0, nil
	}
}

func (m Money) String() string {
	return strconv.FormatInt(m.amount, 10) + " " + string(m.asset)
}

func (m Money) requireSameAsset(o Money) error {
	if m.asset != o.asset {
		return fmt.Errorf("%w: %s vs %s", ErrAssetMismatch, m.asset, o.asset)
	}
	return nil
}

type wire struct {
	Amount json.RawMessage `json:"amount"`
	Asset  string          `json:"asset"`
}

func (m Money) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Amount string `json:"amount"`
		Asset  string `json:"asset"`
	}{Amount: strconv.FormatInt(m.amount, 10), Asset: string(m.asset)})
}

func (m *Money) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidAmount, err)
	}
	var amount string
	if err := json.Unmarshal(w.Amount, &amount); err != nil {
		return fmt.Errorf("%w: amount must be a JSON string of an integer in minor units", ErrInvalidAmount)
	}
	parsed, err := Parse(amount, w.Asset)
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}
