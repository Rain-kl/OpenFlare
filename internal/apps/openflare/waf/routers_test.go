// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newWAFTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(response.ErrorHandlerMiddleware())
	router.GET("/sites/:route_id/rule-groups", GetSiteRuleGroupsHandler)
	router.POST("/sites/:route_id/rule-groups", ReplaceSiteRuleGroupsHandler)
	router.GET("/ip-groups", ListIPGroupsHandler)
	router.GET("/ip-groups/:id", GetIPGroupHandler)
	router.POST("/ip-groups", CreateIPGroupHandler)
	router.POST("/ip-groups/:id/update", UpdateIPGroupHandler)
	router.POST("/ip-groups/:id/delete", DeleteIPGroupHandler)
	router.POST("/ip-groups/:id/sync", SyncIPGroupHandler)
	router.GET("/attack-groups", ListAttackGroupsHandler)
	router.POST("/attack-groups", CreateAttackGroupHandler)
	router.POST("/attack-groups/:id/update", UpdateAttackGroupHandler)
	router.GET("/request-whitelist", ListRequestWhitelistHandler)
	router.POST("/request-whitelist", CreateRequestWhitelistHandler)
	router.POST("/request-whitelist/:id/update", UpdateRequestWhitelistHandler)
	router.POST("/request-whitelist/:id/delete", DeleteRequestWhitelistHandler)
	return router
}

func performWAFJSONRequest(router *gin.Engine, method, path string, payload any) *httptest.ResponseRecorder {
	var body bytes.Buffer
	if payload != nil {
		if raw, ok := payload.(string); ok {
			body.WriteString(raw)
		} else {
			_ = json.NewEncoder(&body).Encode(payload)
		}
	}
	req := httptest.NewRequest(method, path, &body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestRequestWhitelistHandlersCRUDAndNotFoundDelete(t *testing.T) {
	cleanup := setupWAFTestDB(t)
	defer cleanup()
	router := newWAFTestRouter()
	ctx := context.Background()

	listEmpty := performWAFJSONRequest(router, http.MethodGet, "/request-whitelist", nil)
	require.Equal(t, http.StatusOK, listEmpty.Code, listEmpty.Body.String())

	created := performWAFJSONRequest(router, http.MethodPost, "/request-whitelist", whitelistEntryInput{
		Domain:    "api.example.com",
		PathMatch: "prefix",
		Path:      "/health",
	})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	var createEnv struct {
		Data cpsecurity.WAFWhitelistEntry `json:"data"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createEnv))
	entryID := createEnv.Data.ID
	require.NotZero(t, entryID)

	updated := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/request-whitelist/%d/update", entryID), whitelistEntryInput{
		Domain:    "*.example.com",
		PathMatch: "exact",
		Path:      "/healthz",
	})
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())

	missingUpdate := performWAFJSONRequest(router, http.MethodPost, "/request-whitelist/9999/update", whitelistEntryInput{
		Domain:    "api.example.com",
		PathMatch: "exact",
		Path:      "/healthz",
	})
	require.Equal(t, http.StatusNotFound, missingUpdate.Code, missingUpdate.Body.String())

	deleted := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/request-whitelist/%d/delete", entryID), nil)
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())

	missingDelete := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/request-whitelist/%d/delete", entryID), nil)
	require.Equal(t, http.StatusNotFound, missingDelete.Code, missingDelete.Body.String())

	err := cpsecurity.DeleteWAFWhitelistEntry(ctx, entryID)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func singleBranchRuleGraph(nodeID string, nodeType RuleNodeType, cfg any) (RuleGraph, error) {
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return RuleGraph{}, err
	}
	return RuleGraph{
		SchemaVersion: RuleGraphSchemaVersion,
		Nodes: []RuleNode{
			{ID: "start", Type: RuleNodeStart, Config: json.RawMessage(`{}`)},
			{ID: nodeID, Type: nodeType, Config: cfgJSON},
			{ID: "block", Type: RuleNodeBlock, Config: json.RawMessage(`{"status_code":403}`)},
			{ID: "allow", Type: RuleNodeAllow, Config: json.RawMessage(`{}`)},
		},
		Edges: []RuleEdge{
			{ID: "e1", Source: "start", SourceHandle: "next", Target: nodeID},
			{ID: "e2", Source: nodeID, SourceHandle: "true", Target: "block"},
			{ID: "e3", Source: nodeID, SourceHandle: "false", Target: "allow"},
		},
	}, nil
}

func TestAttackGroupHandlersAndConflictMapping(t *testing.T) {
	cleanup := setupWAFTestDB(t)
	defer cleanup()
	router := newWAFTestRouter()
	ctx := context.Background()

	created := performWAFJSONRequest(router, http.MethodPost, "/attack-groups", AttackGroupInput{
		Name:   "Strict API Guard",
		Levels: map[string]string{"sql_injection": "strict", "xss": "balanced"},
	})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	var createEnv struct {
		Data cpsecurity.AttackGroup `json:"data"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createEnv))
	groupID := createEnv.Data.ID
	require.NotZero(t, groupID)
	require.Equal(t, cpsecurity.DefaultAttackGroupBlockThreshold, createEnv.Data.BlockThreshold)

	listRec := performWAFJSONRequest(router, http.MethodGet, "/attack-groups", nil)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())

	customThreshold := 120
	updated := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/attack-groups/%d/update", groupID), AttackGroupInput{
		Name:           "Balanced API Guard",
		Levels:         map[string]string{"sql_injection": "balanced", "generic_injection": "essential", "xxe": "essential", "csrf": "balanced"},
		BlockThreshold: &customThreshold,
	})
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	var updateEnv struct {
		Data cpsecurity.AttackGroup `json:"data"`
	}
	require.NoError(t, json.Unmarshal(updated.Body.Bytes(), &updateEnv))
	require.Equal(t, uint(120), updateEnv.Data.BlockThreshold)

	// Omitting block_threshold on update retains the stored threshold.
	retainedUpdate := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/attack-groups/%d/update", groupID), AttackGroupInput{
		Name:   "Balanced API Guard",
		Levels: map[string]string{"sql_injection": "balanced", "generic_injection": "essential", "xxe": "essential", "csrf": "balanced"},
	})
	require.Equal(t, http.StatusOK, retainedUpdate.Code, retainedUpdate.Body.String())
	require.NoError(t, json.Unmarshal(retainedUpdate.Body.Bytes(), &updateEnv))
	require.Equal(t, uint(120), updateEnv.Data.BlockThreshold)

	for _, invalid := range []int{0, -1, 1001} {
		invalidVal := invalid
		badThreshold := performWAFJSONRequest(router, http.MethodPost, "/attack-groups", AttackGroupInput{
			Name:           "Bad Threshold",
			Levels:         map[string]string{"sql_injection": "balanced"},
			BlockThreshold: &invalidVal,
		})
		require.Equal(t, http.StatusBadRequest, badThreshold.Code, badThreshold.Body.String())
	}

	retiredRejected := performWAFJSONRequest(router, http.MethodPost, "/attack-groups", AttackGroupInput{
		Name:   "Legacy Rejected",
		Levels: map[string]string{"asp_injection": "balanced"},
	})
	require.Equal(t, http.StatusBadRequest, retiredRejected.Code, retiredRejected.Body.String())

	missingUpdate := performWAFJSONRequest(router, http.MethodPost, "/attack-groups/9999/update", AttackGroupInput{
		Name:   "Missing",
		Levels: map[string]string{"sql_injection": "balanced"},
	})
	require.Equal(t, http.StatusNotFound, missingUpdate.Code, missingUpdate.Body.String())

	rule, err := CreateRule(ctx, CreateRuleInput{Name: "attach-attack-group"})
	require.NoError(t, err)
	graph, err := singleBranchRuleGraph("sec", RuleNodeSecurityCheck, SecurityCheckConfig{AttackGroupID: &groupID})
	require.NoError(t, err)
	_, err = SaveRuleGraph(ctx, rule.ID, SaveRuleGraphInput{Revision: rule.Revision, Graph: graph})
	require.NoError(t, err)

	deleteErr := DeleteAttackGroup(ctx, groupID)
	require.ErrorIs(t, deleteErr, cpsecurity.ErrAttackGroupReferenced)

	// Ensure handler error mapper classifies ErrAttackGroupReferenced as 409 Conflict.
	conflictRouter := gin.New()
	conflictRouter.Use(response.ErrorHandlerMiddleware())
	conflictRouter.POST("/attack-groups/:id/delete", func(c *gin.Context) {
		_ = handleAttackGroupError(c, DeleteAttackGroup(c.Request.Context(), groupID))
	})
	conflictRec := performWAFJSONRequest(conflictRouter, http.MethodPost, fmt.Sprintf("/attack-groups/%d/delete", groupID), nil)
	assert.Equal(t, http.StatusConflict, conflictRec.Code, conflictRec.Body.String())
}

func TestIPGroupErrorBoundariesConflictAndDBSanitization(t *testing.T) {
	cleanup := setupWAFTestDB(t)
	defer cleanup()
	router := newWAFTestRouter()
	ctx := context.Background()

	missingGet := performWAFJSONRequest(router, http.MethodGet, "/ip-groups/9999", nil)
	assert.Equal(t, http.StatusNotFound, missingGet.Code, missingGet.Body.String())

	missingSync := performWAFJSONRequest(router, http.MethodPost, "/ip-groups/9999/sync", nil)
	assert.Equal(t, http.StatusNotFound, missingSync.Code, missingSync.Body.String())

	group, err := CreateIPGroup(ctx, IPGroupInput{
		Name:    "blocked-cidrs",
		Type:    wafIPGroupTypeManual,
		Enabled: true,
		IPList:  []string{"203.0.113.10"},
	})
	require.NoError(t, err)

	rule, err := CreateRule(ctx, CreateRuleInput{Name: "ip-match-rule"})
	require.NoError(t, err)
	graph, err := singleBranchRuleGraph("ip", RuleNodeIPMatch, IPMatchConfig{IPGroupIDs: []uint{group.ID}})
	require.NoError(t, err)
	_, err = SaveRuleGraph(ctx, rule.ID, SaveRuleGraphInput{Revision: rule.Revision, Graph: graph})
	require.NoError(t, err)

	delConflict := performWAFJSONRequest(router, http.MethodPost, fmt.Sprintf("/ip-groups/%d/delete", group.ID), nil)
	assert.Equal(t, http.StatusConflict, delConflict.Code, delConflict.Body.String())

	// Corrupt ExtIPs must surface an explicit error instead of silently returning empty synced IPs.
	require.NoError(t, db.DB(ctx).Model(&fixtures.OpenFlareWAFIPGroup{}).
		Where("id = ?", group.ID).
		Update("ext_ips", "{corrupt-json").Error)
	_, err = GetIPGroup(ctx, group.ID)
	require.Error(t, err)

	// Closed/unavailable DB must return safe 500 responses without exposing internal DB details.
	db.SetDB(nil)
	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/attack-groups"},
		{method: http.MethodGet, path: "/request-whitelist"},
		{method: http.MethodGet, path: "/ip-groups"},
		{method: http.MethodGet, path: "/sites/1/rule-groups"},
	} {
		rec := performWAFJSONRequest(router, tc.method, tc.path, nil)
		assert.Equal(t, http.StatusInternalServerError, rec.Code, tc.path)
		assert.Contains(t, rec.Body.String(), "WAF operation failed")
		assert.NotContains(t, rec.Body.String(), "database")
	}
}

func TestSyncDueWAFIPGroupsContinuesPastFailureAndReportsError(t *testing.T) {
	cleanup := setupWAFTestDB(t)
	defer cleanup()
	ctx := context.Background()

	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failingSrv.Close()

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "198.51.100.7")
	}))
	defer healthySrv.Close()
	priorClient := ipGroupSubscriptionClient
	ipGroupSubscriptionClient = healthySrv.Client()
	t.Cleanup(func() { ipGroupSubscriptionClient = priorClient })

	past := time.Now().UTC().Add(-time.Minute)
	failGroup := &cpsecurity.WAFIPGroup{
		Name: "failing-due-sub", Type: wafIPGroupTypeSubscription, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]",
		SubscriptionURL: failingSrv.URL, SubscriptionFormat: wafIPGroupSubscriptionFormatText,
		SyncIntervalMinutes: 60, NextSyncAt: &past,
	}
	okGroup := &cpsecurity.WAFIPGroup{
		Name: "healthy-due-sub", Type: wafIPGroupTypeSubscription, Enabled: true,
		IPList: "[]", AutoConfig: "{}", ExtIPs: "[]",
		SubscriptionURL: healthySrv.URL, SubscriptionFormat: wafIPGroupSubscriptionFormatText,
		SyncIntervalMinutes: 60, NextSyncAt: &past,
	}
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, failGroup))
	require.NoError(t, cpsecurity.CreateWAFIPGroup(ctx, okGroup))

	err := SyncDueWAFIPGroups(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failing-due-sub")

	okView, getErr := GetIPGroup(ctx, okGroup.ID)
	require.NoError(t, getErr)
	assert.Equal(t, "success", okView.LastSyncStatus)
	assert.Equal(t, []string{"198.51.100.7"}, okView.IPList)

	failView, getErr := GetIPGroup(ctx, failGroup.ID)
	require.NoError(t, getErr)
	assert.Equal(t, "failed", failView.LastSyncStatus)

	_, nilErr := syncOpenFlareWAFIPGroup(ctx, nil, time.Now().UTC())
	assert.True(t, errors.Is(nilErr, gorm.ErrRecordNotFound))
}
