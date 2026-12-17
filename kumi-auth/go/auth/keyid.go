package auth

import (
	"strconv"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

// KeyIDVersionSeparator splits a kid into the tenant that owns the key and the key version: <tenant_id>-v<version>.
const KeyIDVersionSeparator = "-v"

func BuildKeyID(tenantID ids.UUID, version int) string {
	return tenantID.String() + KeyIDVersionSeparator + strconv.Itoa(version)
}

func ParseKeyIDTenant(kid string) (ids.UUID, bool) {
	at := strings.LastIndex(kid, KeyIDVersionSeparator)
	if at <= 0 {
		return ids.UUID{}, false
	}
	version, err := strconv.Atoi(kid[at+len(KeyIDVersionSeparator):])
	if err != nil || version < 1 || strconv.Itoa(version) != kid[at+len(KeyIDVersionSeparator):] {
		return ids.UUID{}, false
	}
	tenantID, err := ids.Parse(kid[:at])
	if err != nil || tenantID.IsNil() || tenantID.String() != kid[:at] {
		return ids.UUID{}, false
	}
	return tenantID, true
}
