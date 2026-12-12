// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"database/sql/driver"
	"net/netip"
	"sync"

	"github.com/Rain-kl/OpenFlare/pkg/geoip/iputil"
	sqlite "github.com/glebarez/go-sqlite"
)

// RegisterSQLiteAddressKey installs the address codec before opening any
// SQLite connection. The driver applies registrations to future connections.
func RegisterSQLiteAddressKey() error { return registerSQLiteAddressKey() }

var registerSQLiteAddressKey = sync.OnceValue(func() error {
	return sqlite.RegisterDeterministicScalarFunction("of_request_ip_key", 1, func(_ *sqlite.FunctionContext, v []driver.Value) (driver.Value, error) {
		raw, _ := v[0].(string)
		a, err := netip.ParseAddr(raw)
		if err != nil || a.Zone() != "" {
			return nil, nil
		}
		return iputil.AddressKey(a.Unmap()), nil
	})
})
