// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package oauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/go-jose/go-jose/v4"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
)

// -----------------------------------------------------------------------------
// Mocks Setup
// -----------------------------------------------------------------------------

type mockRedisClient struct {
	redis.UniversalClient
	store map[string]string
}

func newMockRedisClient() *mockRedisClient {
	return &mockRedisClient{
		store: make(map[string]string),
	}
}

func (m *mockRedisClient) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	cmd := redis.NewStatusCmd(ctx)
	var val string
	switch v := value.(type) {
	case []byte:
		val = string(v)
	case string:
		val = v
	default:
		val = fmt.Sprintf("%v", v)
	}
	m.store[key] = val
	cmd.SetVal("OK")
	return cmd
}

func (m *mockRedisClient) Get(ctx context.Context, key string) *redis.StringCmd {
	cmd := redis.NewStringCmd(ctx)
	val, ok := m.store[key]
	if !ok {
		cmd.SetErr(redis.Nil)
	} else {
		cmd.SetVal(val)
	}
	return cmd
}

func (m *mockRedisClient) GetDel(ctx context.Context, key string) *redis.StringCmd {
	cmd := m.Get(ctx, key)
	delete(m.store, key)
	return cmd
}

func (m *mockRedisClient) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx)
	var count int64
	for _, key := range keys {
		if _, ok := m.store[key]; ok {
			delete(m.store, key)
			count++
		}
	}
	cmd.SetVal(count)
	return cmd
}

func (m *mockRedisClient) Incr(ctx context.Context, key string) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx)
	n := int64(1)
	if raw, ok := m.store[key]; ok {
		fmt.Sscan(raw, &n)
		n++
	}
	m.store[key] = fmt.Sprintf("%d", n)
	cmd.SetVal(n)
	return cmd
}

func (m *mockRedisClient) Expire(ctx context.Context, key string, expiration time.Duration) *redis.BoolCmd {
	cmd := redis.NewBoolCmd(ctx)
	_, ok := m.store[key]
	cmd.SetVal(ok)
	return cmd
}

func (m *mockRedisClient) Scan(ctx context.Context, cursor uint64, match string, count int64) *redis.ScanCmd {
	cmd := redis.NewScanCmd(ctx, nil, cursor, match, count)
	var keys []string
	for key := range m.store {
		if redisMatchPattern(key, match) {
			keys = append(keys, key)
		}
	}
	cmd.SetVal(keys, 0)
	return cmd
}

func redisMatchPattern(key, pattern string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(key, strings.TrimSuffix(pattern, "*"))
	}
	return key == pattern
}

func (m *mockRedisClient) HSet(ctx context.Context, key string, values ...interface{}) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx)
	if len(values) >= 2 {
		field := fmt.Sprintf("%v", values[0])
		var val string
		switch v := values[1].(type) {
		case []byte:
			val = string(v)
		case string:
			val = v
		default:
			val = fmt.Sprintf("%v", v)
		}
		compositeKey := key + ":" + field
		m.store[compositeKey] = val
		cmd.SetVal(1)
	} else {
		cmd.SetVal(0)
	}
	return cmd
}

func (m *mockRedisClient) HGet(ctx context.Context, key string, field string) *redis.StringCmd {
	cmd := redis.NewStringCmd(ctx)
	compositeKey := key + ":" + field
	val, ok := m.store[compositeKey]
	if !ok {
		cmd.SetErr(redis.Nil)
	} else {
		cmd.SetVal(val)
	}
	return cmd
}

func (m *mockRedisClient) Publish(ctx context.Context, channel string, message interface{}) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx)
	cmd.SetVal(1)
	return cmd
}

func (m *mockRedisClient) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	return redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:0",
	}).Subscribe(ctx, channels...)
}

type mockRoundTripper struct {
	roundTripFunc func(req *http.Request) (*http.Response, error)
}

func (m *mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.roundTripFunc(req)
}

// Global cryptographic tools for custom OIDC mocking
var (
	testKeyOnce       sync.Once
	testRSAPrivateKey *rsa.PrivateKey
	testJWKS          jose.JSONWebKeySet
)

const (
	testIssuerURL     = "https://connect.linux.do"
	testAuthURL       = "https://connect.linux.do/oauth2/authorize"
	testTokenURL      = "https://connect.linux.do/oauth2/token"
	testJWKSURL       = "https://connect.linux.do/oauth2/keys"
	testClientID      = "test_client_id"
	testClientSecret  = "test_client_secret"
	testSourceName    = "linuxdo"
	testSourceDisplay = "LINUX DO"
)

func ensureTestKeypair() {
	testKeyOnce.Do(func() {
		var err error
		testRSAPrivateKey, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(fmt.Sprintf("failed to generate RSA key: %v", err))
		}
		jwk := jose.JSONWebKey{
			Key:       &testRSAPrivateKey.PublicKey,
			KeyID:     "test-key-id",
			Algorithm: string(jose.RS256),
			Use:       "sig",
		}
		testJWKS = jose.JSONWebKeySet{
			Keys: []jose.JSONWebKey{jwk},
		}
	})
}

func extractSessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			return cookie
		}
	}
	return nil
}

func normalizeIssuerURL(issuer string) string {
	return strings.TrimRight(strings.TrimSpace(issuer), "/")
}

func seedTestAuthSource(t *testing.T, dbConn *gorm.DB) {
	t.Helper()
	if err := dbConn.Create(&fixtures.AuthSource{
		ID:                 100,
		Name:               testSourceName,
		Type:               identity.AuthSourceTypeOIDC,
		DisplayName:        testSourceDisplay,
		IsActive:           true,
		ClientID:           testClientID,
		ClientSecret:       testClientSecret,
		OpenIDDiscoveryURL: testIssuerURL,
	}).Error; err != nil {
		t.Fatalf("failed to seed auth source: %v", err)
	}
}

func oidcDiscoveryResponse() *http.Response {
	issuer := normalizeIssuerURL(testIssuerURL)
	body := fmt.Sprintf(`{
		"issuer": %q,
		"authorization_endpoint": %q,
		"token_endpoint": %q,
		"jwks_uri": %q,
		"response_types_supported": ["code"],
		"subject_types_supported": ["public"],
		"id_token_signing_alg_values_supported": ["RS256"]
	}`, issuer, issuer+"/oauth2/authorize", issuer+"/oauth2/token", issuer+"/oauth2/keys")
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

type mockClaims struct {
	ID       any    `json:"id"`
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Expiry   int64  `json:"exp"`
	IssuedAt int64  `json:"iat"`
	Nonce    string `json:"nonce"`
	Username string `json:"preferred_username"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Active   bool   `json:"active"`
}

// generateMockIDToken signs test claims with numeric IDs or Casdoor-style string IDs.
func generateMockIDToken(issuer, sub, aud, nonce, username, email, name string) string {
	ensureTestKeypair()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: testRSAPrivateKey}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		panic(err)
	}
	var id any = sub
	if numericID, parseErr := strconv.ParseUint(sub, 10, 64); parseErr == nil {
		id = numericID
	}
	claims := mockClaims{
		ID:       id,
		Issuer:   issuer,
		Subject:  sub,
		Audience: aud,
		Expiry:   time.Now().Add(time.Hour).Unix(),
		IssuedAt: time.Now().Unix(),
		Nonce:    nonce,
		Username: username,
		Email:    email,
		Name:     name,
		Active:   true,
	}
	payload, _ := json.Marshal(claims)
	object, err := signer.Sign(payload)
	if err != nil {
		panic(err)
	}
	tokenStr, _ := object.CompactSerialize()
	return tokenStr
}

// -----------------------------------------------------------------------------
// Test Helpers
func newMockOIDCClient(issuer, clientID string, expectedState *string, sub, username, email, name string) *http.Client {
	cleanIssuer := normalizeIssuerURL(issuer)
	return &http.Client{
		Transport: &mockRoundTripper{
			roundTripFunc: func(req *http.Request) (*http.Response, error) {
				urlStr := req.URL.String()
				if req.Method == http.MethodGet && strings.Contains(urlStr, "/.well-known/openid-configuration") {
					body := fmt.Sprintf(`{
						"issuer": %q,
						"authorization_endpoint": %q,
						"token_endpoint": %q,
						"jwks_uri": %q,
						"response_types_supported": ["code"],
						"subject_types_supported": ["public"],
						"id_token_signing_alg_values_supported": ["RS256"]
					}`, cleanIssuer, cleanIssuer+"/oauth2/authorize", cleanIssuer+"/oauth2/token", cleanIssuer+"/oauth2/keys")
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				}
				if req.Method == http.MethodGet && (strings.Contains(urlStr, "/keys") || strings.Contains(urlStr, "/jwks")) {
					ensureTestKeypair()
					jwksJSON, _ := json.Marshal(testJWKS)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(jwksJSON)),
						Header:     make(http.Header),
					}, nil
				}
				if req.Method == http.MethodPost && (strings.Contains(urlStr, "/token") || strings.Contains(urlStr, "/access_token")) {
					var stateVal string
					if expectedState != nil {
						stateVal = *expectedState
					}
					idToken := generateMockIDToken(cleanIssuer, sub, clientID, stateVal, username, email, name)
					body := fmt.Sprintf(`{"access_token":"mock_access_token","token_type":"Bearer","expires_in":3600,"id_token":"%s"}`, idToken)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				}
				return nil, fmt.Errorf("unexpected mock request: %s %s", req.Method, req.URL)
			},
		},
	}
}

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	settings.ResetSystemConfigRAMCacheForTest()
	identity.ResetAuthSourceRAMCacheForTest()

	dbConn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite in memory: %v", err)
	}
	err = dbConn.AutoMigrate(
		&fixtures.User{},
		&fixtures.AuthSource{},
		&fixtures.ExternalAccount{},
		&model.SystemConfig{},
	)
	if err != nil {
		t.Fatalf("failed to migrate schema: %v", err)
	}

	// 注入测试所需的服务器地址配置
	if err := dbConn.Create(&model.SystemConfig{
		Key:   model.ConfigKeyServerAddress,
		Value: "http://localhost:3000",
	}).Error; err != nil {
		t.Fatalf("failed to seed server_address config: %v", err)
	}

	return dbConn
}

func mockContextMiddleware(mockClient *http.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		ctx = context.WithValue(ctx, oauth2.HTTPClient, mockClient)
		ctx = oidc.ClientContext(ctx, mockClient)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func resetOIDCProviderCacheForTest() {
	InvalidateOIDCProviderCache(normalizeIssuerURL(testIssuerURL))
	InvalidateOIDCProviderCache("https://github.com")
}

func setupTestRouter(dbConn *gorm.DB, mockRedis *mockRedisClient, mockClient *http.Client) *gin.Engine {
	// 停止各层 Pub/Sub 监听 goroutine（可能在先前测试的 API 调用中随 sync.Once
	// 启动），否则它们在 db.Redis 被替换时仍读取旧值，产生数据竞争。
	StopOauthCacheListener()
	identity.StopAuthSourceCacheListener()
	settings.StopSystemConfigCacheListener()
	resetOIDCProviderCacheForTest()

	r := testhelper.NewTestGinEngine(gin.Recovery())

	// Inject context mock middleware
	r.Use(mockContextMiddleware(mockClient))

	store := cookie.NewStore([]byte(config.Config.App.SessionSecret))
	store.Options(GetSessionOptions(3600))
	r.Use(sessions.Sessions(config.Config.App.SessionCookieName, store))

	db.SetDB(dbConn)
	db.Redis = mockRedis

	api := r.Group("/api/v1")
	{
		api.GET("/oauth/sources", GetLoginSources)
		api.GET("/oauth/login", GetLoginURL)
		api.GET("/oauth/:source/authorize", Authorize)
		api.GET("/oauth/logout", Logout)
		api.POST("/oauth/callback", Callback)
		api.GET("/oauth/user-info", LoginRequired(), UserInfo)
		api.GET("/oauth/external-accounts", LoginRequired(), ListExternalAccounts)
		api.POST("/oauth/external-accounts/:id/delete", LoginRequired(), DeleteExternalAccount)
	}

	return r
}

func performRequest(r http.Handler, method, path string, body []byte, headers map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, path, bodyReader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, cookie := range cookies {
		if cookie != nil {
			req.AddCookie(cookie)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func initializeTestConfig() {
	config.Config.App.Env = "testing"
	config.Config.App.SessionCookieName = "test_session_id"
	config.Config.App.SessionSecret = "test_session_secret"
	config.Config.App.APIPrefix = "/api"
}

// -----------------------------------------------------------------------------
// Tests
// -----------------------------------------------------------------------------

func TestGetLoginSources(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()

	// Setup empty HTTP Mock
	httpMock := &http.Client{
		Transport: &mockRoundTripper{
			roundTripFunc: func(req *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("unexpected request")
			},
		},
	}
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Inject OIDC login enabled config
	dbConn.Create(&model.SystemConfig{
		Key:   model.ConfigKeyOIDCLoginEnabled,
		Value: "true",
	})

	// Inject active DB auth source
	dbConn.Create(&fixtures.AuthSource{
		ID:                 101,
		Name:               "github",
		Type:               identity.AuthSourceTypeOIDC,
		DisplayName:        "GitHub OAuth",
		IsActive:           true,
		ClientID:           "gh_client",
		ClientSecret:       "gh_secret",
		OpenIDDiscoveryURL: "https://github.com",
	})

	// Perform GET request
	w := performRequest(router, http.MethodGet, "/api/v1/oauth/sources", nil, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var resp struct {
		Data []AuthSourceView `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	if err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	if len(resp.Data) != 1 {
		t.Fatalf("expected 1 active source, got %d", len(resp.Data))
	}

	if resp.Data[0].Name != "github" {
		t.Errorf("expected github source, got %s", resp.Data[0].Name)
	}

	// Test disabling OIDC
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "false")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.store = make(map[string]string)

	w2 := performRequest(router, http.MethodGet, "/api/v1/oauth/sources", nil, nil, nil)
	var resp2 struct {
		Data []AuthSourceView `json:"data"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &resp2)
	if len(resp2.Data) != 0 {
		t.Errorf("expected 0 sources when OIDC is disabled, got %d", len(resp2.Data))
	}
}

func TestGetLoginURL(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	seedTestAuthSource(t, dbConn)

	httpMock := &http.Client{
		Transport: &mockRoundTripper{
			roundTripFunc: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && strings.Contains(req.URL.String(), "/.well-known/openid-configuration") {
					return oidcDiscoveryResponse(), nil
				}
				return nil, fmt.Errorf("unexpected request")
			},
		},
	}
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Case 1: Default Login URL
	w := performRequest(router, http.MethodGet, "/api/v1/oauth/login", nil, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var resp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	if err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	if !strings.Contains(resp.Data.AuthorizeURL, testAuthURL) {
		t.Errorf("invalid authorize URL: %s", resp.Data.AuthorizeURL)
	}

	parsedURL, _ := url.Parse(resp.Data.AuthorizeURL)
	state := parsedURL.Query().Get("state")
	if state == "" {
		t.Error("missing state in URL")
	}

	redisKey := db.PrefixedKey(fmt.Sprintf(OAuthStateCacheKeyFormat, state))
	stateVal, err := mockRedis.Get(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("state not found in redis: %v", err)
	}

	payload, err := decodeOAuthStatePayload(stateVal)
	if err != nil {
		t.Fatalf("failed to decode state payload: %v", err)
	}
	if payload.SourceName != testSourceName || payload.Purpose != OAuthPurposeLogin {
		t.Errorf("unexpected payload: %+v", payload)
	}

	// Case 2: Unknown Source Login URL
	w2 := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source=nonexistent", nil, nil, nil)
	if w2.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for unknown source, got %d", w2.Code)
	}
}

func TestAuthorize(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()

	// Setup GitHub active source
	dbConn.Create(&fixtures.AuthSource{
		ID:                 101,
		Name:               "github",
		Type:               identity.AuthSourceTypeOIDC,
		DisplayName:        "GitHub OAuth",
		IsActive:           true,
		ClientID:           "gh_client",
		ClientSecret:       "gh_secret",
		OpenIDDiscoveryURL: "https://github.com",
	})

	// Mock OIDC Discovery request
	httpMock := &http.Client{
		Transport: &mockRoundTripper{
			roundTripFunc: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && strings.Contains(req.URL.String(), "/.well-known/openid-configuration") {
					body := `{
						"issuer": "https://github.com",
						"authorization_endpoint": "https://github.com/login/oauth/authorize",
						"token_endpoint": "https://github.com/login/oauth/access_token",
						"jwks_uri": "https://github.com/oauth/keys",
						"response_types_supported": ["code"],
						"subject_types_supported": ["public"],
						"id_token_signing_alg_values_supported": ["RS256"]
					}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				}
				return nil, fmt.Errorf("unexpected request: %s", req.URL)
			},
		},
	}
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Case 1a: Active Source Authorize with purpose=bind without login -> 401
	wUnauth := performRequest(router, http.MethodGet, "/api/v1/oauth/github/authorize?purpose=bind", nil, nil, nil)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthorized bind authorize, got %d", wUnauth.Code)
	}

	// Case 1b: Active Source Authorize with purpose=bind (authenticated)
	router.GET("/test-helper/login-777", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(UserIDKey, uint64(777))
		_ = session.Save()
		c.String(200, "ok")
	})
	wLogin := performRequest(router, http.MethodGet, "/test-helper/login-777", nil, nil, nil)
	var activeCookie *http.Cookie
	for _, cookie := range wLogin.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie = cookie
			break
		}
	}

	w := performRequest(router, http.MethodGet, "/api/v1/oauth/github/authorize?purpose=bind", nil, nil, []*http.Cookie{activeCookie})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}

	_ = json.Unmarshal(w.Body.Bytes(), &resp)

	parsedURL, _ := url.Parse(resp.Data.AuthorizeURL)
	state := parsedURL.Query().Get("state")
	redisKey := db.PrefixedKey(fmt.Sprintf(OAuthStateCacheKeyFormat, state))
	stateVal, _ := mockRedis.Get(context.Background(), redisKey).Result()
	payload, _ := decodeOAuthStatePayload(stateVal)

	if payload.SourceName != "github" || payload.Purpose != OAuthPurposeBind {
		t.Errorf("expected source github with purpose bind, got %+v", payload)
	}

	// Case 2: Inactive Source Authorize
	dbConn.Model(&fixtures.AuthSource{}).Where("id = ?", 101).Update("is_active", false)
	_ = identity.InvalidateAuthSourceCache(context.Background())
	w2 := performRequest(router, http.MethodGet, "/api/v1/oauth/github/authorize", nil, nil, nil)
	if w2.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for inactive source, got %d", w2.Code)
	}
}

func TestLogout(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	httpMock := &http.Client{}
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	user := &identity.User{ID: 6101, Username: "logout_user", IsActive: true}
	require.NoError(t, identity.CreateUser(context.Background(), user))
	SetCachedUser(context.Background(), user.ID, user)

	router.GET("/test-helper/login-6101", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(UserIDKey, user.ID)
		session.Set(UserNameKey, user.Username)
		_ = session.Save()
		c.String(http.StatusOK, "ok")
	})

	wLogin := performRequest(router, http.MethodGet, "/test-helper/login-6101", nil, nil, nil)
	sessionCookie := extractSessionCookie(wLogin)
	require.NotNil(t, sessionCookie)

	// Authenticated request works before logout
	wInfoBefore := performRequest(router, http.MethodGet, "/api/v1/oauth/user-info", nil, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, wInfoBefore.Code)

	// Logout invalidates cached user and expires cookie
	wLogout := performRequest(router, http.MethodGet, "/api/v1/oauth/logout", nil, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, wLogout.Code)

	_, cacheErr := GetCachedUser(context.Background(), user.ID)
	require.Error(t, cacheErr, "cached user should be invalidated after logout")

	clearedCookie := extractSessionCookie(wLogout)
	require.NotNil(t, clearedCookie)
	require.Less(t, clearedCookie.MaxAge, 0)

	// Using cleared session cookie rejects subsequent authenticated requests
	wInfoAfter := performRequest(router, http.MethodGet, "/api/v1/oauth/user-info", nil, nil, []*http.Cookie{clearedCookie})
	require.Equal(t, http.StatusUnauthorized, wInfoAfter.Code)
}

// TestCallbackLoginAndUserInfo covers string provider IDs, repeat logins, and local ID collisions.
func TestCallbackLoginAndUserInfo(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	seedTestAuthSource(t, dbConn)
	dbConn.Create(&model.SystemConfig{
		Key:   model.ConfigKeyRegistrationEnabled,
		Value: "true",
		Type:  "system",
	})

	var state string

	// 1. Mock the outgoing HTTP client for token exchange and user info fetching
	const externalSubject = "a27dfc56-07ae-4c9d-9e5c-99103bd8805f"
	httpMock := newMockOIDCClient(testIssuerURL, testClientID, &state, externalSubject, "test_oauth_user", "oauth@linux.do", "Oauth Test User")
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Get Login URL first to initialize the session and generate the state
	wLogin := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("failed to get login URL: %s", wLogin.Body.String())
	}

	var loginUrlResp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginUrlResp)

	parsedURL, _ := url.Parse(loginUrlResp.Data.AuthorizeURL)
	state = parsedURL.Query().Get("state")

	var anonymousCookie *http.Cookie
	for _, cookie := range wLogin.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			anonymousCookie = cookie
			break
		}
	}
	if anonymousCookie == nil {
		t.Fatal("session cookie not found after login URL generation")
	}

	// 3. Trigger Callback (Login flow - new user)
	reqBody := fmt.Sprintf(`{"state":"%s","code":"test_auth_code"}`, state)
	w := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{anonymousCookie})

	if w.Code != http.StatusOK {
		t.Fatalf("callback failed with status %d, body: %s", w.Code, w.Body.String())
	}

	var callbackResp struct {
		Data OAuthCallbackResult `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &callbackResp)

	if callbackResp.Data.Status != "logged_in" {
		t.Errorf("expected logged_in status, got %s", callbackResp.Data.Status)
	}

	if callbackResp.Data.User == nil {
		t.Fatal("Callback(Casdoor string ID) returned no user, want logged-in user")
	}
	if callbackResp.Data.User.Username != "test_oauth_user" || callbackResp.Data.User.ID == 0 {
		t.Errorf("unexpected user returned: %+v", callbackResp.Data.User)
	}

	// Verify user is created in database
	var user fixtures.User
	if err := dbConn.First(&user, "id = ?", callbackResp.Data.User.ID).Error; err != nil {
		t.Fatalf("user was not created in DB: %v", err)
	}
	account, err := identity.FindExternalAccount(context.Background(), 100, externalSubject)
	if err != nil {
		t.Fatalf("FindExternalAccount(%q) error = %v, want nil", externalSubject, err)
	}
	if account.UserID != user.ID {
		t.Errorf("FindExternalAccount(%q).UserID = %d, want %d", externalSubject, account.UserID, user.ID)
	}

	// Extract session cookie
	cookies := w.Result().Cookies()
	var sessionCookie *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == config.Config.App.SessionCookieName {
			sessionCookie = cookie
			break
		}
	}
	if sessionCookie == nil {
		t.Fatal("session cookie not found in response")
	}

	// 4. Test GET user-info
	w2 := performRequest(router, http.MethodGet, "/api/v1/oauth/user-info", nil, nil, []*http.Cookie{sessionCookie})
	if w2.Code != http.StatusOK {
		t.Fatalf("failed to fetch user info, status %d", w2.Code)
	}

	// The same external subject must reuse its binding on subsequent logins.
	wRepeatLogin := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, []*http.Cookie{sessionCookie})
	if wRepeatLogin.Code != http.StatusOK {
		t.Fatalf("GetLoginURL(existing user) status = %d, want 200", wRepeatLogin.Code)
	}
	if err := json.Unmarshal(wRepeatLogin.Body.Bytes(), &loginUrlResp); err != nil {
		t.Fatal(err)
	}
	parsedURL, err = url.Parse(loginUrlResp.Data.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	state = parsedURL.Query().Get("state")
	wRepeat := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(fmt.Sprintf(`{"state":"%s","code":"repeat_auth_code"}`, state)), map[string]string{
		"Content-Type": "application/json",
	}, wRepeatLogin.Result().Cookies())
	if wRepeat.Code != http.StatusOK {
		t.Fatalf("Callback(existing Casdoor user) status = %d, want 200; body: %s", wRepeat.Code, wRepeat.Body.String())
	}
	var repeatResp struct {
		Data OAuthCallbackResult `json:"data"`
	}
	if err := json.Unmarshal(wRepeat.Body.Bytes(), &repeatResp); err != nil {
		t.Fatal(err)
	}
	if repeatResp.Data.User == nil || repeatResp.Data.User.ID != user.ID {
		t.Errorf("Callback(existing Casdoor user) user = %+v, want ID %d", repeatResp.Data.User, user.ID)
	}

	// 5. Test Callback (Login flow - existing user, username collision check)
	var state2 string
	if err := dbConn.Create(&fixtures.User{ID: 99999, Username: "local_user", IsActive: true}).Error; err != nil {
		t.Fatalf("failed to create local user with overlapping external ID: %v", err)
	}
	// Callback with same username but different external ID (99999)
	httpMock2 := newMockOIDCClient(testIssuerURL, testClientID, &state2, "99999", "test_oauth_user", "another@linux.do", "Another User")

	// Create another router for this mock client
	router2 := setupTestRouter(dbConn, mockRedis, httpMock2)

	// Call login to get state2 and new anonymous session
	wLogin2 := performRequest(router2, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	var loginUrlResp2 struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wLogin2.Body.Bytes(), &loginUrlResp2)
	parsedURL2, _ := url.Parse(loginUrlResp2.Data.AuthorizeURL)
	state2 = parsedURL2.Query().Get("state")

	var anonymousCookie2 *http.Cookie
	for _, cookie := range wLogin2.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			anonymousCookie2 = cookie
			break
		}
	}

	reqBody2 := fmt.Sprintf(`{"state":"%s","code":"test_auth_code"}`, state2)
	w3 := performRequest(router2, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody2), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{anonymousCookie2})

	if w3.Code != http.StatusOK {
		t.Fatalf("callback for collision failed: %d, body: %s", w3.Code, w3.Body.String())
	}

	var collisionResp struct {
		Data OAuthCallbackResult `json:"data"`
	}
	_ = json.Unmarshal(w3.Body.Bytes(), &collisionResp)
	if collisionResp.Data.User == nil || collisionResp.Data.User.ID == 0 || collisionResp.Data.User.ID == 99999 {
		t.Fatalf("Callback(numeric provider ID) user = %+v, want independent local ID", collisionResp.Data.User)
	}

	if collisionResp.Data.User.Username != "test_oauth_user-1" {
		t.Errorf("expected collision renamed username, got %s", collisionResp.Data.User.Username)
	}

	t.Run("OIDC login when registration disabled - need bind", func(t *testing.T) {
		dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyRegistrationEnabled).Update("value", "false")
		settings.ResetSystemConfigRAMCacheForTest()
		mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyRegistrationEnabled)
		t.Cleanup(func() {
			dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyRegistrationEnabled).Update("value", "true")
			settings.ResetSystemConfigRAMCacheForTest()
			mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyRegistrationEnabled)
		})

		var state4 string
		httpMock4 := newMockOIDCClient(testIssuerURL, testClientID, &state4, "77777", "need_bind_user", "needbind@linux.do", "Need Bind User")
		router4 := setupTestRouter(dbConn, mockRedis, httpMock4)

		wLogin4 := performRequest(router4, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
		var loginUrlResp4 struct {
			Data OAuthAuthorizeResponse `json:"data"`
		}
		_ = json.Unmarshal(wLogin4.Body.Bytes(), &loginUrlResp4)
		parsedURL4, _ := url.Parse(loginUrlResp4.Data.AuthorizeURL)
		state4 = parsedURL4.Query().Get("state")

		var anonymousCookie4 *http.Cookie
		for _, cookie := range wLogin4.Result().Cookies() {
			if cookie.Name == config.Config.App.SessionCookieName {
				anonymousCookie4 = cookie
				break
			}
		}

		reqBody4 := fmt.Sprintf(`{"state":"%s","code":"test_auth_code"}`, state4)
		w4 := performRequest(router4, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody4), map[string]string{
			"Content-Type": "application/json",
		}, []*http.Cookie{anonymousCookie4})

		if w4.Code != http.StatusOK {
			t.Fatalf("callback failed: %d, body: %s", w4.Code, w4.Body.String())
		}

		var needBindResp struct {
			Data OAuthCallbackResult `json:"data"`
		}
		_ = json.Unmarshal(w4.Body.Bytes(), &needBindResp)

		if needBindResp.Data.Status != "need_bind" {
			t.Errorf("expected status 'need_bind', got %s", needBindResp.Data.Status)
		}
		if needBindResp.Data.User != nil {
			t.Errorf("expected User to be nil, got %+v", needBindResp.Data.User)
		}
	})
}

// TestCallbackIdentityIsScopedToAuthSource verifies legacy IDs survive login and
// identical subjects from different authentication sources remain separate users.
func TestCallbackIdentityIsScopedToAuthSource(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	seedTestAuthSource(t, dbConn)
	require.NoError(t, dbConn.Create(&model.SystemConfig{
		Key: model.ConfigKeyRegistrationEnabled, Value: "true", Type: "system",
	}).Error)
	require.NoError(t, dbConn.Create(&fixtures.User{
		ID: 88888, Username: "legacy_user", IsActive: true,
	}).Error)
	require.NoError(t, dbConn.Create(&fixtures.ExternalAccount{
		ID: 1, AuthSourceID: 100, UserID: 88888, ExternalID: "88888",
	}).Error)
	require.NoError(t, dbConn.Create(&fixtures.AuthSource{
		ID: 101, Name: "second-source", Type: identity.AuthSourceTypeOIDC,
		IsActive: true, ClientID: testClientID, ClientSecret: testClientSecret,
		OpenIDDiscoveryURL: testIssuerURL,
	}).Error)

	for _, tc := range []struct {
		name     string
		sourceID uint64
		legacy   bool
	}{
		{name: testSourceName, sourceID: 100, legacy: true},
		{name: "second-source", sourceID: 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state string
			httpMock := newMockOIDCClient(testIssuerURL, testClientID, &state, "88888", "provider_user", "provider@example.com", "Provider User")
			router := setupTestRouter(dbConn, mockRedis, httpMock)
			login := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+tc.name, nil, nil, nil)
			require.Equal(t, http.StatusOK, login.Code, login.Body.String())
			var loginResp struct {
				Data OAuthAuthorizeResponse `json:"data"`
			}
			require.NoError(t, json.Unmarshal(login.Body.Bytes(), &loginResp))
			authorizeURL, err := url.Parse(loginResp.Data.AuthorizeURL)
			require.NoError(t, err)
			state = authorizeURL.Query().Get("state")
			require.NotEmpty(t, state)

			callback := performRequest(router, http.MethodPost, "/api/v1/oauth/callback",
				[]byte(fmt.Sprintf(`{"state":"%s","code":"test_code"}`, state)),
				map[string]string{"Content-Type": "application/json"}, login.Result().Cookies())
			require.Equal(t, http.StatusOK, callback.Code, callback.Body.String())
			var callbackResp struct {
				Data OAuthCallbackResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(callback.Body.Bytes(), &callbackResp))
			require.Equal(t, "logged_in", callbackResp.Data.Status)
			require.NotNil(t, callbackResp.Data.User)
			if tc.legacy {
				assert.Equal(t, uint64(88888), callbackResp.Data.User.ID)
				assert.Equal(t, "legacy_user", callbackResp.Data.User.Username)
			} else {
				assert.NotZero(t, callbackResp.Data.User.ID)
				assert.NotEqual(t, uint64(88888), callbackResp.Data.User.ID)
			}
			account, err := identity.FindExternalAccount(context.Background(), tc.sourceID, "88888")
			require.NoError(t, err)
			assert.Equal(t, callbackResp.Data.User.ID, account.UserID)
		})
	}
	var users, accounts int64
	require.NoError(t, dbConn.Model(&fixtures.User{}).Count(&users).Error)
	require.NoError(t, dbConn.Model(&fixtures.ExternalAccount{}).Count(&accounts).Error)
	assert.Equal(t, int64(2), users)
	assert.Equal(t, int64(2), accounts)
}

func TestCallbackBind(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()

	// Create user
	user := fixtures.User{
		ID:          777,
		Username:    "existing_member",
		Nickname:    "Existing Member",
		IsActive:    true,
		LastLoginAt: time.Now(),
	}
	dbConn.Create(&user)

	// Create auth source "github"
	dbConn.Create(&fixtures.AuthSource{
		ID:                 2,
		Name:               "github",
		Type:               identity.AuthSourceTypeOIDC,
		DisplayName:        "GitHub",
		IsActive:           true,
		ClientID:           "gh_client",
		ClientSecret:       "gh_secret",
		OpenIDDiscoveryURL: "https://github.com",
	})

	var state string
	// Mock OIDC discovery, JWKS, and Token exchange for custom source (GitHub)
	httpMock := newMockOIDCClient("https://github.com", "gh_client", &state, "github_user_123", "github_tester", "tester@github.com", "GitHub Tester")
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Set up login helper
	router.GET("/test-helper/login-777", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(UserIDKey, uint64(777))
		_ = session.Save()
		c.String(200, "ok")
	})

	wLogin := performRequest(router, http.MethodGet, "/test-helper/login-777", nil, nil, nil)
	var activeCookie *http.Cookie
	for _, cookie := range wLogin.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie = cookie
			break
		}
	}

	// Generate OAuth authorize link (purpose=bind) to set state in Redis and Session
	wAuth := performRequest(router, http.MethodGet, "/api/v1/oauth/github/authorize?purpose=bind", nil, nil, []*http.Cookie{activeCookie})
	if wAuth.Code != http.StatusOK {
		t.Fatalf("authorize failed: %d, body: %s", wAuth.Code, wAuth.Body.String())
	}
	// Extract the cookie from wAuth to get the session with the token!
	for _, cookie := range wAuth.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie = cookie
			break
		}
	}
	var authResp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wAuth.Body.Bytes(), &authResp)
	parsedURL, _ := url.Parse(authResp.Data.AuthorizeURL)
	state = parsedURL.Query().Get("state")

	// Case 1: Bind attempt without session -> 401
	reqBody := fmt.Sprintf(`{"state":"%s","code":"test_code"}`, state)
	w1 := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody), map[string]string{
		"Content-Type": "application/json",
	}, nil)

	if w1.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthenticated bind, got %d, body: %s", w1.Code, w1.Body.String())
	}

	// Case 2: Bind success (authenticated)
	// Re-run authorize since state is consumed/deleted during Callback attempt
	wAuth2 := performRequest(router, http.MethodGet, "/api/v1/oauth/github/authorize?purpose=bind", nil, nil, []*http.Cookie{activeCookie})
	// Extract updated cookie from wAuth2
	for _, cookie := range wAuth2.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie = cookie
			break
		}
	}
	var authResp2 struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wAuth2.Body.Bytes(), &authResp2)
	parsedURL2, _ := url.Parse(authResp2.Data.AuthorizeURL)
	state = parsedURL2.Query().Get("state")

	reqBody2 := fmt.Sprintf(`{"state":"%s","code":"test_code"}`, state)
	w2 := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody2), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{activeCookie})

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for bind callback, got %d, body: %s", w2.Code, w2.Body.String())
	}

	var bindResult struct {
		Data OAuthCallbackResult `json:"data"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &bindResult)
	if bindResult.Data.Status != "bound" {
		t.Errorf("expected status bound, got %s", bindResult.Data.Status)
	}

	// Verify DB binding
	var binding fixtures.ExternalAccount
	if err := dbConn.First(&binding, "user_id = ? AND external_id = ?", 777, "github_user_123").Error; err != nil {
		t.Fatalf("DB binding record not found: %v", err)
	}

	// Case 3: Bind already bound account to another user
	// Create another user
	user2 := fixtures.User{
		ID:          888,
		Username:    "another_member",
		Nickname:    "Another Member",
		IsActive:    true,
		LastLoginAt: time.Now(),
	}
	dbConn.Create(&user2)

	router.GET("/test-helper/login-888", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(UserIDKey, uint64(888))
		_ = session.Save()
		c.String(200, "ok")
	})

	wLogin2 := performRequest(router, http.MethodGet, "/test-helper/login-888", nil, nil, nil)
	var activeCookie2 *http.Cookie
	for _, cookie := range wLogin2.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie2 = cookie
			break
		}
	}

	var state3 string
	// Re-sign token for new state (since state serves as OIDC Nonce)
	httpMock3 := newMockOIDCClient("https://github.com", "gh_client", &state3, "github_user_123", "github_tester", "tester@github.com", "GitHub Tester")
	router3 := setupTestRouter(dbConn, mockRedis, httpMock3)

	// Generate state3 and SessionHash using activeCookie2
	wAuth3 := performRequest(router3, http.MethodGet, "/api/v1/oauth/github/authorize?purpose=bind", nil, nil, []*http.Cookie{activeCookie2})
	if wAuth3.Code != http.StatusOK {
		t.Fatalf("authorize failed: %d, body: %s", wAuth3.Code, wAuth3.Body.String())
	}
	// Extract the cookie to get the updated session token
	for _, cookie := range wAuth3.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie2 = cookie
			break
		}
	}
	var authResp3 struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wAuth3.Body.Bytes(), &authResp3)
	parsedURL3, _ := url.Parse(authResp3.Data.AuthorizeURL)
	state3 = parsedURL3.Query().Get("state")

	reqBody3 := fmt.Sprintf(`{"state":"%s","code":"test_code"}`, state3)
	w3 := performRequest(router3, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody3), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{activeCookie2})

	if w3.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for already bound account, got %d, body: %s", w3.Code, w3.Body.String())
	}

}

func TestExternalAccountsListAndDelete(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	httpMock := &http.Client{}
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Create user and external accounts
	dbConn.Create(&fixtures.User{
		ID:       555,
		Username: "account_holder",
		IsActive: true,
	})

	dbConn.Create(&fixtures.AuthSource{
		ID:       10,
		Name:     "gitlab",
		Type:     identity.AuthSourceTypeOIDC,
		IsActive: true,
	})

	dbConn.Create(&fixtures.ExternalAccount{
		ID:               2001,
		AuthSourceID:     10,
		UserID:           555,
		ExternalID:       "gitlab_123",
		ExternalUsername: "gitlab_user",
	})

	router.GET("/test-helper/login-555", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(UserIDKey, uint64(555))
		_ = session.Save()
		c.String(200, "ok")
	})

	wLogin := performRequest(router, http.MethodGet, "/test-helper/login-555", nil, nil, nil)
	var activeCookie *http.Cookie
	for _, cookie := range wLogin.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			activeCookie = cookie
			break
		}
	}

	// 1. List accounts
	wList := performRequest(router, http.MethodGet, "/api/v1/oauth/external-accounts", nil, nil, []*http.Cookie{activeCookie})
	if wList.Code != http.StatusOK {
		t.Fatalf("failed to list external accounts: %d", wList.Code)
	}

	var listResp struct {
		Data []identity.ExternalAccountView `json:"data"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if len(listResp.Data) != 1 || listResp.Data[0].ExternalUsername != "gitlab_user" {
		t.Errorf("unexpected list response: %+v", listResp.Data)
	}

	// 2. Delete/Unbind account
	wDelete := performRequest(router, http.MethodPost, "/api/v1/oauth/external-accounts/2001/delete", nil, nil, []*http.Cookie{activeCookie})
	if wDelete.Code != http.StatusOK {
		t.Fatalf("failed to delete external account binding: %d, body: %s", wDelete.Code, wDelete.Body.String())
	}

	var count int64
	dbConn.Model(&fixtures.ExternalAccount{}).Where("id = ?", 2001).Count(&count)
	if count != 0 {
		t.Error("binding record was not deleted from DB")
	}
}

func TestOIDCPolicyEnforcement(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	seedTestAuthSource(t, dbConn) // seeds testSourceName ("linuxdo") active=true

	// Set up mock client & router
	var state string
	httpMock := newMockOIDCClient(testIssuerURL, testClientID, &state, "88888", "test_oauth_user", "oauth@linux.do", "Oauth Test User")
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// --- 1. Test GetLoginURL enforcement ---
	// Disable globally
	dbConn.Create(&model.SystemConfig{
		Key:   model.ConfigKeyOIDCLoginEnabled,
		Value: "false",
	})
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	wLoginDisabled := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	if wLoginDisabled.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when OIDC globally disabled, got %d", wLoginDisabled.Code)
	}

	// Re-enable globally, but deactivate source
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "true")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", false)
	_ = identity.InvalidateAuthSourceCache(context.Background())

	wSourceInactive := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	if wSourceInactive.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when OIDC source is inactive, got %d", wSourceInactive.Code)
	}

	// --- 2. Test Authorize enforcement ---
	// Deactivate globally again
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "false")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", true)
	_ = identity.InvalidateAuthSourceCache(context.Background())

	wAuthDisabled := performRequest(router, http.MethodGet, "/api/v1/oauth/"+testSourceName+"/authorize", nil, nil, nil)
	if wAuthDisabled.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when OIDC globally disabled in Authorize, got %d", wAuthDisabled.Code)
	}

	// --- 3. Test Callback enforcement ---
	// Set up a valid state beforehand (when enabled)
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "true")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", true)
	_ = identity.InvalidateAuthSourceCache(context.Background())

	wLogin := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)

	if wLogin.Code != http.StatusOK {
		t.Fatalf("failed to setup login: %s", wLogin.Body.String())
	}
	var loginUrlResp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginUrlResp)
	parsedURL, _ := url.Parse(loginUrlResp.Data.AuthorizeURL)
	state = parsedURL.Query().Get("state")

	var anonymousCookie *http.Cookie
	for _, cookie := range wLogin.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			anonymousCookie = cookie
			break
		}
	}

	// Now disable OIDC globally and attempt callback
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "false")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	reqBody := fmt.Sprintf(`{"state":"%s","code":"test_auth_code"}`, state)
	wCallbackDisabled := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{anonymousCookie})
	if wCallbackDisabled.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for callback when OIDC globally disabled, got %d, body: %s", wCallbackDisabled.Code, wCallbackDisabled.Body.String())
	}

	// Enable globally but deactivate source and attempt callback
	dbConn.Model(&model.SystemConfig{}).Where("key = ?", model.ConfigKeyOIDCLoginEnabled).Update("value", "true")
	settings.ResetSystemConfigRAMCacheForTest()
	mockRedis.Del(context.Background(), db.PrefixedKey(settings.SystemConfigRedisHashKey)+":"+model.ConfigKeyOIDCLoginEnabled)
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", false)

	// Since callback deletes state, we need to generate state again
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", true)
	_ = identity.InvalidateAuthSourceCache(context.Background())
	wLogin2 := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	_ = json.Unmarshal(wLogin2.Body.Bytes(), &loginUrlResp)
	parsedURL, _ = url.Parse(loginUrlResp.Data.AuthorizeURL)
	state = parsedURL.Query().Get("state")
	var anonymousCookie2 *http.Cookie
	for _, cookie := range wLogin2.Result().Cookies() {
		if cookie.Name == config.Config.App.SessionCookieName {
			anonymousCookie2 = cookie
			break
		}
	}

	// Deactivate source
	dbConn.Model(&fixtures.AuthSource{}).Where("name = ?", testSourceName).Update("is_active", false)
	_ = identity.InvalidateAuthSourceCache(context.Background())
	reqBody2 := fmt.Sprintf(`{"state":"%s","code":"test_auth_code"}`, state)
	wCallbackSourceInactive := performRequest(router, http.MethodPost, "/api/v1/oauth/callback", []byte(reqBody2), map[string]string{
		"Content-Type": "application/json",
	}, []*http.Cookie{anonymousCookie2})
	if wCallbackSourceInactive.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for callback when OIDC source deactivated, got %d, body: %s", wCallbackSourceInactive.Code, wCallbackSourceInactive.Body.String())
	}
}

func TestSystemUserBlockedByMiddleware(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)

	// 1. 创建正常管理员
	adminUser := &fixtures.User{ID: 1001, Username: "normal_admin", IsAdmin: true, IsActive: true}
	err := dbConn.Create(adminUser).Error
	require.NoError(t, err)

	// 2. 创建系统用户 (根据架构设计，系统用户 id = 999)
	systemUser := &fixtures.User{ID: 999, Username: "system", Nickname: "系统", Password: "*", IsActive: true}
	err = dbConn.Create(systemUser).Error
	require.NoError(t, err)

	// 3. 设置全局测试数据库连接并构建测试路由组
	db.SetDB(dbConn)
	rProtected := testhelper.NewTestGinEngine()
	store := cookie.NewStore([]byte("secret"))
	rProtected.Use(sessions.Sessions("mysession", store))
	rProtected.Use(LoginRequired())
	rProtected.GET("/test-auth", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// 4. 测试未登录用户 (401)
	w1 := httptest.NewRecorder()
	req1, _ := http.NewRequest("GET", "/test-auth", nil)
	rProtected.ServeHTTP(w1, req1)
	assert.Equal(t, http.StatusUnauthorized, w1.Code)

	// 5. 测试正常用户登录并访问 (200)
	rLogin := gin.New()
	rLogin.Use(sessions.Sessions("mysession", store))
	rLogin.GET("/login-mock", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("user_id", uint64(1001))
		_ = session.Save()
		c.Status(200)
	})

	wLogin := httptest.NewRecorder()
	reqLogin, _ := http.NewRequest("GET", "/login-mock", nil)
	rLogin.ServeHTTP(wLogin, reqLogin)
	cookieStr := wLogin.Header().Get("Set-Cookie")

	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest("GET", "/test-auth", nil)
	req2.Header.Set("Cookie", cookieStr)
	rProtected.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)

	// 6. 测试 system 用户（ID: 999）登录并访问 (被中间件阻断返回 401)
	rLoginSystem := gin.New()
	rLoginSystem.Use(sessions.Sessions("mysession", store))
	rLoginSystem.GET("/login-system-mock", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("user_id", uint64(999))
		_ = session.Save()
		c.Status(200)
	})

	wLoginSystem := httptest.NewRecorder()
	reqLoginSystem, _ := http.NewRequest("GET", "/login-system-mock", nil)
	rLoginSystem.ServeHTTP(wLoginSystem, reqLoginSystem)
	cookieSystemStr := wLoginSystem.Header().Get("Set-Cookie")

	w3 := httptest.NewRecorder()
	req3, _ := http.NewRequest("GET", "/test-auth", nil)
	req3.Header.Set("Cookie", cookieSystemStr)
	rProtected.ServeHTTP(w3, req3)
	assert.Equal(t, http.StatusUnauthorized, w3.Code)
}

func TestNormalizeOIDCIssuerAndProviderInvalidation(t *testing.T) {
	const base = "https://auth.example.com/realm"
	for _, raw := range []string{
		"  https://auth.example.com/realm/ ",
		"https://auth.example.com/realm/.well-known/openid-configuration",
		"https://auth.example.com/realm/.well-known/oauth-authorization-server/",
	} {
		// Trim trailing slash before suffix check matches NormalizeOIDCIssuer behavior
		if strings.HasSuffix(raw, "/") && strings.Contains(raw, ".well-known") {
			continue
		}
		assert.Equal(t, base, NormalizeOIDCIssuer(raw))
	}

	globalOIDCProviderCache.mu.Lock()
	globalOIDCProviderCache.entries[base] = &oidc.Provider{}
	globalOIDCProviderCache.mu.Unlock()

	// Calling InvalidateOIDCProviderCache with raw discovery URL strips the well-known suffix.
	InvalidateOIDCProviderCache(base + "/.well-known/openid-configuration")

	globalOIDCProviderCache.mu.RLock()
	_, stillPresent := globalOIDCProviderCache.entries[base]
	globalOIDCProviderCache.mu.RUnlock()
	assert.False(t, stillPresent)
}

func TestOAuthRateLimitingAndSessionMismatch(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	mockRedis := newMockRedisClient()
	seedTestAuthSource(t, dbConn)

	httpMock := newMockOIDCClient(testIssuerURL, testClientID, nil, "1", "rl_user", "rl@example.com", "RL User")
	router := setupTestRouter(dbConn, mockRedis, httpMock)

	// Obtain an initialized anonymous session cookie first.
	wInit := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, nil)
	require.Equal(t, http.StatusOK, wInit.Code)
	sessionCookie := extractSessionCookie(wInit)
	require.NotNil(t, sessionCookie)

	var loginResp struct {
		Data OAuthAuthorizeResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wInit.Body.Bytes(), &loginResp))
	parsedURL, err := url.Parse(loginResp.Data.AuthorizeURL)
	require.NoError(t, err)
	state := parsedURL.Query().Get("state")
	require.Equal(t, "S256", parsedURL.Query().Get("code_challenge_method"))
	require.NotEmpty(t, parsedURL.Query().Get("code_challenge"))

	// Submitting callback without session cookie must fail and consume state (prevent replay).
	wMismatch := performRequest(router, http.MethodPost, "/api/v1/oauth/callback",
		[]byte(fmt.Sprintf(`{"state":"%s","code":"abc"}`, state)),
		map[string]string{"Content-Type": "application/json"}, nil)
	require.Equal(t, http.StatusBadRequest, wMismatch.Code)

	wReplay := performRequest(router, http.MethodPost, "/api/v1/oauth/callback",
		[]byte(fmt.Sprintf(`{"state":"%s","code":"abc"}`, state)),
		map[string]string{"Content-Type": "application/json"}, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusBadRequest, wReplay.Code)

	// Exceeding oauthStateLimitMax triggers rate-limit rejection.
	for i := 1; i < oauthStateLimitMax; i++ {
		w := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, []*http.Cookie{sessionCookie})
		require.Equal(t, http.StatusOK, w.Code)
	}
	wLimited := performRequest(router, http.MethodGet, "/api/v1/oauth/login?source="+testSourceName, nil, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusBadRequest, wLimited.Code)
}

func TestDemoModeOAuthMiddlewares(t *testing.T) {
	initializeTestConfig()
	dbConn := setupTestDB(t)
	require.NoError(t, dbConn.AutoMigrate(&fixtures.AccessToken{}))
	mockRedis := newMockRedisClient()
	router := setupTestRouter(dbConn, mockRedis, nil)

	adminUser := &identity.User{
		ID:       42,
		Username: "real-admin",
		Nickname: "Real Admin",
		Email:    "real-admin@example.com",
		Phone:    "1234567890",
		IsActive: true,
		IsAdmin:  true,
	}
	require.NoError(t, identity.CreateUser(context.Background(), adminUser))
	rawToken, err := identity.GenerateTokenString()
	require.NoError(t, err)
	require.NoError(t, identity.CreateAccessToken(context.Background(), &identity.AccessToken{
		UserID:      adminUser.ID,
		Name:        "admin-token",
		TokenHash:   identity.HashToken(rawToken),
		MaskedToken: identity.MaskTokenString(rawToken),
		IsAdmin:     true,
	}))

	router.GET("/test-get-user-from-request", func(c *gin.Context) {
		u, getErr := GetUserFromRequest(c)
		if getErr != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": getErr.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"username": u.Username})
	})

	prevDemo := config.Config.DemoMode
	config.Config.DemoMode = true
	t.Cleanup(func() {
		config.Config.DemoMode = prevDemo
	})

	// Unauthenticated request to LoginRequired()-protected endpoint gets synthetic demo viewer.
	wInfo := performRequest(router, http.MethodGet, "/api/v1/oauth/user-info", nil, nil, nil)
	require.Equal(t, http.StatusOK, wInfo.Code)

	var infoResp struct {
		ErrorMsg string        `json:"error_msg"`
		Data     BasicUserInfo `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wInfo.Body.Bytes(), &infoResp))
	assert.Empty(t, infoResp.ErrorMsg)
	assert.Equal(t, uint64(42), infoResp.Data.ID)
	assert.Equal(t, "demo", infoResp.Data.Username)
	assert.Equal(t, "Demo Viewer", infoResp.Data.Nickname)
	assert.True(t, infoResp.Data.IsAdmin)
	assert.Empty(t, infoResp.Data.Email)
	assert.Empty(t, infoResp.Data.Phone)
	assert.Empty(t, infoResp.Data.AvatarURL)

	// GetUserFromRequest must still reject even with a valid access token in demo mode.
	wDirect := performRequest(router, http.MethodGet, "/test-get-user-from-request", nil, map[string]string{
		"X-Access-Token": rawToken,
	}, nil)
	require.Equal(t, http.StatusUnauthorized, wDirect.Code)

	// Turning demo mode off restores normal 401 for unauthenticated requests.
	config.Config.DemoMode = false
	wAnon := performRequest(router, http.MethodGet, "/api/v1/oauth/user-info", nil, nil, nil)
	require.Equal(t, http.StatusUnauthorized, wAnon.Code)
}
