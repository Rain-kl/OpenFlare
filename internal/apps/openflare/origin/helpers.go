// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package origin

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
)

func normalizeOriginName(name string, address string) string {
	if normalized := strings.TrimSpace(name); normalized != "" {
		return normalized
	}
	return address
}

func validateOriginAddress(address string) error {
	if err := routeidentity.ValidateOriginAddress(address); err != nil {
		return badRequestWrap(err)
	}
	return nil
}

func rewriteOriginURLAddress(rawURL string, newAddress string) (string, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil {
		return "", badRequestWrap(fmt.Errorf("%s: %w", errOriginAddressInvalid, err))
	}
	address := routeidentity.NormalizeOriginAddress(newAddress)
	if err := validateOriginAddress(address); err != nil {
		return "", err
	}
	port := parsed.Port()
	if port == "" {
		return "", badRequestError(errOriginMissingPort)
	}
	parsed.Host = routeidentity.JoinOriginHostPort(address, port)
	return parsed.String(), nil
}
