// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// AliasUpgradeMessage explains which features require compatible SmartDNS instances.
const AliasUpgradeMessage = "Connect or upgrade SmartDNS instances for CNAME and time simulation"

// CheckAliasWorkers requires at least one non-quarantined instance and CNAME support on all of them.
func CheckAliasWorkers(ctx context.Context, supports func(string) bool) error {
	instances, err := ListInstances(ctx)
	if err != nil {
		return err
	}
	var missing []string
	compatible := false
	for _, inst := range instances {
		if inst.QuarantinedAt != nil {
			continue
		}
		if supports(inst.InstanceID) {
			compatible = true
		} else {
			missing = append(missing, inst.InstanceID)
		}
	}
	if len(missing) > 0 {
		return newDomainError(http.StatusConflict, AliasUpgradeMessage+": "+strings.Join(missing, ", "))
	}
	if !compatible {
		return newDomainError(http.StatusConflict, AliasUpgradeMessage)
	}
	return nil
}

// CheckAliasRoutes checks delegation boundaries and alias cycles with the proposed changes applied.
func CheckAliasRoutes(ctx context.Context, delegation string, id uint, targets []string, proposed *protocol.DNSSnapshotDomainRoute) error {
	policies, err := ListSnapshotPolicies(ctx)
	if err != nil {
		return err
	}
	actions := snapshotAliases(policies)
	if len(targets) > 0 {
		actions[id] = targets
	}
	if len(actions) == 0 {
		return nil
	}
	routes, err := pointing.ListSmartDNSDomainRoutes(ctx)
	if err != nil {
		return err
	}
	if proposed != nil {
		routes = slices.DeleteFunc(routes, func(route protocol.DNSSnapshotDomainRoute) bool { return route.GroupID == proposed.GroupID })
		routes = append(routes, *proposed)
	}
	return validateRoutes(delegation, actions, routes)
}

// ValidateSnapshotAliases verifies the complete graph again after concurrent edits.
func ValidateSnapshotAliases(env *protocol.DNSSnapshotEnvelope) (bool, error) {
	actions := snapshotAliases(env.Policies)
	if len(actions) == 0 {
		return false, nil
	}
	return true, validateRoutes(env.DelegationDomain, actions, env.DomainRoutes)
}

func snapshotAliases(policies []protocol.DNSSnapshotPolicy) map[uint][]string {
	actions := make(map[uint][]string)
	for _, policy := range policies {
		if aliases := AliasTargets(policy.JDMJSON); len(aliases) > 0 {
			actions[policy.ID] = aliases
		}
	}
	return actions
}

func validateRoutes(delegation string, actions map[uint][]string, routes []protocol.DNSSnapshotDomainRoute) error {
	links := make(map[string][]string)
	for _, route := range routes {
		host := route.TargetHost
		aliases := actions[route.PolicyID]
		if len(aliases) > 0 && (host == delegation || !strings.HasSuffix(host, "."+delegation)) {
			return newDomainError(http.StatusBadRequest, "Use a CNAME access name below the SmartDNS delegation: "+host)
		}
		links[host] = append(links[host], aliases...)
		for _, domain := range route.MemberDomains {
			links[domain] = append(links[domain], host)
		}
	}
	return validateAliasLinks(links)
}

func validateAliasLinks(links map[string][]string) error {
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if done[name] {
			return nil
		}
		if visiting[name] {
			return newDomainError(http.StatusBadRequest, "SmartDNS CNAME loop: "+name)
		}
		visiting[name] = true
		for _, target := range links[name] {
			if err := visit(target); err != nil {
				return err
			}
			if _, exact := links[target]; exact {
				continue
			}
			for suffix := target; strings.Contains(suffix, "."); {
				_, suffix, _ = strings.Cut(suffix, ".")
				if _, exists := links["*."+suffix]; exists {
					if err := visit("*." + suffix); err != nil {
						return err
					}
				}
			}
		}
		visiting[name] = false
		done[name] = true
		return nil
	}
	for name := range links {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}
