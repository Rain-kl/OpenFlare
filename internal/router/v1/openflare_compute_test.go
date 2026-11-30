// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rain-kl/Wavelet/internal/apps/openflare/agent"
	"github.com/Rain-kl/Wavelet/internal/apps/upload"
	"github.com/Rain-kl/Wavelet/internal/infra/objectstore"
	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/computepackage"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/stretchr/testify/require"
)

func TestComputeReleaseAPI(t *testing.T) {
	router, conn, cleanup := setupAdminMiddlewareTest(t)
	t.Cleanup(cleanup)
	require.NoError(t, conn.AutoMigrate(&model.SystemConfig{}, &model.TaskExecution{}, &model.Upload{}, &model.UploadStat{},
		&model.OpenFlareNode{}, &model.ComputeProject{}, &model.ComputeDeployment{}, &model.ComputePreparation{}))
	storage := objectstore.DefaultConfig()
	storage.Local.Root = t.TempDir()
	configJSON, err := json.Marshal(storage)
	require.NoError(t, err)
	require.NoError(t, conn.Create(&model.SystemConfig{Key: model.ConfigKeyStorageConfig, Value: string(configJSON), Type: "system"}).Error)
	objectstore.ResetCache()
	t.Cleanup(objectstore.ResetCache)
	t.Cleanup(repository.ResetSystemConfigRAMCacheForTest)
	registerOpenFlareComputeRoutes(router.Group("/d"))
	registerOpenFlareAgentRoutes(router.Group(""))
	token := seedAccessToken(t, conn, seedUser(t, conn, "compute-admin", true), true)
	executor := computeTestNode(t, "executor")
	other := computeTestNode(t, "unassigned")
	for _, node := range []model.OpenFlareNode{executor, other} {
		require.NoError(t, conn.Create(&node).Error)
		if node.NodeID == executor.NodeID {
			executor = node
		} else {
			other = node
		}
		t.Cleanup(func() { agent.InvalidateNodeAccessTokenCache(node.NodeID) })
	}
	admin := computeTestClient{t: t, router: router, header: "X-Access-Token", token: token}
	node := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: executor.AccessToken}
	outsider := computeTestClient{t: t, router: router, header: "X-Agent-Token", token: other.AccessToken}
	var project model.ComputeProject
	admin.send(http.MethodPost, "/d/compute", "application/json", bytes.NewBufferString(`{"name":"function"}`), http.StatusOK).decode(&project)
	require.NotZero(t, project.ID)
	basePath := fmt.Sprintf("/d/compute/%d", project.ID)

	var archive bytes.Buffer
	_, err = computepackage.Build(&archive, bytes.NewBufferString("\x00asm\x0d\x00\x01\x00"))
	require.NoError(t, err)
	admin.upload(basePath, executor.ID, []byte("invalid"), http.StatusBadRequest)
	var first, second model.ComputeDeployment
	admin.upload(basePath, executor.ID, archive.Bytes(), http.StatusOK).decode(&first)
	admin.upload(basePath, executor.ID, archive.Bytes(), http.StatusOK).decode(&second)
	var history []model.ComputeDeploymentView
	admin.send(http.MethodGet, basePath+"/deployments", "", nil, http.StatusOK).decode(&history)
	require.Len(t, history, 2)
	require.Equal(t, second.ID, history[0].ID)
	require.Nil(t, history[0].ReadyUntil)
	var stored model.Upload
	require.NoError(t, conn.Where("type = ?", upload.ReservedComputeDeploymentType).First(&stored).Error)
	_, err = upload.Remove(t.Context(), stored.ID)
	require.ErrorIs(t, err, upload.ErrReservedUploadType)

	firstPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, first.ID)
	secondPath := fmt.Sprintf("/agent/compute/projects/%d/deployments/%d", project.ID, second.ID)
	admin.release(basePath, "prepare", first.ID, 0, http.StatusOK).decode(&project)
	require.EqualValues(t, 1, project.IntentRevision)
	node.expectAssignments(executor, first.ID)
	outsider.expectAssignments(other)
	outsider.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)
	node.send(http.MethodGet, firstPath+"/package?revision=2", "", nil, http.StatusNotFound)
	packageResponse := node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusOK)
	require.Equal(t, archive.Bytes(), packageResponse.rec.Body.Bytes())
	require.Equal(t, "private, no-store", packageResponse.rec.Header().Get("Cache-Control"))
	// Another controller may still have a positive agent token cache entry after a capability change.
	require.NoError(t, conn.Model(&executor).UpdateColumn("capabilities_json", "[]").Error)
	node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusForbidden)
	require.NoError(t, conn.Model(&executor).UpdateColumn("capabilities_json", fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)).Error)
	admin.release(basePath, "activate", first.ID, 1, http.StatusConflict)
	node.post(firstPath+"/claim", `{"revision":1,"previous_attempt":0}`, http.StatusOK)
	node.post(firstPath+"/claim", `{"revision":1,"previous_attempt":1}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":1,"sequence":1,"ready":true}`, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":2,"ready":false}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":1,"ready":true}`, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":3,"ready":true}`, http.StatusOK)

	admin.release(basePath, "prepare", second.ID, 1, http.StatusOK)
	admin.release(basePath, "activate", first.ID, 1, http.StatusConflict)
	node.post(firstPath+"/readiness", `{"revision":1,"attempt":2,"sequence":4,"ready":true}`, http.StatusNotFound)
	node.send(http.MethodGet, firstPath+"/package?revision=1", "", nil, http.StatusNotFound)
	node.post(secondPath+"/claim", `{"revision":2,"previous_attempt":0}`, http.StatusOK)
	node.post(secondPath+"/readiness", `{"revision":2,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	require.NoError(t, conn.Model(&model.ComputePreparation{}).Where("deployment_id = ?", second.ID).Update("ready_until", time.Now().Add(-time.Second)).Error)
	admin.release(basePath, "activate", second.ID, 2, http.StatusConflict)
	node.post(secondPath+"/readiness", `{"revision":2,"attempt":1,"sequence":2,"ready":true}`, http.StatusOK)
	admin.release(basePath, "activate", second.ID, 2, http.StatusOK).decode(&project)
	require.Equal(t, second.ID, *project.ActiveDeploymentID)
	require.EqualValues(t, 1, project.ReleaseSequence)

	admin.release(basePath, "prepare", first.ID, project.IntentRevision, http.StatusOK).decode(&project)
	require.EqualValues(t, 4, project.IntentRevision)
	node.expectAssignments(executor, first.ID, second.ID)
	admin.release(basePath, "activate", first.ID, 4, http.StatusConflict)
	node.post(firstPath+"/claim", `{"revision":4,"previous_attempt":0}`, http.StatusOK)
	node.post(firstPath+"/readiness", `{"revision":4,"attempt":1,"sequence":1,"ready":true}`, http.StatusOK)
	admin.release(basePath, "activate", first.ID, 4, http.StatusOK).decode(&project)
	require.Equal(t, first.ID, *project.ActiveDeploymentID)
	require.EqualValues(t, 2, project.ReleaseSequence)
	admin.release(basePath, "revoke", 0, project.IntentRevision, http.StatusOK).decode(&project)
	require.Nil(t, project.ActiveDeploymentID)
	require.Nil(t, project.PendingDeploymentID)
	node.expectAssignments(executor)
	node.send(http.MethodGet, firstPath+"/package?revision=4", "", nil, http.StatusNotFound)
}

func computeTestNode(t *testing.T, name string) model.OpenFlareNode {
	t.Helper()
	token, err := model.GenerateTokenString()
	require.NoError(t, err)
	return model.OpenFlareNode{NodeID: name, Name: name, AccessToken: token, NodeType: "edge_node", Engine: "pingora",
		CapabilitiesJSON: fmt.Sprintf("[%q]", protocol.ComputeExecutorCapability)}
}

type computeTestClient struct {
	t             *testing.T
	router        http.Handler
	header, token string
}

type computeTestResponse struct {
	t   *testing.T
	rec *httptest.ResponseRecorder
}

func (client computeTestClient) send(method, path, contentType string, body io.Reader, status int) computeTestResponse {
	client.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set(client.header, client.token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	client.router.ServeHTTP(rec, req)
	require.Equal(client.t, status, rec.Code, "%s %s: %s", method, path, rec.Body)
	return computeTestResponse{t: client.t, rec: rec}
}

func (result computeTestResponse) decode(dest any) {
	result.t.Helper()
	var envelope struct{ Data json.RawMessage }
	require.NoError(result.t, json.Unmarshal(result.rec.Body.Bytes(), &envelope))
	require.NoError(result.t, json.Unmarshal(envelope.Data, dest))
}

func (client computeTestClient) post(path, body string, status int) computeTestResponse {
	client.t.Helper()
	return client.send(http.MethodPost, path, "application/json", bytes.NewBufferString(body), status)
}

func (client computeTestClient) release(basePath, operation string, id uint, revision uint64, status int) computeTestResponse {
	client.t.Helper()
	return client.post(basePath+"/"+operation, fmt.Sprintf(`{"deployment_id":%d,"intent_revision":%d}`, id, revision), status)
}

func (client computeTestClient) upload(basePath string, executorID uint, content []byte, status int) computeTestResponse {
	client.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(client.t, form.WriteField("executor_node_id", fmt.Sprint(executorID)))
	file, err := form.CreateFormFile("file", "function.zip")
	require.NoError(client.t, err)
	_, err = file.Write(content)
	require.NoError(client.t, err)
	require.NoError(client.t, form.Close())
	return client.send(http.MethodPost, basePath+"/deployments", form.FormDataContentType(), &body, status)
}

func (client computeTestClient) expectAssignments(node model.OpenFlareNode, ids ...uint) {
	client.t.Helper()
	assignments, err := repository.ListComputeAssignments(client.t.Context(), &node)
	require.NoError(client.t, err)
	actual := make([]uint, 0, len(assignments))
	for _, assignment := range assignments {
		actual = append(actual, assignment.ID)
	}
	require.ElementsMatch(client.t, ids, actual)
	data, err := json.Marshal(assignments)
	require.NoError(client.t, err)
	digest := sha256.Sum256(data)
	path := fmt.Sprintf("/agent/config/pull?key=compute.v1&sha256=%x", digest)
	result := client.send(http.MethodGet, path, "", nil, http.StatusOK)
	require.Equal(client.t, data, result.rec.Body.Bytes())
}
