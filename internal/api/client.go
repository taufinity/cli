package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/cfaccess"
	"github.com/taufinity/cli/internal/httpclient"
	"github.com/taufinity/cli/internal/jsonresp"
)

// ErrRefreshTokenRejected is returned by refreshToken when the server
// definitively rejects the refresh token (HTTP 401) — it is invalid, expired,
// or revoked. This is the ONLY condition under which getToken deletes the
// stored credentials and forces a re-login. Transient failures (network
// errors, 5xx) return a different (wrapped) error so credentials survive and
// the next invocation can retry.
var ErrRefreshTokenRejected = errors.New("refresh token rejected; please run 'taufinity auth login'")

// Client is the Taufinity API client with retry/backoff and auth support.
type Client struct {
	baseURL    string
	httpClient *httpclient.Client
	// refreshHTTP sends the token refresh. Its timeout and retry are sized so
	// every attempt lands inside the server's 60s rotation grace window: a retry
	// after a lost response re-presents the old refresh token, and outside the
	// window the server reads that as theft and revokes all the user's sessions.
	// It shares the Cloudflare Access transport with httpClient (see New).
	refreshHTTP *httpclient.Client
	authToken   string // Explicit auth token (overrides saved credentials)
	orgID       string // Organization ID header (X-Organization-ID)
	dryRun      bool
	dryRunOut   io.Writer
	log         *slog.Logger // nil = no debug logging
}

// SetOrg sets the organization ID to include in requests.
func (c *Client) SetOrg(orgID string) {
	c.orgID = orgID
}

// Org returns the organization ID that will be sent as X-Organization-ID,
// empty when the client is not scoped to a specific organization.
func (c *Client) Org() string {
	return c.orgID
}

// setOrgHeader adds X-Organization-ID header if orgID is set.
func (c *Client) setOrgHeader(req *http.Request) {
	if c.orgID != "" {
		req.Header.Set("X-Organization-ID", c.orgID)
	}
}

// New creates a new API client for the given base URL.
func New(baseURL string) *Client {
	return newClient(baseURL, nil)
}

// PreviewMaxResponse caps the answer of the banner preview (64 MB).
const PreviewMaxResponse = 64 << 20

// NewPreview is the client of the banner preview. It never re-sends a template
// on its own: no retry after a timeout or a 500, a 429 is returned at once, and
// 502/503/504 get at most one retry after the server's Retry-After (default
// 2 s, at most 30 s). The answer is capped at PreviewMaxResponse and a final
// retryable status is returned as a normal response.
func NewPreview(baseURL string) *Client {
	return NewPreviewWithTimeout(baseURL, 60*time.Second)
}

// NewPreviewWithTimeout is NewPreview with its own request timeout.
func NewPreviewWithTimeout(baseURL string, timeout time.Duration) *Client {
	return newClient(baseURL, func(cfg *httpclient.Config) {
		cfg.Timeout = timeout
		cfg.MaxRetries = 1
		cfg.NoTransportRetry = true
		cfg.RetryStatusCodes = []int{502, 503, 504}
		cfg.HonorRetryAfter = true
		cfg.InitialBackoff = 2 * time.Second
		cfg.MaxBackoff = 30 * time.Second
		cfg.MaxResponseBytes = PreviewMaxResponse
		cfg.ReturnFinalStatus = true
	})
}

// NewRender is the client for a paid action such as a real render: it never
// retries (a 504 from a proxy while Studio is still rendering would otherwise
// send, and charge, the render twice) and waits as long as the caller says.
func NewRender(baseURL string, timeout time.Duration) *Client {
	return newClient(baseURL, func(cfg *httpclient.Config) {
		cfg.Timeout = timeout
		cfg.MaxRetries = 0
		cfg.NoTransportRetry = true
		cfg.MaxResponseBytes = PreviewMaxResponse
		cfg.ReturnFinalStatus = true
	})
}

func newClient(baseURL string, tweak func(*httpclient.Config)) *Client {
	cfg := httpclient.DefaultConfig()
	// CLI-friendly timeouts
	cfg.MaxRetries = 3
	cfg.LogRequests = false
	if tweak != nil {
		tweak(&cfg)
	}

	// Every request, including the unauthenticated device-code calls and the
	// token refresh/revoke calls, goes through the Cloudflare Access transport:
	// it adds the staging service token and turns an Access block into an
	// actionable error. See internal/cfaccess.
	cfg.Transport = cfaccess.NewTransport(nil)

	c := &Client{
		baseURL:     baseURL,
		httpClient:  httpclient.New(cfg),
		refreshHTTP: httpclient.New(refreshHTTPConfig(cfg)),
		dryRunOut:   os.Stdout,
	}
	if os.Getenv("TAUFINITY_DEBUG") == "1" {
		c.SetDebug(true)
	}
	return c
}

// refreshHTTPConfig derives the refresh client's config from the main one:
// two attempts of at most 20s with a 1s pause, about 41s worst case, inside
// the server's 60s rotation grace (auth.RefreshRotationGracePeriod in
// ai-site-gen) and inside auth.RefreshLockMaxWait.
func refreshHTTPConfig(cfg httpclient.Config) httpclient.Config {
	cfg.Timeout = 20 * time.Second
	cfg.MaxRetries = 1
	// The refresh must survive a lost response, so it keeps the shared retry
	// behaviour whatever the main client was tuned for (e.g. the preview).
	cfg.NoTransportRetry = false
	cfg.HonorRetryAfter = false
	cfg.ReturnFinalStatus = false
	cfg.MaxResponseBytes = 0
	cfg.RetryStatusCodes = httpclient.DefaultConfig().RetryStatusCodes
	cfg.InitialBackoff = time.Second
	cfg.MaxBackoff = time.Second
	cfg.JitterFraction = 0
	return cfg
}

// SetDebug enables or disables debug request logging. When enabled, requests
// and non-2xx responses are logged via the global slog handler (which in MCP
// stdio mode is already teed to ~/.config/taufinity/mcp.log).
func (c *Client) SetDebug(enabled bool) {
	if enabled {
		c.log = slog.Default()
	} else {
		c.log = nil
	}
}

// sensitiveBodyFields lists JSON keys redactBodyForLog blanks out before a
// request body is written to the debug log. TOTP codes are short-lived (30s)
// but backup codes are long-lived, reusable-until-consumed recovery
// credentials — the same 200-byte-snippet debug log that was an acceptable
// risk for TOTP becomes a real one once backup codes flow through the same
// path. Keyed as a set so adding a future sensitive field is a one-line diff.
var sensitiveBodyFields = map[string]bool{
	"totp_code":   true,
	"backup_code": true,
	"password":    true,
}

// redactBodyForLog returns body with any sensitiveBodyFields values replaced
// by "[REDACTED]", for safe inclusion in debug logs. Falls back to returning
// body unchanged if it isn't a JSON object (e.g. an empty or non-JSON body) —
// there's nothing structured to redact in that case.
func redactBodyForLog(body []byte) []byte {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return body
	}
	redacted := false
	for key := range parsed {
		if sensitiveBodyFields[key] {
			parsed[key] = "[REDACTED]"
			redacted = true
		}
	}
	if !redacted {
		return body
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return body
	}
	return out
}

// logRequest logs a sanitized summary of an outgoing request.
func (c *Client) logRequest(method, url, token string, body []byte) {
	if c.log == nil {
		return
	}
	// A credential is never logged, not even a prefix of it.
	authSummary := "(none)"
	if token != "" {
		authSummary = "Bearer (redacted)"
	}
	args := []any{"method", method, "url", url, "auth", authSummary}
	if len(body) > 0 {
		snippet := string(redactBodyForLog(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		args = append(args, "body", snippet)
	}
	c.log.Debug("→ request", args...)
}

// logResponse logs a summary of an HTTP response.
func (c *Client) logResponse(statusCode int, body []byte) {
	if c.log == nil {
		return
	}
	if statusCode >= 400 {
		snippet := string(body)
		if len(snippet) > 300 {
			snippet = snippet[:300] + "..."
		}
		c.log.Debug("← response", "status", statusCode, "body", snippet)
	} else {
		c.log.Debug("← response", "status", statusCode)
	}
}

// logTokenError logs a token loading failure.
func (c *Client) logTokenError(err error) {
	if c.log != nil {
		c.log.Debug("getToken failed", "error", err)
	}
}

// SetDryRun enables or disables dry-run mode.
// In dry-run mode, non-GET requests are logged but not executed.
func (c *Client) SetDryRun(enabled bool) {
	c.dryRun = enabled
}

// SetDryRunOutput sets the writer for dry-run output.
func (c *Client) SetDryRunOutput(w io.Writer) {
	c.dryRunOut = w
}

// Environment variables that carry a ready-made bearer token. They apply to
// every command through the one token path below (getToken), so no command
// resolves tokens on its own.
const (
	// EnvImpersonationToken is set by `taufinity as-user` for its sub-command.
	EnvImpersonationToken = "TAUFINITY_IMPERSONATION_TOKEN"
	// EnvAdminToken is a Studio admin token for automation.
	EnvAdminToken = "TAUFINITY_ADMIN_TOKEN"
)

// fixedToken is the token that needs no stored login and is never renewed:
// the explicit one (SetAuth), then TAUFINITY_IMPERSONATION_TOKEN, then
// TAUFINITY_ADMIN_TOKEN. Empty means "use the stored login".
func (c *Client) fixedToken() string {
	if c.authToken != "" {
		return c.authToken
	}
	if t := os.Getenv(EnvImpersonationToken); t != "" {
		return t
	}
	return os.Getenv(EnvAdminToken)
}

// SetAuth sets an explicit auth token (overrides saved credentials).
func (c *Client) SetAuth(token string) {
	c.authToken = token
}

// Response wraps the HTTP response.
type Response struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// Get performs a GET request (always executed, even in dry-run). Unauthenticated
// (no token). This is what the device-code login flow polls before any token
// exists; the Cloudflare Access transport still applies, so it reaches staging.
func (c *Client) Get(ctx context.Context, path string) (*Response, error) {
	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	return &Response{
		StatusCode: resp.StatusCode,
		Headers:    resp.Headers,
		Body:       resp.Body,
	}, nil
}

// do sends a request to a JSON endpoint. An HTML page in reply (a proxy error
// page, a login wall, the wrong URL) becomes a *jsonresp.NonJSONError naming
// the URL, content type, status and page title, so no caller feeds it to a
// JSON decoder or prints the whole page in an error message.
func (c *Client) do(req *http.Request) (*httpclient.Response, error) {
	return c.send(req, true)
}

func (c *Client) send(req *http.Request, expectJSON bool) (*httpclient.Response, error) {
	return c.sendVia(c.httpClient, req, expectJSON)
}

// sendVia is send over a given client (the refresh uses its own, see Client).
func (c *Client) sendVia(hc *httpclient.Client, req *http.Request, expectJSON bool) (*httpclient.Response, error) {
	// Every request of this client is to Studio and most carry a token (in a
	// header, or the refresh token in the body): never over plain http to
	// another machine.
	if !auth.SafeForCredentials(req.URL.String()) {
		return nil, auth.ErrInsecureTransport(req.URL.String())
	}
	resp, err := hc.Do(req)
	if expectJSON && resp != nil {
		if htmlErr := jsonresp.Check(req.URL.String(), resp.StatusCode, resp.Headers.Get("Content-Type"), resp.Body); htmlErr != nil {
			return nil, htmlErr
		}
	}
	return resp, err
}

// GetWithAuth performs an authenticated GET request to a JSON endpoint.
func (c *Client) GetWithAuth(ctx context.Context, path string) (*Response, error) {
	return c.getWithAuth(ctx, path, true)
}

// GetRawWithAuth is GetWithAuth for a file download, whose body may be any
// type, HTML included, so it is returned as-is.
func (c *Client) GetRawWithAuth(ctx context.Context, path string) (*Response, error) {
	return c.getWithAuth(ctx, path, false)
}

func (c *Client) getWithAuth(ctx context.Context, path string, expectJSON bool) (*Response, error) {
	url := c.baseURL + path
	return c.authed(ctx, "GET", url, nil, expectJSON, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		c.setOrgHeader(req)
		return req, nil
	})
}

// authed sends an authenticated request. build makes the request for a given
// access token; it is called again for the retry, so a body is replayed from
// the same bytes.
//
// On a 401 the stored access token may be dead before its local expiry, e.g.
// signed with a key the server has rotated out. Then the session is renewed
// once from the refresh token and the request retried once. A second 401 is
// returned to the caller as is: never a loop, at most one refresh per request.
// An explicit token (SetAuth) is never renewed.
func (c *Client) authed(ctx context.Context, method, url string, logBody []byte, expectJSON bool, build func(token string) (*http.Request, error)) (*Response, error) {
	token, err := c.getToken(ctx)
	if err != nil {
		c.logTokenError(err)
		return nil, err
	}
	c.logRequest(method, url, token, logBody)
	req, err := build(token)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(req, expectJSON)
	if err != nil {
		return nil, err
	}
	c.logResponse(resp.StatusCode, resp.Body)

	if resp.StatusCode == http.StatusUnauthorized && c.fixedToken() == "" {
		fresh, rerr := c.RenewAfterReject(ctx, token)
		if rerr != nil {
			c.logTokenError(rerr)
			return nil, rerr
		}
		c.logRequest(method, url, fresh, logBody)
		req, err = build(fresh)
		if err != nil {
			return nil, err
		}
		resp, err = c.send(req, expectJSON)
		if err != nil {
			return nil, err
		}
		c.logResponse(resp.StatusCode, resp.Body)
	}
	return &Response{
		StatusCode: resp.StatusCode,
		Headers:    resp.Headers,
		Body:       resp.Body,
	}, nil
}

// DeleteWithAuth performs an authenticated DELETE request.
func (c *Client) DeleteWithAuth(ctx context.Context, path string) (*Response, error) {
	if c.dryRun {
		if _, err := c.getToken(ctx); err != nil {
			c.logTokenError(err)
			return nil, err
		}
		c.printDryRun("DELETE", path, "", nil)
		return &Response{StatusCode: http.StatusOK}, nil
	}

	url := c.baseURL + path
	return c.authed(ctx, "DELETE", url, nil, true, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		c.setOrgHeader(req)
		return req, nil
	})
}

// PostJSON performs a POST request with JSON body. Unauthenticated (no
// token), see Get's doc comment.
func (c *Client) PostJSON(ctx context.Context, path string, body any) (*Response, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal body: %w", err)
	}

	if c.dryRun {
		c.printDryRun("POST", path, "application/json", jsonBody)
		return &Response{StatusCode: http.StatusOK}, nil
	}

	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	return &Response{
		StatusCode: resp.StatusCode,
		Headers:    resp.Headers,
		Body:       resp.Body,
	}, nil
}

// PostJSONWithAuth performs an authenticated POST request with JSON body.
func (c *Client) PostJSONWithAuth(ctx context.Context, path string, body any) (*Response, error) {
	if _, err := c.getToken(ctx); err != nil {
		c.logTokenError(err)
		return nil, err
	}

	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal body: %w", err)
	}

	if c.dryRun {
		c.printDryRun("POST", path, "application/json", jsonBody)
		return &Response{StatusCode: http.StatusOK}, nil
	}

	url := c.baseURL + path
	return c.authed(ctx, "POST", url, jsonBody, true, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonBody))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		c.setOrgHeader(req)
		return req, nil
	})
}

// UploadFile performs a multipart file upload.
func (c *Client) UploadFile(ctx context.Context, path, filePath string) (*Response, error) {
	if _, err := c.getToken(ctx); err != nil {
		return nil, err
	}

	// Get file info for dry-run
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("stat file: %w", err)
	}

	if c.dryRun {
		c.printDryRunUpload("POST", path, filePath, fileInfo.Size())
		return &Response{StatusCode: http.StatusOK}, nil
	}

	// Open file
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	defer file.Close()

	// Create multipart form
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return nil, fmt.Errorf("create form file: %w", err)
	}

	if _, err := io.Copy(part, file); err != nil {
		return nil, fmt.Errorf("copy file: %w", err)
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close writer: %w", err)
	}

	url := c.baseURL + path
	payload := buf.Bytes()
	return c.authed(ctx, "POST", url, nil, true, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		c.setOrgHeader(req)
		return req, nil
	})
}

// PostMultipart performs an authenticated POST request with multipart form data.
// The body is read into memory once so a retry after a session renewal can
// send it again.
func (c *Client) PostMultipart(ctx context.Context, path string, body io.Reader, contentType string) (*Response, error) {
	if _, err := c.getToken(ctx); err != nil {
		return nil, err
	}

	if c.dryRun {
		fmt.Fprintf(c.dryRunOut, "[dry-run] POST %s\n", path)
		fmt.Fprintf(c.dryRunOut, "  Content-Type: %s\n", contentType)
		return &Response{StatusCode: http.StatusOK}, nil
	}

	payload, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("read multipart body: %w", err)
	}
	url := c.baseURL + path
	return c.authed(ctx, "POST", url, nil, true, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", "Bearer "+token)
		c.setOrgHeader(req)
		return req, nil
	})
}

// ValidateAuth checks that a usable access token can be produced, renewing it
// from the refresh token if it is expired or near expiry. Call this before
// starting work to fail fast on auth issues.
//
// It is a thin wrapper over the single renewing token path (getToken/Token):
// renewal — and the delete-on-definitive-401 behavior — lives in exactly one
// place. A still-valid (not near-expiry) token passes without a server round
// trip; a genuinely revoked token surfaces as a 401 on the first real request.
func (c *Client) ValidateAuth(ctx context.Context) error {
	if _, err := c.Token(ctx); err != nil {
		return err
	}
	return nil
}

// Token returns a usable access token, renewing it from the refresh token when
// it is expired or near expiry. This is the single public entry point for any
// "give me a usable access token" need (auth token, MCP config writers, the
// stdio bridge): it routes through the same renewing path as the authenticated
// request helpers, so every caller gets fresh, rotated tokens.
//
// The ctx bounds the renewal HTTP call (including retry backoff), so a caller
// can cancel a slow refresh.
func (c *Client) Token(ctx context.Context) (string, error) {
	return c.getToken(ctx)
}

// getToken loads the access token, renewing it from the refresh token when it
// is expired or near expiry. The access token is short-lived (1h), so renewal
// happens proactively via ShouldRenew rather than waiting for a 401. The ctx
// bounds the renewal request.
//
// Credentials are those of this client's host (auth.LoadCredentialsFor), so a
// client for staging never reads, renews or deletes the production session.
func (c *Client) getToken(ctx context.Context) (string, error) {
	// Use explicit token if set (no renewal needed).
	if t := c.fixedToken(); t != "" {
		return t, nil
	}

	creds, err := auth.LoadCredentialsFor(c.baseURL)
	if err != nil {
		return "", err
	}
	if !creds.ShouldRenew() {
		return creds.AccessToken, nil
	}
	return c.renew(ctx)
}

// ErrSessionRejected means the server refused the access token and it could
// not be renewed because no refresh token is stored.
var ErrSessionRejected = errors.New("the server rejected the session and no refresh token is stored; please run 'taufinity auth login'")

// RenewAfterReject renews the session after the server refused the access
// token rejected (HTTP 401), even though it has not expired locally: the
// server may have rotated its signing key, which invalidates every access
// token at once while the refresh tokens stay valid. Returns the new access
// token. If another process already renewed the session, its token is used
// and nothing is sent. A rejected refresh token clears the credentials and
// asks for a login, as at expiry.
//
// The refresh goes to this client's host, with that host's credentials.
func (c *Client) RenewAfterReject(ctx context.Context, rejected string) (string, error) {
	if c.fixedToken() != "" {
		return "", fmt.Errorf("the server rejected the explicitly set token")
	}
	creds, err := auth.LoadCredentialsFor(c.baseURL)
	if err != nil {
		return "", err
	}
	if creds.AccessToken == rejected && !creds.HasRefreshToken() {
		return "", ErrSessionRejected
	}
	return c.renewIf(ctx, func(cr *auth.Credentials) bool {
		return cr.ShouldRenew() || cr.AccessToken == rejected
	})
}

// renew refreshes the stored session when it is expired or near expiry.
func (c *Client) renew(ctx context.Context) (string, error) {
	return c.renewIf(ctx, (*auth.Credentials).ShouldRenew)
}

// renewIf refreshes the stored session under a cross-process lock, when need
// says the stored pair still needs it.
//
// Many taufinity processes share one credentials file. Under the lock the file
// is re-read: if another process already renewed it, that pair is used and the
// old refresh token is never sent again (the server treats a re-sent rotated
// token as theft and revokes every CLI session of the user).
func (c *Client) renewIf(ctx context.Context, need func(*auth.Credentials) bool) (string, error) {
	path := auth.CredentialsPathFor(c.baseURL)
	unlock, err := auth.LockRefresh(ctx, path)
	if err != nil {
		return "", fmt.Errorf("token renewal failed (credentials preserved): %w", err)
	}
	defer unlock()

	creds, err := auth.LoadCredentialsFor(c.baseURL)
	if err != nil {
		return "", err // e.g. logged out by another process meanwhile
	}
	if !need(creds) {
		return creds.AccessToken, nil // another process renewed it while we waited
	}
	if !creds.HasRefreshToken() && !creds.ShouldRenew() {
		return "", ErrSessionRejected
	}

	sent := creds.RefreshToken
	err = c.refreshToken(ctx, creds)
	if err == nil {
		return creds.AccessToken, nil
	}
	if !errors.Is(err, ErrRefreshTokenRejected) {
		// Transient failures (network error, 5xx) leave credentials in place so
		// the next invocation can retry; a flaky server must not log the user out.
		return "", fmt.Errorf("token renewal failed (credentials preserved): %w", err)
	}

	// A definitive 401. Delete only if the file still holds the token that was
	// rejected: a process without this lock (an older taufinity) may have
	// rotated it in the meantime, and its fresh pair must survive.
	if now, lerr := auth.LoadCredentialsFor(c.baseURL); lerr == nil && now.RefreshToken != sent {
		if !now.ShouldRenew() {
			return now.AccessToken, nil
		}
		return "", fmt.Errorf("token renewal failed (credentials preserved): the session was renewed by another process; retry")
	}
	_ = creds.DeleteFile()
	return "", ErrSessionExpired
}

// refreshToken exchanges the stored refresh token for a new access+refresh pair.
// It POSTs {refresh_token} (the refresh token, NOT the access token) so it works
// even after the short-lived access token has expired, and stores the rotated
// pair returned by the server.
func (c *Client) refreshToken(ctx context.Context, creds *auth.Credentials) error {
	if !creds.HasRefreshToken() {
		return fmt.Errorf("no refresh token; please run 'taufinity auth login'")
	}

	body, err := json.Marshal(map[string]string{"refresh_token": creds.RefreshToken})
	if err != nil {
		return fmt.Errorf("marshal refresh request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/cli/token/refresh", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	// refreshHTTP.Do returns *httpclient.Response (body already read into Body
	// []byte). On a non-retryable rejection (e.g. 401) it returns the response
	// with a nil error; on exhausted retries (5xx) it may return both a
	// response AND an error; on a transport/network failure it returns a nil
	// response and an error. Inspect the status FIRST so a 401 is classified as
	// a definitive rejection regardless of how the transport surfaced it.
	resp, err := c.sendVia(c.refreshHTTP, req, true)
	if resp != nil && resp.StatusCode == http.StatusUnauthorized {
		// Definitive: the refresh token is invalid/expired/revoked. The caller
		// (getToken) treats this — and only this — as grounds to delete creds.
		return ErrRefreshTokenRejected
	}
	if err != nil {
		// Network error or exhausted retries on a transient status (5xx) — the
		// refresh token may still be perfectly valid. Surface a generic error
		// so credentials are preserved.
		return fmt.Errorf("refresh request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// Any other non-200 (e.g. 400, 403). Treat as transient/unexpected and
		// preserve credentials rather than nuking the session on a server quirk.
		return fmt.Errorf("refresh failed: %d", resp.StatusCode)
	}

	var refreshResp struct {
		AccessToken      string     `json:"access_token"`
		RefreshToken     string     `json:"refresh_token"`
		ExpiresAt        *time.Time `json:"expires_at"`
		Email            string     `json:"email"`
		OrganizationName string     `json:"organization_name"`
	}
	if err := json.Unmarshal(resp.Body, &refreshResp); err != nil {
		return fmt.Errorf("parse refresh response: %w", err)
	}
	if refreshResp.AccessToken == "" {
		return fmt.Errorf("no access token in refresh response")
	}

	// Default expiry mirrors the server's 1h CLI access token if absent.
	expiresAt := time.Now().Add(time.Hour)
	if refreshResp.ExpiresAt != nil {
		expiresAt = *refreshResp.ExpiresAt
	}
	return creds.UpdateTokens(refreshResp.AccessToken, refreshResp.RefreshToken, expiresAt, refreshResp.Email, refreshResp.OrganizationName)
}

// RevokeRefreshToken revokes a single CLI refresh token server-side (logout).
// Unauthenticated: possession of the refresh token is the authorization. The
// refresh token travels in the body, so this works even when the access token
// has already expired. Best-effort — callers may ignore network errors.
func (c *Client) RevokeRefreshToken(refreshToken string) error {
	body, err := json.Marshal(map[string]string{"refresh_token": refreshToken})
	if err != nil {
		return fmt.Errorf("marshal revoke request: %w", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, c.baseURL+"/api/cli/token/revoke", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if _, err := c.do(req); err != nil {
		return err
	}
	return nil
}

// RevokeAllRefreshTokens revokes ALL of the authenticated user's CLI sessions
// ("log out everywhere"). Uses normal auth — getToken() auto-refreshes the
// access token first if it has expired, so this works after a long gap too.
func (c *Client) RevokeAllRefreshTokens() error {
	ctx := context.Background()
	url := c.baseURL + "/api/cli/token/revoke-all"
	resp, err := c.authed(ctx, "POST", url, nil, true, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return req, nil
	})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("revoke-all failed: %d", resp.StatusCode)
	}
	return nil
}

// printDryRun outputs a dry-run message for a request.
func (c *Client) printDryRun(method, path, contentType string, body []byte) {
	fmt.Fprintf(c.dryRunOut, "[dry-run] %s %s\n", method, path)
	fmt.Fprintf(c.dryRunOut, "  Content-Type: %s\n", contentType)
	if len(body) > 0 {
		// Pretty print JSON if possible
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, body, "  ", "  "); err == nil {
			fmt.Fprintf(c.dryRunOut, "  Body:\n  %s\n", prettyJSON.String())
		} else {
			fmt.Fprintf(c.dryRunOut, "  Body: %s\n", string(body))
		}
	}
}

// printDryRunUpload outputs a dry-run message for a file upload.
func (c *Client) printDryRunUpload(method, path, filePath string, size int64) {
	fmt.Fprintf(c.dryRunOut, "[dry-run] %s %s\n", method, path)
	fmt.Fprintf(c.dryRunOut, "  Content-Type: multipart/form-data\n")
	fmt.Fprintf(c.dryRunOut, "  File: %s (%d bytes)\n", filepath.Base(filePath), size)
}

// DecodeJSON decodes the response body as JSON.
func (r *Response) DecodeJSON(v any) error {
	return json.Unmarshal(r.Body, v)
}

// IsSuccess returns true if the status code is 2xx.
func (r *Response) IsSuccess() bool {
	return r.StatusCode >= 200 && r.StatusCode < 300
}

// Error returns an error if the response is not successful.
func (r *Response) Error() error {
	if r.IsSuccess() {
		return nil
	}
	return fmt.Errorf("API error: %d - %s", r.StatusCode, string(r.Body))
}

// ErrSessionExpired means the refresh token was rejected: the session is over
// and the stored credentials have been cleared.
var ErrSessionExpired = errors.New("session expired, please run 'taufinity auth login'")

// ErrSessionRejectedByServer means the server refused the session even after
// it was renewed once.
var ErrSessionRejectedByServer = errors.New("the server rejected the session even after renewing it; please run 'taufinity auth login'")

// SessionEnded reports whether err means only a new login helps: the refresh
// token was rejected, none is stored, or the server refused a renewed session.
// Transient failures (network, 5xx, a lock timeout) are not session ends.
func SessionEnded(err error) bool {
	return errors.Is(err, ErrSessionExpired) || errors.Is(err, ErrSessionRejected) || errors.Is(err, ErrSessionRejectedByServer)
}

// ValidatedToken is Token checked against the server: a token the server
// refuses (e.g. signed with a rotated-out key) is renewed once and checked
// again. Use it where a token is handed out (auth token, MCP config writers);
// per-request paths renew on a 401 by themselves. When the server cannot be
// reached the stored token is returned unchecked, as Token would.
func (c *Client) ValidatedToken(ctx context.Context) (string, error) {
	if c.dryRun {
		return c.getToken(ctx)
	}
	if _, err := c.getToken(ctx); err != nil {
		return "", err
	}
	resp, err := c.PostJSONWithAuth(ctx, "/api/cli/token/validate", nil)
	switch {
	case err != nil && SessionEnded(err):
		return "", err
	case err == nil && resp.StatusCode == http.StatusUnauthorized:
		return "", ErrSessionRejectedByServer
	}
	return c.getToken(ctx)
}
