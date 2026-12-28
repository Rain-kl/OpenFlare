// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	cpobs "github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

type detectionView struct {
	EventID         string  `json:"event_id"`
	Ordinal         int16   `json:"ordinal"`
	FlowID          int64   `json:"flow_id,string"`
	FlowName        string  `json:"flow_name,omitempty"`
	FlowNodeID      string  `json:"flow_node_id"`
	FlowNodeName    string  `json:"flow_node_name,omitempty"`
	FlowNodeType    string  `json:"flow_node_type,omitempty"`
	Reason          string  `json:"reason"`
	GroupID         *int64  `json:"attack_group_id,string,omitempty"`
	AttackGroupName string  `json:"attack_group_name,omitempty"`
	RuleID          *uint32 `json:"rule_id,omitempty"`
	RuleLevel       string  `json:"rule_level,omitempty"`
}

// A bounded allowlist, not the original audit object. Never return its
// request preview, free-form rule messages or protected patterns.
type decisionView struct {
	ActualAction     string                           `json:"actual_action,omitempty"`
	DisplayScore     *float64                         `json:"display_score,omitempty"`
	ScoreComplete    *bool                            `json:"score_complete,omitempty"`
	RawUnits         *uint64                          `json:"raw_units,omitempty"`
	RawBlockBoundary *uint64                          `json:"raw_block_boundary,omitempty"`
	Contributions    []protocol.WAFFamilyContribution `json:"family_contributions,omitempty"`
}

type requestView struct {
	AccessLogView
	RequestID       string          `json:"request_id,omitempty"`
	HTTPMethod      string          `json:"http_method,omitempty"`
	StartedAtUnixUs int64           `json:"started_at_unix_us,omitempty"`
	ClientIPSource  string          `json:"client_ip_source,omitempty"`
	PeerAddr        string          `json:"peer_addr,omitempty"`
	SiteRouteID     uint64          `json:"site_route_id,string,omitempty"`
	WAFAction       string          `json:"waf_action,omitempty"`
	DetailState     string          `json:"detail_state,omitempty"`
	DetectionCount  int16           `json:"detection_count"`
	Truncated       bool            `json:"detections_truncated"`
	Detections      []detectionView `json:"detections,omitempty"`
	Decision        *decisionView   `json:"decision,omitempty"`
}

type requestTrendPoint struct {
	At           time.Time `json:"at"`
	Requests     int64     `json:"requests"`
	SecurityHits int64     `json:"security_hits"`
}

type requestPage struct {
	Trend         []requestTrendPoint `json:"trend,omitempty"`
	BucketSeconds int64               `json:"bucket_seconds,omitempty"`
	Items         []requestView       `json:"items"`
	Page          int                 `json:"page"`
	PageSize      int                 `json:"page_size"`
	HasMore       bool                `json:"has_more"`
	TotalRecord   int64               `json:"total_record"`
	TotalIP       int64               `json:"total_ip"`
}

func toUintID(v int64) (uint, bool) {
	if v <= 0 || uint64(v) > uint64(^uint(0)) {
		return 0, false
	}
	return uint(v), true
}

func loadDetectionMeta(ctx context.Context, rows []*model.OpenFlareAccessLog) (map[uint]cpsecurity.WAFFlowMeta, map[uint]string) {
	var flowIDs []uint
	var groupIDs []uint
	seenGroups := make(map[uint]struct{})
	for _, r := range rows {
		if r == nil {
			continue
		}
		for _, e := range r.SecurityEvents {
			if id, ok := toUintID(e.FlowID); ok {
				flowIDs = append(flowIDs, id)
			}
			if e.AttackGroupID != nil {
				if id, ok := toUintID(*e.AttackGroupID); ok {
					if _, seen := seenGroups[id]; !seen {
						seenGroups[id] = struct{}{}
						groupIDs = append(groupIDs, id)
					}
				}
			}
		}
	}
	var flowMetas map[uint]cpsecurity.WAFFlowMeta
	if len(flowIDs) > 0 {
		loaded, err := cpsecurity.ResolveWAFFlowMeta(ctx, flowIDs)
		if err != nil {
			logger.WarnF(ctx, "[Observability] resolve WAF flow metadata: %v", err)
		} else {
			flowMetas = loaded
		}
	}
	var groupNames map[uint]string
	if len(groupIDs) > 0 {
		groups, err := cpsecurity.ListAttackGroups(ctx, groupIDs)
		if err != nil {
			logger.WarnF(ctx, "[Observability] resolve attack group names: %v", err)
		} else {
			groupNames = make(map[uint]string, len(groups))
			for _, group := range groups {
				groupNames[group.ID] = group.Name
			}
		}
	}
	return flowMetas, groupNames
}

func projectRequest(r *model.OpenFlareAccessLog, names map[string]string, flowMetas map[uint]cpsecurity.WAFFlowMeta, groupNames map[uint]string, exact bool) requestView {
	v := requestView{AccessLogView: buildAccessLogView(r, names), RequestID: r.RequestID, HTTPMethod: r.HTTPMethod, StartedAtUnixUs: r.StartedAtUnixUs,
		ClientIPSource: r.ClientIPSource, PeerAddr: r.PeerAddr, SiteRouteID: r.SiteRouteID, WAFAction: r.WAFAction, DetailState: r.DetailState,
		DetectionCount: r.DetectionCount, Truncated: r.DetectionsTruncated != 0}
	if n := strings.IndexAny(v.Path, "?#"); n >= 0 {
		v.Path = v.Path[:n]
	}
	if !exact {
		return v
	}
	for _, e := range r.SecurityEvents {
		item := detectionView{EventID: e.EventID, Ordinal: e.Ordinal, FlowID: e.FlowID, FlowNodeID: e.FlowNodeID,
			Reason: e.Reason, GroupID: e.AttackGroupID, RuleID: e.RuleID, RuleLevel: e.RuleLevel}
		if id, ok := toUintID(e.FlowID); ok {
			if flow, ok := flowMetas[id]; ok {
				item.FlowName = flow.Name
				if node, ok := flow.Nodes[e.FlowNodeID]; ok {
					item.FlowNodeName = node.Label
					item.FlowNodeType = node.Type
				}
			}
		}
		if e.AttackGroupID != nil {
			if id, ok := toUintID(*e.AttackGroupID); ok {
				item.AttackGroupName = groupNames[id]
			}
		}
		v.Detections = append(v.Detections, item)
	}
	const maxAuditBytes = 64 << 10
	if r.WAFAudit != "" && len(r.WAFAudit) <= maxAuditBytes {
		var decision *decisionView
		if json.Unmarshal([]byte(r.WAFAudit), &decision) == nil {
			v.Decision = decision
		}
	}
	return v
}

func readRequestFilters(c *gin.Context, q *model.OpenFlareAccessLogQuery) error {
	if host, ok := c.GetQuery("exact_host"); ok {
		if host == "" || strings.TrimSpace(host) != host || q.Host != "" {
			return newValidationError("invalid exact_host")
		}
		q.ExactHost = host
	}
	if raw, ok := c.GetQuery("site_route_id"); ok {
		id, err := strconv.ParseUint(raw, 10, 63)
		if err != nil {
			return newValidationError("invalid site_route_id")
		}
		q.SiteRouteID = &id
	}
	q.HTTPMethod = c.Query("http_method")
	if q.HTTPMethod != "" && !analytics.ValidHTTPMethod(q.HTTPMethod) {
		return newValidationError("invalid http_method")
	}
	q.WAFAction = c.Query("waf_action")
	switch q.WAFAction {
	case "", "none", "all", "blocked", "observed":
	default:
		return newValidationError("invalid waf_action")
	}
	if raw := c.Query("rule_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || id == 0 {
			return newValidationError("invalid rule_id")
		}
		q.MatchedRuleID = uint32(id)
	}
	if raw := c.Query("status_class"); raw != "" {
		if q.StatusCode != 0 {
			return newValidationError("status_code and status_class cannot be used together")
		}
		if len(raw) != 3 || raw[0] < '1' || raw[0] > '5' || raw[1:] != "xx" {
			return newValidationError("invalid status_class")
		}
		q.StatusClass = int(raw[0] - '0')
	}
	switch state := protocol.DetailCapture(c.Query("detail_state")); state {
	case "":
	case "available":
		q.DetailLiveAtUnixUs = time.Now().UnixMicro()
	case protocol.DetailCollected, protocol.DetailDisabled, protocol.DetailNotObserved, protocol.DetailOverLimit:
		q.DetailState = string(state)
	default:
		return newValidationError("invalid detail_state")
	}
	return nil
}

func validRequestPagination(c *gin.Context) bool {
	const maxPage = 10000
	for key, limit := range map[string]int{"p": maxPage, "page_size": maxAccessLogPageSize} {
		if s, ok := c.GetQuery(key); ok {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n > limit || key == "page_size" && n == 0 {
				return false
			}
		}
	}
	return true
}

func readRequestSearch(c *gin.Context) (model.OpenFlareAccessLogQuery, string, error) {
	const maxWindow = 31 * 24 * time.Hour
	var q model.OpenFlareAccessLogQuery
	input, err := readAccessLogQuery(c)
	if err != nil {
		return q, "", err
	}
	requestID, eventID := c.Query("request_id"), c.Query("event_id")
	if requestID != "" && !protocol.ValidLogID(requestID) || eventID != "" && !protocol.ValidLogID(eventID) {
		return q, "", newValidationError("invalid request_id or event_id")
	}
	if !validRequestPagination(c) {
		return q, "", newValidationError("invalid request page")
	}
	q, err = buildModelAccessLogQuery(normalizeAccessLogQuery(input))
	if err != nil {
		return q, "", err
	}
	if q.Since.IsZero() || q.Until.IsZero() {
		return q, "", newValidationError("invalid request window")
	}
	if q.Until.Sub(q.Since) > maxWindow {
		return q, "", newValidationError("request window exceeds 31 days")
	}
	if err = readRequestFilters(c, &q); err != nil {
		return q, "", err
	}
	q.RequestID = requestID
	q.ExactRemoteAddr = true
	if input.Since == "" && input.Until == "" {
		if (requestID != "" || eventID != "") && q.MatchedRuleID == 0 && q.DetailLiveAtUnixUs == 0 {
			q.Since, q.Until = time.Time{}, time.Time{}
		} else {
			q.Since = q.Until.Add(-time.Hour)
		}
	}
	return q, eventID, nil
}

// Fill empty UTC buckets only inside this explicit query window. A partial
// first or last bucket counts only rows allowed by the same request filters.
func requestTrend(q model.OpenFlareAccessLogQuery, page cpobs.RequestPage) []requestTrendPoint {
	step := page.StepSeconds
	if step <= 0 || !q.Since.Before(q.Until) {
		return nil
	}
	start := q.Since.Unix()
	start -= ((start % step) + step) % step
	last := q.Until.Add(-time.Nanosecond).Unix()
	n := (last-start)/step + 1
	const maxPoints = 61
	if n < 1 || n > maxPoints {
		return nil
	}
	out := make([]requestTrendPoint, n)
	for i := range out {
		out[i].At = time.Unix(start+int64(i)*step, 0).UTC()
	}
	for _, p := range page.Trend {
		if p.BucketEpoch >= start && p.BucketEpoch <= last {
			i := (p.BucketEpoch - start) / step
			out[i].Requests = p.RequestCount
			out[i].SecurityHits = p.SecurityHits
		}
	}
	return out
}

// SearchRequestsHandler searches request summaries, never request attachments.
// @Summary 查询统一请求日志
// @Description 仅管理员会话。默认最近一小时，时间窗最长 31 天。精确请求或事件 ID 未指定时间且未筛规则或有效详情时可跨保留期查询；只有精确定位时返回检测事件和裁决摘要。详情内容必须另行通过审计接口读取。
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param exact_host query string false "精确域名，不和 host 前缀同时使用"
// @Param site_route_id query string false "请求记录的站点路由 ID，0 表示未知"
// @Param request_id query string false "请求 ID"
// @Param event_id query string false "检测事件 ID"
// @Param http_method query string false "原始方法"
// @Param waf_action query string false "防护结果：all、none、blocked、observed"
// @Param rule_id query int false "检测规则 ID"
// @Param trend query bool false "按当前过滤条件查询请求与命中趋势，精确 ID 查询不返回趋势"
// @Param detail_state query string false "采集状态或 available（存在未到期行）"
// @Param node_id query string false "节点 ID"
// @Param remote_addr query string false "来源地址精确匹配"
// @Param host query string false "主机前缀"
// @Param path query string false "路径前缀"
// @Param status_code query int false "HTTP 状态码"
// @Param status_class query string false "HTTP 状态码段（1xx-5xx），不与 status_code 同时使用"
// @Param since query string false "起始时间 RFC3339（包含）"
// @Param until query string false "结束时间 RFC3339（不含）"
// @Param p query int false "从 0 开始，最多 10000"
// @Param page_size query int false "每页最多 200"
// @Success 200 {object} response.Any{data=requestPage}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/requests [get]
func SearchRequestsHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	q, eventID, err := readRequestSearch(c)
	if abortObservabilityError(c, err) {
		return
	}
	ctx := c.Request.Context()
	page, err := cpobs.SearchRequests(ctx, q, eventID, c.Query("trend") == "true")
	if err != nil {
		response.AbortWithError(c, http.StatusServiceUnavailable, "Request search unavailable")
		return
	}
	names, err := listNodeNameMap(ctx, page.Rows)
	if err != nil {
		response.AbortWithError(c, http.StatusServiceUnavailable, "Request search unavailable")
		return
	}
	exact := q.RequestID != "" || eventID != ""
	var flowMetas map[uint]cpsecurity.WAFFlowMeta
	var groupNames map[uint]string
	if exact {
		flowMetas, groupNames = loadDetectionMeta(ctx, page.Rows)
	}
	result := requestPage{Trend: requestTrend(q, page), BucketSeconds: page.StepSeconds, Items: make([]requestView, 0, len(page.Rows)), Page: q.Page, PageSize: q.PageSize,
		HasMore: int64((q.Page+1)*q.PageSize) < page.Total, TotalRecord: page.Total, TotalIP: page.IPs}
	for _, r := range page.Rows {
		result.Items = append(result.Items, projectRequest(r, names, flowMetas, groupNames, exact))
	}
	c.JSON(http.StatusOK, response.OK(result))
}
