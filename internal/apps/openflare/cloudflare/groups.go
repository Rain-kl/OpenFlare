// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	automaticTTL              = 1
	legacyDefaultTTL          = 300
	minManualTTL              = 60
	maxManualTTL              = 86400
	recordTypeCNAME           = "CNAME"
	smartDNSFallbackSuffixMod = 100000
	maxDNSLabelLength         = 63
)

var (
	smartDNSLabelSanitizer = regexp.MustCompile(`[^a-z0-9-]+`)
	cnameHostPattern       = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))*$`)
)

// ListNodeOptions lists edge nodes selectable by pointing groups.
func ListNodeOptions(ctx context.Context) ([]NodeOption, error) {
	nodes, err := cpnode.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]NodeOption, 0, len(nodes))
	for _, node := range nodes {
		if node.NodeType != "edge_node" {
			continue
		}
		items = append(items, nodeOption(&node))
	}
	return items, nil
}

// ListGroups returns pointing group summaries.
func ListGroups(ctx context.Context) ([]GroupItem, error) {
	groups, err := pointing.ListCFPointingGroups(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]GroupItem, 0, len(groups))
	for i := range groups {
		item, buildErr := buildGroupItem(ctx, &groups[i])
		if buildErr != nil {
			return nil, buildErr
		}
		items = append(items, *item)
	}
	return items, nil
}

// CreateGroup creates a pointing group with its primary node active.
func CreateGroup(ctx context.Context, input GroupInput) (*GroupItem, error) {
	group, err := groupFromInput(ctx, nil, input)
	if err != nil {
		return nil, err
	}
	if err = pointing.CreateCFPointingGroup(ctx, group); err != nil {
		return nil, err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_group_create"})
	}
	return buildGroupItem(ctx, group)
}

// UpdateGroup updates a pointing group and queues reconciliation when enabled.
func UpdateGroup(ctx context.Context, id uint, input GroupInput) (*GroupItem, error) {
	existing, err := pointing.GetCFPointingGroup(ctx, id)
	if err != nil {
		return nil, err
	}
	previousMode := existing.TargetMode
	group, err := groupFromInput(ctx, existing, input)
	if err != nil {
		return nil, err
	}
	if err = pointing.SaveCFPointingGroup(ctx, group); err != nil {
		return nil, err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		if err = pointing.UpdateCFPointingGroupMembersProxied(ctx, id, false); err != nil {
			return nil, err
		}
	}
	if err = pointing.MarkCFPointingGroupMembersPending(ctx, id); err != nil {
		return nil, err
	}
	if previousMode == pointing.CFPointingTargetModeSmartDNS || group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_group_update"})
	}
	if group.Enabled {
		if _, err = DispatchGroupSync(ctx, id, "cloudflare_group_update"); err != nil {
			return nil, &dispatchError{err: err}
		}
	}
	return buildGroupItem(ctx, group)
}

// GetGroup returns a group and its members.
func GetGroup(ctx context.Context, id uint) (*GroupDetail, error) {
	group, err := pointing.GetCFPointingGroup(ctx, id)
	if err != nil {
		return nil, err
	}
	item, err := buildGroupItem(ctx, group)
	if err != nil {
		return nil, err
	}
	members, err := listMemberItems(ctx, id)
	if err != nil {
		return nil, err
	}
	return &GroupDetail{Group: *item, Members: members}, nil
}

// DeleteGroup removes every managed remote DNS record and then local state.
func DeleteGroup(ctx context.Context, groupID uint) error {
	group, err := pointing.GetCFPointingGroup(ctx, groupID)
	if err != nil {
		return err
	}
	members, err := pointing.ListCFPointingMembersByGroupID(ctx, groupID)
	if err != nil {
		return err
	}
	for _, member := range members {
		if err = DeleteManagedRecord(ctx, member.ID); err != nil {
			logger.ErrorF(ctx, "[Cloudflare] delete managed DNS record failed: group_id=%d member_id=%d error=%v", groupID, member.ID, err)
			return newValidationError(errDeleteRemoteFailed)
		}
	}
	if err = pointing.DeleteCFPointingGroupAndMembers(ctx, groupID); err != nil {
		return err
	}
	if group.TargetMode == pointing.CFPointingTargetModeSmartDNS {
		listener.EmitSmartDNSSnapshotDirty(ctx, listener.SmartDNSSnapshotDirty{Reason: "cloudflare_group_delete"})
	}
	return nil
}

// ListAvailableDomains returns ZoneDomains not yet assigned to a group.
func ListAvailableDomains(ctx context.Context) ([]AvailableDomain, error) {
	domains, err := pointing.ListAvailableCFZoneDomains(ctx)
	if err != nil {
		return nil, err
	}
	zones, err := cpsite.ListZones(ctx)
	if err != nil {
		return nil, err
	}
	zoneRoots := make(map[uint]string, len(zones))
	for i := range zones {
		zoneRoots[zones[i].ID] = zones[i].Domain
	}
	items := make([]AvailableDomain, 0, len(domains))
	for _, domain := range domains {
		items = append(items, AvailableDomain{
			ID:         domain.ID,
			ZoneID:     domain.ZoneID,
			Domain:     domain.Domain,
			ZoneDomain: zoneRoots[domain.ZoneID],
		})
	}
	return items, nil
}

// GetOverview returns readiness and aggregate sync counts.
func GetOverview(ctx context.Context) (*Overview, error) {
	connection, err := GetConnection(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := pointing.ListCFPointingGroups(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := dnsaccount.List(ctx)
	if err != nil {
		return nil, err
	}
	overview := &Overview{Connection: *connection, GroupCount: len(groups)}
	overview.DNSReady = connection.Ready && connection.Source == pointing.CFConnectionSourceStandalone
	for _, account := range accounts {
		if (account.VerificationStatus == dnsaccount.StatusReady && len(account.Scopes) > 0) ||
			(connection.Ready && connection.DNSAccountID != nil && account.ID == *connection.DNSAccountID && account.LastCheckedAt == nil) {
			overview.DNSReady = true
			break
		}
	}
	for _, group := range groups {
		members, listErr := pointing.ListCFPointingMembersByGroupID(ctx, group.ID)
		if listErr != nil {
			return nil, listErr
		}
		for _, member := range members {
			overview.MemberCount++
			switch member.SyncStatus {
			case pointing.CFMemberSyncOK:
				overview.OKCount++
			case pointing.CFMemberSyncError:
				overview.ErrorCount++
			default:
				overview.PendingCount++
			}
		}
	}
	return overview, nil
}

func groupFromInput(ctx context.Context, existing *pointing.CFPointingGroup, input GroupInput) (*pointing.CFPointingGroup, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, newValidationError(errGroupNameRequired)
	}
	targetMode, err := resolveGroupTargetMode(input.TargetMode)
	if err != nil {
		return nil, err
	}
	ttl, err := resolveGroupTTL(existing, input.TTL)
	if err != nil {
		return nil, err
	}
	recordType, recordContent, err := resolveCustomGroupRecord(targetMode, input.RecordType, input.RecordContent)
	if err != nil {
		return nil, err
	}
	smartDNSPolicyID, smartDNSTargetHost, err := resolveSmartDNSGroupTarget(ctx, existing, targetMode, name, input)
	if err != nil {
		return nil, err
	}
	defaultProxied := input.DefaultProxied
	if targetMode == pointing.CFPointingTargetModeSmartDNS {
		recordType = recordTypeCNAME
		recordContent = smartDNSTargetHost
		defaultProxied = false
	}
	primaryNodeID, activeNodeID, backupNodeID, err := resolveGroupAssignment(ctx, existing, targetMode, input)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		existing = &pointing.CFPointingGroup{}
	}
	existing.Name = name
	existing.TargetMode = targetMode
	existing.RecordType = recordType
	existing.RecordContent = recordContent
	existing.SmartDNSPolicyID = smartDNSPolicyID
	existing.SmartDNSTargetHost = smartDNSTargetHost
	existing.TTL = ttl
	existing.PrimaryNodeID = primaryNodeID
	existing.ActiveNodeID = activeNodeID
	existing.BackupNodeID = backupNodeID
	existing.DefaultProxied = defaultProxied
	existing.Enabled = input.Enabled
	if err := checkGroupAliases(ctx, existing); err != nil {
		return nil, err
	}
	return existing, nil
}

func resolveGroupTargetMode(raw string) (string, error) {
	targetMode := strings.TrimSpace(raw)
	if targetMode == "" {
		return pointing.CFPointingTargetModeNode, nil
	}
	if targetMode != pointing.CFPointingTargetModeNode && targetMode != pointing.CFPointingTargetModeCustom && targetMode != pointing.CFPointingTargetModeSmartDNS {
		return "", newValidationError(errGroupTargetModeInvalid)
	}
	return targetMode, nil
}

func resolveSmartDNSGroupTarget(
	ctx context.Context,
	existing *pointing.CFPointingGroup,
	targetMode string,
	groupName string,
	input GroupInput,
) (*uint, string, error) {
	if targetMode != pointing.CFPointingTargetModeSmartDNS {
		return nil, "", nil
	}
	delegation, err := loadSmartDNSDelegationDomain(ctx)
	if err != nil {
		return nil, "", err
	}
	if input.SmartDNSPolicyID == nil || *input.SmartDNSPolicyID == 0 {
		return nil, "", newValidationError(errSmartDNSPolicyInvalid)
	}
	policyID := *input.SmartDNSPolicyID
	host := resolveSmartDNSTargetHost(existing, delegation, groupName, input.SmartDNSTargetHost)
	if !validCNAMEContent(host) || (host != delegation && !strings.HasSuffix(host, "."+delegation)) {
		return nil, "", newValidationError(errSmartDNSHostInvalid)
	}
	return &policyID, host, nil
}

func loadSmartDNSDelegationDomain(ctx context.Context) (string, error) {
	cfg, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeySmartDNSDelegationDomain)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	delegation := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.Value)), ".")
	if delegation == "" || !validCNAMEContent(delegation) {
		return "", newValidationError(errSmartDNSDelegationUnset)
	}
	return delegation, nil
}

func aliasBindingError(err error) error {
	var problem interface{ StatusCode() int }
	if errors.As(err, &problem) {
		return newValidationError(err.Error())
	}
	return err
}

func checkGroupAliases(ctx context.Context, group *pointing.CFPointingGroup, extraIDs ...uint) error {
	if group.TargetMode != pointing.CFPointingTargetModeSmartDNS {
		return nil
	}
	if group.SmartDNSPolicyID == nil {
		return newValidationError(errSmartDNSPolicyInvalid)
	}
	policy, err := cpdns.GetPolicy(ctx, *group.SmartDNSPolicyID)
	if err != nil {
		return aliasBindingError(err)
	}
	if group.Enabled && !policy.Enabled {
		return newValidationError(errSmartDNSPolicyInvalid)
	}
	targets := policy.CNAMETargets
	if len(targets) == 0 {
		return nil
	}
	var ids []uint
	if group.ID != 0 {
		members, err := pointing.ListCFPointingMembersByGroupID(ctx, group.ID)
		if err != nil {
			return err
		}
		for _, member := range members {
			ids = append(ids, member.ZoneDomainID)
		}
	}
	ids = append(ids, extraIDs...)
	domains, err := cpsite.DomainNames(ctx, ids)
	if err != nil {
		return err
	}
	delegation, err := loadSmartDNSDelegationDomain(ctx)
	if err != nil {
		return err
	}
	route := protocol.DNSSnapshotDomainRoute{GroupID: group.ID, PolicyID: policy.ID, TargetHost: group.SmartDNSTargetHost}
	for _, domain := range domains {
		route.MemberDomains = append(route.MemberDomains, cpdns.NormalizeDomain(domain))
	}
	if err := cpdns.CheckAliasRoutes(ctx, delegation, policy.ID, targets, &route); err != nil {
		return aliasBindingError(err)
	}
	if group.Enabled {
		if err := cpdns.CheckAliasWorkers(ctx, websocket.DNSInstanceSupportsAliases); err != nil {
			return aliasBindingError(err)
		}
	}
	return nil
}

func resolveSmartDNSTargetHost(
	existing *pointing.CFPointingGroup,
	delegation string,
	groupName string,
	requestedHost string,
) string {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(requestedHost)), ".")
	if host == "" && existing != nil && strings.TrimSpace(existing.SmartDNSTargetHost) != "" {
		candidate := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(existing.SmartDNSTargetHost)), ".")
		if candidate == delegation || strings.HasSuffix(candidate, "."+delegation) {
			return candidate
		}
	}
	if host != "" {
		return host
	}
	return buildDefaultSmartDNSLabel(groupName) + "." + delegation
}

func buildDefaultSmartDNSLabel(groupName string) string {
	label := smartDNSLabelSanitizer.ReplaceAllString(strings.ToLower(strings.TrimSpace(groupName)), "-")
	label = strings.Trim(label, "-")
	if label == "" {
		label = fmt.Sprintf("smartdns-%d", time.Now().Unix()%smartDNSFallbackSuffixMod)
	}
	if len(label) > maxDNSLabelLength {
		label = strings.TrimRight(label[:maxDNSLabelLength], "-")
	}
	if label == "" {
		return "edge"
	}
	return label
}

func resolveGroupTTL(existing *pointing.CFPointingGroup, explicit *int) (int, error) {
	ttl := automaticTTL
	if existing != nil {
		ttl = groupTTL(existing)
	}
	if explicit != nil {
		ttl = *explicit
	}
	if ttl != automaticTTL && (ttl < minManualTTL || ttl > maxManualTTL) {
		return 0, newValidationError(errGroupTTLInvalid)
	}
	return ttl, nil
}

func resolveCustomGroupRecord(targetMode, rawType, rawContent string) (string, string, error) {
	recordType := strings.ToUpper(strings.TrimSpace(rawType))
	if recordType == "" {
		recordType = "A"
	}
	recordContent := strings.TrimSpace(rawContent)
	if targetMode != pointing.CFPointingTargetModeCustom {
		return recordType, recordContent, nil
	}
	if !validCustomRecordType(recordType) {
		return "", "", newValidationError(errRecordTypeInvalid)
	}
	if !validCustomRecordContent(recordType, recordContent) {
		return "", "", newValidationError(errRecordContentInvalid)
	}
	return recordType, recordContent, nil
}

func resolveGroupAssignment(ctx context.Context, existing *pointing.CFPointingGroup, targetMode string, input GroupInput) (uint, uint, *uint, error) {
	if targetMode != pointing.CFPointingTargetModeNode {
		return 0, 0, nil, nil
	}
	primaryNodeID, backupNodeID, err := resolveGroupNodes(ctx, input)
	if err != nil {
		return 0, 0, nil, err
	}
	activeNodeID := primaryNodeID
	if existing != nil && existing.TargetMode == targetMode && existing.PrimaryNodeID == primaryNodeID && equalOptionalUint(existing.BackupNodeID, backupNodeID) {
		activeNodeID = existing.ActiveNodeID
	}
	return primaryNodeID, activeNodeID, backupNodeID, nil
}

// groupTTL preserves the 300s legacy default; zero in DB is normalized before sending to Cloudflare.
func groupTTL(group *pointing.CFPointingGroup) int {
	if group.TTL == 0 {
		return legacyDefaultTTL
	}
	return group.TTL
}

func equalOptionalUint(left, right *uint) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func resolveGroupNodes(ctx context.Context, input GroupInput) (uint, *uint, error) {
	if input.BackupNodeID != nil && *input.BackupNodeID == input.PrimaryNodeID {
		return 0, nil, newValidationError(errGroupNodeSame)
	}
	primary, err := validEdgeNode(ctx, input.PrimaryNodeID, true)
	if err != nil {
		return 0, nil, err
	}
	if input.BackupNodeID != nil {
		if _, err = validEdgeNode(ctx, *input.BackupNodeID, false); err != nil {
			return 0, nil, err
		}
	}
	return primary.ID, input.BackupNodeID, nil
}

func validCustomRecordType(recordType string) bool {
	return recordType == recordTypeCNAME || recordType == "A" || recordType == "AAAA"
}

func validCustomRecordContent(recordType, content string) bool {
	switch recordType {
	case "A":
		return isIPv4(content)
	case "AAAA":
		return isIPv6(content)
	case recordTypeCNAME:
		return validCNAMEContent(content)
	default:
		return false
	}
}

func isIPv4(content string) bool {
	ip := net.ParseIP(content)
	return ip != nil && ip.To4() != nil
}

func isIPv6(content string) bool {
	ip := net.ParseIP(content)
	return ip != nil && ip.To4() == nil
}

func validCNAMEContent(content string) bool {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(content)), ".")
	return len(host) > 0 && len(host) <= 253 && net.ParseIP(host) == nil && cnameHostPattern.MatchString(host)
}

func validEdgeNode(ctx context.Context, id uint, requireIPv4 bool) (*cpnode.OpenFlareNode, error) {
	node, err := cpnode.GetNodeByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newValidationError(errNodeInvalid)
		}
		return nil, err
	}
	if node.NodeType != "edge_node" {
		return nil, newValidationError(errNodeInvalid)
	}
	if node.IsQuarantined() {
		return nil, newValidationError(errNodeQuarantined)
	}
	if requireIPv4 {
		parsed := net.ParseIP(strings.TrimSpace(node.IP))
		if parsed == nil || parsed.To4() == nil || parsed.IsUnspecified() {
			return nil, newValidationError(errNodeIPv4Required)
		}
	}
	return node, nil
}

func buildGroupItem(ctx context.Context, group *pointing.CFPointingGroup) (*GroupItem, error) {
	targetMode := group.TargetMode
	if targetMode == "" {
		targetMode = pointing.CFPointingTargetModeNode
	}
	primary := (*cpnode.OpenFlareNode)(nil)
	active := (*cpnode.OpenFlareNode)(nil)
	var err error
	if targetMode == pointing.CFPointingTargetModeNode {
		primary, err = lookupGroupNode(ctx, group.ID, group.PrimaryNodeID)
		if err != nil {
			return nil, err
		}
		active, err = lookupGroupNode(ctx, group.ID, group.ActiveNodeID)
		if err != nil {
			return nil, err
		}
	}
	count, err := pointing.CountCFPointingMembersByGroupID(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	item := &GroupItem{
		ID:                 group.ID,
		Name:               group.Name,
		TargetMode:         targetMode,
		RecordType:         group.RecordType,
		RecordContent:      group.RecordContent,
		SmartDNSPolicyID:   group.SmartDNSPolicyID,
		SmartDNSTargetHost: group.SmartDNSTargetHost,
		PrimaryNode:        nodeOptionForID(group.PrimaryNodeID, primary),
		ActiveNode:         nodeOptionForID(group.ActiveNodeID, active),
		DefaultProxied:     group.DefaultProxied && targetMode != pointing.CFPointingTargetModeSmartDNS,
		Enabled:            group.Enabled,
		MemberCount:        count,
		CreatedAt:          group.CreatedAt,
		UpdatedAt:          group.UpdatedAt,
	}
	if targetMode == pointing.CFPointingTargetModeSmartDNS && group.SmartDNSPolicyID != nil {
		name, _, err := cpdns.LookupPolicyName(ctx, *group.SmartDNSPolicyID)
		if err != nil {
			return nil, err
		}
		item.SmartDNSPolicyName = name
	}
	item.TTL = groupTTL(group)
	if group.BackupNodeID != nil {
		backup, backupErr := lookupGroupNode(ctx, group.ID, *group.BackupNodeID)
		if backupErr != nil {
			return nil, backupErr
		}
		option := nodeOptionForID(*group.BackupNodeID, backup)
		item.BackupNode = &option
	}
	return item, nil
}

func lookupGroupNode(ctx context.Context, groupID, nodeID uint) (*cpnode.OpenFlareNode, error) {
	node, err := cpnode.GetNodeByID(ctx, nodeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[Cloudflare] pointing group references missing node: group_id=%d node_id=%d", groupID, nodeID)
		return nil, nil
	}
	return node, err
}

func nodeOptionForID(id uint, node *cpnode.OpenFlareNode) NodeOption {
	if node == nil {
		return NodeOption{ID: id}
	}
	return nodeOption(node)
}

func nodeOption(node *cpnode.OpenFlareNode) NodeOption {
	return NodeOption{ID: node.ID, Name: node.Name, IP: node.IP}
}
