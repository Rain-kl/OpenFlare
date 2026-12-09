// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	requestIDHeader  = "X-OpenFlare-Request-Id"
	errorCodeHeader  = "X-OpenFlare-Error-Code"
	maxOperationBody = 128 << 10
)

type callKey struct{}

// OperationResponse is the REST response envelope documented in Swagger.
type OperationResponse = response.Any

func authorizeTransport(c *gin.Context, site instance, isMCP bool) (identity, *operationError) {
	resource := site.apiResource()
	if isMCP {
		resource = site.mcpResource()
	}
	actor, err := authenticate(c.Request, site, resource)
	if err == nil {
		return actor, nil
	}
	if !isInvalidCredential(err) {
		return identity{}, operationFailed(c.Request.Context(), "authenticate", err)
	}
	metadataURL := site.origin + metadataPath + strings.TrimPrefix(resource, site.origin)
	c.Header("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q, scope=%q`, metadataURL, strings.Join(availableScopes(), " ")))
	return identity{}, &operationError{http.StatusUnauthorized, "UNAUTHORIZED", "Sign in using an automation client for this instance."}
}

// RegisterAPI mounts the authenticated automation catalog and REST operations.
func RegisterAPI(group *gin.RouterGroup) {
	operations := bindings()
	group.Use(requireAPIAuthorization)
	group.GET("/operations", listOperations(operations))
	for _, operation := range operations {
		if !operation.SupportsCLI() {
			continue
		}
		path := routeParameters.ReplaceAllString(operation.Path, ":${1}")
		group.Handle(operation.Method, path, serveOperation(operation))
	}
}

var routeParameters = regexp.MustCompile(`\{([^{}]+)\}`)

func requireAPIAuthorization(c *gin.Context) {
	id := requestID()
	c.Header(requestIDHeader, id)
	c.Header("Cache-Control", "no-store")
	site, err := loadInstance(c.Request.Context())
	if errors.Is(err, errDisabled) {
		apiError(c, &operationError{http.StatusNotFound, "AUTOMATION_DISABLED", "Automation is disabled on this instance."})
		return
	}
	if err != nil {
		apiError(c, operationFailed(c.Request.Context(), "load configuration", err))
		return
	}
	actor, failure := authorizeTransport(c, site, false)
	call := operationCall{actor: actor, site: site, transport: transportCLI, clientIP: c.RemoteIP(), requestID: id}
	if failure != nil {
		entry := call.auditEntry()
		entry.Method, entry.Path = c.Request.Method, c.FullPath()
		finishAudit(c.Request.Context(), entry, false, failure)
		apiError(c, failure)
		return
	}
	c.Header(automationcontract.InstanceHeader, actor.instanceID)
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), callKey{}, call))
	c.Next()
}

// @Summary List authorized automation operations
// @Description Return the connected instance ID and the published contracts available to the current credential.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} response.Any{data=Catalog}
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/automation/operations [get]
func listOperations(operations []binding) gin.HandlerFunc {
	return func(c *gin.Context) {
		call, _ := c.Request.Context().Value(callKey{}).(operationCall)
		result := Catalog{InstanceID: call.actor.instanceID, Operations: make([]automationcontract.Operation, 0)}
		for _, operation := range operations {
			if operation.SupportsCLI() && operation.permitted(call.actor) {
				result.Operations = append(result.Operations, operation.Operation)
			}
		}
		c.JSON(http.StatusOK, response.OK(result))
	}
}

func serveOperation(operation binding) gin.HandlerFunc {
	return func(c *gin.Context) {
		call, _ := c.Request.Context().Value(callKey{}).(operationCall)
		call.operation = operation
		var key string
		var failure *operationError
		if operation.Effect == automationcontract.EffectWrite {
			key, failure = requestKey(c.Request.Header.Values(automationcontract.IdempotencyKeyHeader))
			revision := operation.Revision()
			if key != "" {
				revision = automationcontract.IdempotentRevision(revision)
			}
			if failure == nil && (c.GetHeader(automationcontract.InstanceHeader) != call.actor.instanceID || c.GetHeader(automationcontract.ContractHeader) != revision) {
				failure = &operationError{http.StatusConflict, "CONTRACT_MISMATCH", "Refresh the operation contract and verify the target instance before writing."}
			}
		}
		var input map[string]string
		if failure == nil {
			var err error
			input, err = readAPIInput(c, operation.Operation)
			if err != nil {
				failure = invalidArguments(err)
			}
		}
		result, replayed, failure := call.execute(c.Request.Context(), input, key, failure)
		if failure != nil {
			if failure.Code == automationcontract.IdempotencyInProgress {
				c.Header("Retry-After", "1")
			}
			apiError(c, failure)
			return
		}
		if replayed {
			c.Header(automationcontract.IdempotentReplayHeader, "true")
		}
		c.JSON(http.StatusOK, response.OK(result))
	}
}

func readAPIInput(c *gin.Context, operation automationcontract.Operation) (map[string]string, error) {
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || duplicateValues(values) {
		return nil, errors.New("invalid or duplicate query argument")
	}
	input := make(map[string]string, len(values)+len(c.Params))
	queryFields := make(map[string]bool)
	body := automationcontract.Operation{}
	for _, param := range operation.Parameters {
		switch param.In {
		case "query":
			queryFields[param.Name] = true
		case automationcontract.LocationBody:
			body.Parameters = append(body.Parameters, param)
		}
	}
	for key, items := range values {
		if !queryFields[key] {
			return nil, fmt.Errorf("unknown query argument %q", key)
		}
		input[key] = items[0]
	}
	for _, param := range c.Params {
		input[param.Key] = param.Value
	}
	if len(body.Parameters) == 0 {
		if c.Request.ContentLength != 0 {
			return nil, errors.New("this operation does not accept a body")
		}
		return input, nil
	}
	media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, errors.New("Content-Type must be application/json")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxOperationBody))
	if err != nil || len(raw) == 0 {
		return nil, errors.New("a JSON body of at most 128 KiB is required")
	}
	fields, err := body.JSONInput(raw)
	if err != nil {
		return nil, err
	}
	for key, value := range fields {
		input[key] = value
	}
	return input, nil
}

func apiError(c *gin.Context, failure *operationError) {
	c.Header(errorCodeHeader, failure.Code)
	response.AbortWithError(c, failure.Status, failure.Message)
}

// MCPHandler serves Streamable HTTP and advertises only the granted operations.
func MCPHandler() gin.HandlerFunc {
	operations := bindings()
	transport := mcp.NewStreamableHTTPHandler(func(request *http.Request) *mcp.Server {
		call, _ := request.Context().Value(callKey{}).(operationCall)
		return mcpServer(call, operations, request.Header.Values(automationcontract.IdempotencyKeyHeader))
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxOperationBody,
		DisableLocalhostProtection: true,
	})
	return withInstance(func(c *gin.Context, site instance) {
		origin := c.GetHeader("Origin")
		if !site.matchesMCPHost(c.Request) || origin != "" && origin != site.origin {
			c.Status(http.StatusForbidden)
			return
		}
		actor, failure := authorizeTransport(c, site, true)
		call := operationCall{actor: actor, site: site, transport: transportMCP, clientIP: c.RemoteIP()}
		if failure != nil {
			call.requestID = requestID()
			c.Header(requestIDHeader, call.requestID)
			finishAudit(c.Request.Context(), call.auditEntry(), false, failure)
			c.Status(failure.Status)
			return
		}
		request := c.Request.WithContext(context.WithValue(c.Request.Context(), callKey{}, call))
		transport.ServeHTTP(c.Writer, request)
	})
}

func (site instance) matchesMCPHost(request *http.Request) bool {
	scheme, _, _ := strings.Cut(site.origin, "://")
	origin, err := automationcontract.HTTPOrigin(scheme + "://" + request.Host)
	if err == nil && origin == site.origin {
		return true
	}

	// The local Next.js proxy changes Host and supplies X-Forwarded-Host.
	// Accept this only when the public address, upstream and direct peer are loopback.
	peer, _, err := net.SplitHostPort(request.RemoteAddr)
	if scheme != schemeHTTP || err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	forwarded, err := automationcontract.HTTPOrigin(schemeHTTP + "://" + request.Header.Get("X-Forwarded-Host"))
	return err == nil && forwarded == site.origin && loopbackOrigin(origin) && loopbackOrigin(forwarded)
}

func loopbackOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Hostname() == "localhost" || net.ParseIP(parsed.Hostname()).IsLoopback())
}

func mcpServer(call operationCall, operations []binding, keys []string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "OpenFlare", Version: buildinfo.Version}, nil)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if _, toolCall := req.(*mcp.CallToolRequest); toolCall && err != nil {
				// The SDK can reject a tool call before any operation handler runs.
				attempt := call
				attempt.requestID = requestID()
				failure := &operationError{http.StatusBadRequest, "MCP_TOOL_ERROR", ""}
				finishAudit(ctx, attempt.auditEntry(), false, failure)
			}
			return result, err
		}
	})
	for _, operation := range operations {
		if !operation.SupportsMCP() || !operation.permitted(call.actor) {
			continue
		}
		readOnly := operation.Effect == automationcontract.EffectRead
		destructive := !readOnly
		server.AddTool(&mcp.Tool{
			Name: operation.ID, Description: operation.Description,
			InputSchema: operation.InputSchema(),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive, IdempotentHint: readOnly},
		}, mcpOperation(operation, call, keys))
	}
	return server
}

func mcpOperation(operation binding, base operationCall, keys []string) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		call := base
		call.operation = operation
		call.requestID = requestID()
		var key string
		var failure *operationError
		if operation.Effect == automationcontract.EffectWrite {
			key, failure = requestKey(keys)
		}
		input, err := operation.JSONInput(request.Params.Arguments)
		if failure == nil && err != nil {
			failure = invalidArguments(err)
		}
		result, replayed, failure := call.execute(ctx, input, key, failure)
		if failure != nil {
			return mcpOperationError(ctx, call.requestID, failure), nil
		}
		outputTruncated := limitMCPExecOutput(result)
		encoded, err := json.Marshal(result)
		if err != nil {
			return mcpOperationError(ctx, call.requestID, operationFailed(ctx, operation.ID, err)), nil
		}
		meta := mcp.Meta{"net.arctel.openflare/request-id": call.requestID}
		if replayed {
			meta["net.arctel.openflare/idempotent-replayed"] = true
		}
		if outputTruncated {
			meta["net.arctel.openflare/output-truncated"] = true
		}
		return &mcp.CallToolResult{
			Meta: meta, Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}, StructuredContent: result,
		}, nil
	}
}

func mcpOperationError(ctx context.Context, id string, failure *operationError) *mcp.CallToolResult {
	encoded, err := json.Marshal(struct {
		*operationError
		RequestID string `json:"request_id"`
	}{failure, id})
	if err != nil {
		logger.ErrorF(ctx, "Automation request_id=%s error response: %v", id, err)
	}
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}}
}
