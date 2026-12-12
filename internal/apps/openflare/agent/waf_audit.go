// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

const (
	wafAuditReasonLength    = 48
	wafAuditMethodLength    = 24
	wafAuditFlowLength      = 240
	wafAuditNodeIDLength    = 128
	wafAuditGroupNameLength = 100
	wafAuditRuleLimit       = 16
	wafAuditCategoryLength  = 48
	wafAuditMessageLength   = 160
	wafAuditLevelLength     = 16
	wafAuditPathLength      = 2048
	wafRequestPreviewBytes  = 8 * 1024
)

func serializeWAFAudit(audit *protocol.WAFAudit) (string, string, error) {
	if audit == nil || (audit.Action != "blocked" && audit.Action != "observed") {
		return "", "", nil
	}
	value := *audit
	value.Reason = truncateForDatabase(value.Reason, wafAuditReasonLength)
	value.Method = truncateForDatabase(value.Method, wafAuditMethodLength)
	value.FlowName = truncateForDatabase(value.FlowName, wafAuditFlowLength)
	value.FlowNodeID = truncateForDatabase(value.FlowNodeID, wafAuditNodeIDLength)
	value.AttackGroupName = truncateForDatabase(value.AttackGroupName, wafAuditGroupNameLength)
	if value.Request != nil && len(value.Request.Message) > wafRequestPreviewBytes {
		preview := *value.Request
		end := wafRequestPreviewBytes
		for !utf8.RuneStart(preview.Message[end]) {
			end--
		}
		preview.Message = preview.Message[:end]
		preview.Truncated = true
		value.Request = &preview
	}
	rules := audit.Rules[:min(len(audit.Rules), wafAuditRuleLimit)]
	value.Rules = make([]protocol.WAFRuleMatch, 0, len(rules))
	for _, entry := range rules {
		entry.Category = truncateForDatabase(entry.Category, wafAuditCategoryLength)
		entry.Message = truncateForDatabase(entry.Message, wafAuditMessageLength)
		entry.Level = truncateForDatabase(entry.Level, wafAuditLevelLength)
		value.Rules = append(value.Rules, entry)
	}
	data, err := json.Marshal(value)
	return value.Action, string(data), err
}

// Keep the Edge order. Malformed observations never suppress the request,
// change the WAF decision or cause a whole telemetry batch to be rejected.
func attachDetectionEvents(record *model.OpenFlareAccessLog, batch *protocol.DetectionBatch) {
	if batch == nil || record.WAFAction == "" {
		return
	}
	count := min(len(batch.Events), analytics.MaxRequestEvents)
	if batch.Truncated || count < len(batch.Events) {
		record.DetectionsTruncated = 1
	}
	seen := make(map[string]bool, count)
	record.SecurityEvents = make([]analytics.RequestSecurityEvent, 0, count)
	for i := range batch.Events[:count] {
		item := &batch.Events[i]
		if seen[item.EventID] || item.EventID == record.RequestID || item.FlowID > math.MaxInt64 || !validDetection(item) {
			record.DetectionsTruncated = 1
			continue
		}
		event := analytics.RequestSecurityEvent{
			EventID: item.EventID, FlowID: int64(item.FlowID), FlowNodeID: item.FlowNodeID,
			Reason: item.Reason, RuleID: item.RuleID, RuleLevel: item.RuleLevel,
		}
		if item.AttackGroupID != nil {
			group := *item.AttackGroupID
			if group > math.MaxInt64 {
				record.DetectionsTruncated = 1
				continue
			}
			value := int64(group)
			event.AttackGroupID = &value
		}
		seen[item.EventID] = true
		record.SecurityEvents = append(record.SecurityEvents, event)
		record.DetectionCount++
	}
}

func validDetection(e *protocol.DetectionEvent) bool {
	return protocol.ValidLogID(e.EventID) &&
		validEvidenceField(e.FlowNodeID, wafAuditNodeIDLength) &&
		validEvidenceField(e.Reason, wafAuditReasonLength) &&
		validEvidenceField(e.RuleLevel, wafAuditLevelLength)
}

func validEvidenceField(value string, maxBytes int) bool {
	return len(value) <= maxBytes && !strings.ContainsRune(value, 0) && utf8.ValidString(value)
}

func attackRequestPath(uri string) string {
	path, _, _ := strings.Cut(uri, "?")
	return truncateForDatabase(path, wafAuditPathLength)
}
