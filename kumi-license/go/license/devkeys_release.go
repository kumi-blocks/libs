//go:build !kumi_dev

package license

func readDevKeys() (TrustedKeys, error) { return nil, nil }
