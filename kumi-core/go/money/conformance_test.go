package money

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

type moneySuite struct {
	Parse []struct {
		Amount string `yaml:"amount"`
		Asset  string `yaml:"asset"`
		OK     bool   `yaml:"ok"`
		Value  int64  `yaml:"value"`
		Error  string `yaml:"error"`
	} `yaml:"parse"`
	Add []struct {
		A     []any  `yaml:"a"`
		B     []any  `yaml:"b"`
		OK    bool   `yaml:"ok"`
		Value int64  `yaml:"value"`
		Error string `yaml:"error"`
	} `yaml:"add"`
	JSONDecode []struct {
		JSON  string `yaml:"json"`
		OK    bool   `yaml:"ok"`
		Value int64  `yaml:"value"`
		Asset string `yaml:"asset"`
		Error string `yaml:"error"`
	} `yaml:"json_decode"`
	JSONEncode []struct {
		Value int64  `yaml:"value"`
		Asset string `yaml:"asset"`
		JSON  string `yaml:"json"`
	} `yaml:"json_encode"`
}

var errorsByName = map[string]error{
	"invalid_amount": ErrInvalidAmount,
	"invalid_asset":  ErrInvalidAsset,
	"overflow":       ErrOverflow,
	"asset_mismatch": ErrAssetMismatch,
}

func loadMoneySuite(t *testing.T) moneySuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "money.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var s moneySuite
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func checkOutcome(t *testing.T, label string, err error, ok bool, wantErr string) bool {
	t.Helper()
	if ok {
		if err != nil {
			t.Errorf("%s: unexpected error %v", label, err)
			return false
		}
		return true
	}
	if !errors.Is(err, errorsByName[wantErr]) {
		t.Errorf("%s: got %v, want %s", label, err, wantErr)
	}
	return false
}

func toMoney(t *testing.T, pair []any) Money {
	t.Helper()
	m, err := New(int64(pair[0].(int)), Asset(pair[1].(string)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestConformanceMoney(t *testing.T) {
	s := loadMoneySuite(t)
	for _, tc := range s.Parse {
		m, err := Parse(tc.Amount, tc.Asset)
		if checkOutcome(t, "parse "+tc.Amount+" "+tc.Asset, err, tc.OK, tc.Error) && m.Amount() != tc.Value {
			t.Errorf("parse %q = %d, want %d", tc.Amount, m.Amount(), tc.Value)
		}
	}
	for _, tc := range s.Add {
		sum, err := toMoney(t, tc.A).Add(toMoney(t, tc.B))
		if checkOutcome(t, "add", err, tc.OK, tc.Error) && sum.Amount() != tc.Value {
			t.Errorf("add = %d, want %d", sum.Amount(), tc.Value)
		}
	}
	for _, tc := range s.JSONDecode {
		var m Money
		err := json.Unmarshal([]byte(tc.JSON), &m)
		if checkOutcome(t, "decode "+tc.JSON, err, tc.OK, tc.Error) && (m.Amount() != tc.Value || string(m.Asset()) != tc.Asset) {
			t.Errorf("decode %s = %v", tc.JSON, m)
		}
	}
	for _, tc := range s.JSONEncode {
		m, _ := New(tc.Value, Asset(tc.Asset))
		got, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("encode %d %s: %v", tc.Value, tc.Asset, err)
		}
		if string(got) != tc.JSON {
			t.Errorf("encode = %s, want %s", got, tc.JSON)
		}
	}
}
