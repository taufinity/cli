package commands

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/pkg/browser"
	"github.com/spf13/cobra"

	"github.com/taufinity/cli/internal/api"
	"github.com/taufinity/cli/internal/auth"
	"github.com/taufinity/cli/internal/cfaccess"
	"github.com/taufinity/cli/internal/jsonresp"
	"github.com/taufinity/cli/internal/telemetry"
)

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Manage authentication",
	Long:  `Authenticate with the Taufinity API to enable template preview and other commands.`,
}

var authLoginCmd = &cobra.Command{
	Use:   "login",
	Short: "Authenticate with Taufinity",
	Long: `Authenticate with your Taufinity account using device authorization.

This opens a browser where you can approve the CLI access.
The CLI will poll for approval and store the token locally.`,
	RunE: runAuthLogin,
}

var authRevokeAll bool

var authRevokeCmd = &cobra.Command{
	Use:   "revoke",
	Short: "Revoke authentication",
	Long: `Remove stored credentials and log out of the CLI.

By default this revokes only the current session. Use --all to revoke every CLI
session for your account ("log out everywhere").`,
	RunE: runAuthRevoke,
}

var authStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show authentication status",
	Long:  `Display current authentication status and user info.`,
	RunE:  runAuthStatus,
	Annotations: map[string]string{
		// Commonly scripted (CI health checks, login flows). Skip the
		// staleness warning so it doesn't end up in stderr-parsing pipelines.
		"suppress-update-warning": "true",
	},
}

var authTokenCmd = &cobra.Command{
	Use:   "token",
	Short: "Print the current access token",
	Long: `Print the current access token for use in scripts or API calls.

Output is just the token with no extra formatting, suitable for:
  curl -H "Authorization: Bearer $(taufinity auth token)" ...`,
	RunE: runAuthToken,
}

var authElevateCmd = &cobra.Command{
	Use:   "elevate",
	Short: "Elevate CLI session via TOTP or a backup code (grants impersonation for 16h by default)",
	RunE:  runAuthElevate,
}

var authBackupCodesCmd = &cobra.Command{
	Use:   "backup-codes",
	Short: "Manage TOTP recovery backup codes",
	Long: `Backup codes are one-time-use recovery codes for when you can't reach your
authenticator device. Each was shown to you once, when you first set up TOTP.`,
}

var authBackupCodesStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show how many backup codes you have left",
	RunE:  runAuthBackupCodesStatus,
}

var authBackupCodesRegenerateCmd = &cobra.Command{
	Use:   "regenerate",
	Short: "Invalidate all backup codes and issue a fresh set",
	Long: `Wipes your entire backup-code set (used and unused) and issues 10 new ones,
printed once — save them somewhere safe, they cannot be shown again.

Requires a live TOTP code OR one of your existing backup codes as proof —
either works, so you can still regenerate even with no authenticator device
left, as long as you have at least one saved code.`,
	RunE: runAuthBackupCodesRegenerate,
}

var authElevateStatusCmd = &cobra.Command{
	Use:   "elevate-status",
	Short: "Show current CLI elevation status",
	RunE:  runAuthElevateStatus,
}

var authRevokeElevationCmd = &cobra.Command{
	Use:   "revoke-elevation",
	Short: "Revoke CLI elevation (server-side + local)",
	RunE:  runAuthRevokeElevation,
}

var elevationTTL string
var elevationBackupCode string

func init() {
	rootCmd.AddCommand(authCmd)
	authCmd.AddCommand(authLoginCmd)
	authCmd.AddCommand(authRevokeCmd)
	authCmd.AddCommand(authStatusCmd)
	authCmd.AddCommand(authTokenCmd)
	authCmd.AddCommand(authElevateCmd)
	authCmd.AddCommand(authElevateStatusCmd)
	authCmd.AddCommand(authRevokeElevationCmd)
	authCmd.AddCommand(authBackupCodesCmd)
	authBackupCodesCmd.AddCommand(authBackupCodesStatusCmd)
	authBackupCodesCmd.AddCommand(authBackupCodesRegenerateCmd)

	authRevokeCmd.Flags().BoolVar(&authRevokeAll, "all", false, "Revoke all CLI sessions (log out everywhere)")
	authElevateCmd.Flags().StringVar(&elevationTTL, "ttl", "16h", "Elevation TTL (e.g. 4h, 16h, 24h)")
	authElevateCmd.Flags().StringVar(&elevationBackupCode, "backup-code", "", "Use a backup code instead of a live TOTP code (skips the prompt)")
}

func runAuthElevate(cmd *cobra.Command, args []string) error {
	// Parse TTL
	ttlDur, err := time.ParseDuration(elevationTTL)
	if err != nil {
		return fmt.Errorf("invalid TTL %q: %w", elevationTTL, err)
	}
	ttlMin := int(ttlDur.Minutes())
	if ttlMin < 60 {
		ttlMin = 60
	}
	if ttlMin > 1440 {
		ttlMin = 1440
	}

	// --backup-code skips the TOTP prompt entirely — for when the
	// authenticator device isn't available.
	requestBody := map[string]interface{}{"ttl_minutes": ttlMin}
	if elevationBackupCode != "" {
		requestBody["backup_code"] = elevationBackupCode
	} else {
		fmt.Fprint(os.Stdout, "Verification code (or run with --backup-code if you don't have it): ")
		reader := bufio.NewReader(os.Stdin)
		code, _ := reader.ReadString('\n')
		requestBody["totp_code"] = strings.TrimSpace(code)
	}

	if !auth.HasCredentials() {
		return fmt.Errorf("not authenticated — run 'taufinity auth login' first")
	}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	resp, err := client.PostJSONWithAuth(context.Background(), "/api/auth/cli-elevate", requestBody)
	if err != nil {
		return fmt.Errorf("cli-elevate: %w", err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("elevation failed %d: %s", resp.StatusCode, string(resp.Body))
	}

	var result struct {
		Token                string    `json:"token"`
		SessionID            uint      `json:"session_id"`
		ExpiresAt            time.Time `json:"expires_at"`
		BackupCodesRemaining int       `json:"backup_codes_remaining"`
	}
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}

	if err := auth.SaveElevationToken(result.Token, result.SessionID, result.ExpiresAt); err != nil {
		return fmt.Errorf("save elevation token: %w", err)
	}

	fmt.Printf("Elevated for %s (until %s). Run 'taufinity auth elevate-status' to check.\n",
		elevationTTL, result.ExpiresAt.Local().Format("15:04"))
	if result.BackupCodesRemaining <= 2 {
		fmt.Printf("Warning: only %d backup codes left. Run 'taufinity auth backup-codes regenerate' to get a fresh set.\n",
			result.BackupCodesRemaining)
	}
	return nil
}

func runAuthBackupCodesStatus(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		return fmt.Errorf("not authenticated — run 'taufinity auth login' first")
	}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	resp, err := client.GetWithAuth(context.Background(), "/api/auth/backup-codes/status")
	if err != nil {
		return fmt.Errorf("backup-codes status: %w", err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("backup-codes status failed %d: %s", resp.StatusCode, string(resp.Body))
	}

	var result struct {
		Remaining   int `json:"remaining"`
		TotalIssued int `json:"total_issued"`
	}
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}

	fmt.Printf("%d of %d backup codes remaining.\n", result.Remaining, result.TotalIssued)
	if result.Remaining <= 2 {
		fmt.Println("Running low — run 'taufinity auth backup-codes regenerate' to get a fresh set.")
	}
	return nil
}

func runAuthBackupCodesRegenerate(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		return fmt.Errorf("not authenticated — run 'taufinity auth login' first")
	}

	fmt.Fprint(os.Stdout, "Verification code (live TOTP, or paste one of your existing backup codes): ")
	reader := bufio.NewReader(os.Stdin)
	input, _ := reader.ReadString('\n')
	input = strings.TrimSpace(input)

	field, value := backupCodeProofField(input)
	requestBody := map[string]interface{}{field: value}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	resp, err := client.PostJSONWithAuth(context.Background(), "/api/auth/backup-codes/regenerate", requestBody)
	if err != nil {
		return fmt.Errorf("backup-codes regenerate: %w", err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("regenerate failed %d: %s", resp.StatusCode, string(resp.Body))
	}

	var result struct {
		OK          bool     `json:"ok"`
		BackupCodes []string `json:"backup_codes"`
	}
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}

	fmt.Println("New backup codes (save these now — they will not be shown again):")
	for _, code := range result.BackupCodes {
		fmt.Println("  " + code)
	}
	return nil
}

func runAuthElevateStatus(cmd *cobra.Command, args []string) error {
	token, sessionID, expiresAt, err := auth.LoadElevationToken()
	if err != nil {
		return fmt.Errorf("load elevation token: %w", err)
	}
	if token == "" {
		fmt.Println("No active elevation. Run 'taufinity auth elevate' to elevate.")
		return nil
	}
	remaining := time.Until(expiresAt)
	if remaining <= 0 {
		fmt.Printf("Elevation expired at %s. Run 'taufinity auth elevate' to renew.\n",
			expiresAt.Local().Format("15:04"))
		return nil
	}
	fmt.Printf("Elevated — session %d, expires at %s (%s remaining).\n",
		sessionID, expiresAt.Local().Format("15:04"), remaining.Round(time.Minute))
	if remaining < 15*time.Minute {
		fmt.Fprintln(os.Stderr, "Warning: elevation expires soon. Run 'taufinity auth elevate' to renew.")
	}
	return nil
}

func runAuthRevokeElevation(cmd *cobra.Command, args []string) error {
	token, sessionID, _, err := auth.LoadElevationToken()
	if err != nil {
		return fmt.Errorf("load elevation token: %w", err)
	}
	legacy := false
	if token == "" {
		// An elevation saved by a CLI from before elevations were kept per
		// host is no longer used, but it can still be live on the server
		// that issued it: revoke it there too. Which server that was is not
		// recorded, so try this one and say so.
		token, sessionID, err = auth.LoadLegacyElevationToken()
		if err != nil {
			return fmt.Errorf("load elevation token: %w", err)
		}
		if token == "" {
			fmt.Println("No elevation token found.")
			return nil
		}
		legacy = true
		fmt.Fprintf(os.Stderr, "Found an elevation saved by an older CLI (server not recorded); revoking it on %s.\n", GetAPIURL())
	}

	// Revoke server-side first using the elevation token as bearer
	// (DELETE /api/auth/cli-elevate/{id}).
	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())
	client.SetAuth(token)

	resp, err := client.DeleteWithAuth(context.Background(),
		fmt.Sprintf("/api/auth/cli-elevate/%d", sessionID))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: server-side revoke failed: %v; local token NOT removed.\n", err)
		return fmt.Errorf("server-side revoke failed, local token kept")
	}
	if resp.StatusCode != 204 && resp.StatusCode != 200 {
		if legacy && (resp.StatusCode == 401 || resp.StatusCode == 404) {
			fmt.Fprintln(os.Stderr, "This server did not issue that elevation. If it came from staging, run: taufinity --env staging auth revoke-elevation")
		}
		fmt.Fprintf(os.Stderr, "Warning: server returned %d: %s; local token NOT removed.\n",
			resp.StatusCode, string(resp.Body))
		return fmt.Errorf("server revoke returned %d", resp.StatusCode)
	}

	// Remove local token only after server confirms.
	remove := auth.RemoveElevationToken
	if legacy {
		remove = auth.RemoveLegacyElevationToken
	}
	if err := remove(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to remove local elevation token: %v\n", err)
	}
	fmt.Println("Elevation revoked.")
	return nil
}

// DeviceCodeResponse matches the API response.
type DeviceCodeResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// DeviceCodeStatusResponse matches the API response.
type DeviceCodeStatusResponse struct {
	Status           string     `json:"status"`
	AccessToken      string     `json:"access_token,omitempty"`
	RefreshToken     string     `json:"refresh_token,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	Email            string     `json:"email,omitempty"`
	OrganizationName string     `json:"organization_name,omitempty"`
}

func runAuthLogin(cmd *cobra.Command, args []string) error {
	// Check if already logged in. The existing session is kept until the new
	// one is saved (an atomic replace), so a login that fails or is abandoned,
	// e.g. because the server is unreachable, leaves you logged in.
	if auth.HasCredentials() {
		creds, err := auth.LoadCredentials()
		if err == nil {
			if !creds.IsExpired() {
				Print("Already logged in as %s, re-authenticating...\n", creds.Email)
			} else {
				Print("Session expired, re-authenticating...\n")
			}
		}
	}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	// Request device code
	Print("Requesting device code...\n")
	resp, err := client.PostJSON(context.Background(), "/api/cli/device/code", map[string]string{
		"client_id": "taufinity-cli",
	})
	if err != nil {
		return fmt.Errorf("request device code: %w", err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("request device code: %s", string(resp.Body))
	}

	var deviceResp DeviceCodeResponse
	if err := resp.DecodeJSON(&deviceResp); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	// Display instructions
	Print("\nTo authenticate, visit:\n")
	Print("  %s\n\n", deviceResp.VerificationURI)
	Print("And enter this code:\n\n")
	Print("  %s\n\n", deviceResp.UserCode)

	// Try to open browser
	if !IsQuiet() {
		if err := browser.OpenURL(deviceResp.VerificationURI + "?code=" + deviceResp.UserCode); err != nil {
			Print("(Could not open browser automatically)\n")
		}
	}

	// Poll for approval
	Print("Waiting for approval...")

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(deviceResp.ExpiresIn)*time.Second)
	defer cancel()

	// Add 1 second buffer to avoid rate limiting from timing jitter
	interval := time.Duration(deviceResp.Interval+1) * time.Second
	if interval < 5*time.Second {
		interval = 6 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			Print("\n")
			reportAuthFailure("auth_timeout", "authorization timed out")
			return fmt.Errorf("authorization timed out")
		case <-ticker.C:
			status, err := pollDeviceStatus(client, deviceResp.DeviceCode)
			if err != nil {
				Print("\n")
				return err
			}

			switch status.Status {
			case "approved":
				Print("\n\nAuthenticated successfully!\n")

				// Save credentials
				creds := &auth.Credentials{
					AccessToken:      status.AccessToken,
					RefreshToken:     status.RefreshToken,
					Email:            status.Email,
					OrganizationName: status.OrganizationName,
				}
				creds.BindTo(GetAPIURL())
				if status.ExpiresAt != nil {
					creds.AccessTokenExpiresAt = *status.ExpiresAt
					creds.ExpiresAt = *status.ExpiresAt
				} else {
					// Server mints a short-lived (1h) CLI access token.
					creds.AccessTokenExpiresAt = time.Now().Add(time.Hour)
					creds.ExpiresAt = creds.AccessTokenExpiresAt
				}

				if err := creds.Save(); err != nil {
					return fmt.Errorf("save credentials: %w", err)
				}

				if status.OrganizationName != "" {
					Print("Logged in as: %s (%s)\n", status.Email, status.OrganizationName)
				} else {
					Print("Logged in as: %s\n", status.Email)
				}
				if !IsQuiet() {
					if orgs, _, oerr := fetchOrgs(context.Background(), client); oerr == nil {
						reportLoginOrg(os.Stdout, orgs, status.OrganizationName)
					}
				}
				return nil

			case "denied":
				Print("\n")
				reportAuthFailure("auth_denied", "authorization denied")
				return fmt.Errorf("authorization denied")

			case "expired":
				Print("\n")
				reportAuthFailure("device_code_expired", "device code expired")
				return fmt.Errorf("device code expired")

			case "pending":
				Print(".")
				continue

			default:
				Print("\n")
				return fmt.Errorf("unexpected status: %s", status.Status)
			}
		}
	}
}

func pollDeviceStatus(client *api.Client, deviceCode string) (*DeviceCodeStatusResponse, error) {
	resp, err := client.Get(context.Background(), "/api/cli/device/code/"+deviceCode+"/status")
	if err != nil {
		return nil, fmt.Errorf("poll status: %w", err)
	}
	if !resp.IsSuccess() {
		return nil, fmt.Errorf("poll status: %s", string(resp.Body))
	}

	var status DeviceCodeStatusResponse
	if err := resp.DecodeJSON(&status); err != nil {
		return nil, fmt.Errorf("decode status: %w", err)
	}

	return &status, nil
}

func runAuthRevoke(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		Print("Not logged in.\n")
		return nil
	}

	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	if authRevokeAll {
		// Authenticated "log out everywhere": revokes every CLI session for the
		// user. getToken auto-refreshes a near-expired access token first.
		if err := client.RevokeAllRefreshTokens(); err != nil {
			Print("Warning: could not revoke all sessions server-side: %v\n", err)
		} else {
			Print("Revoked all CLI sessions.\n")
		}
	} else if creds, err := auth.LoadCredentials(); err == nil && creds.HasRefreshToken() {
		// Best-effort single-session revoke; works even with an expired access
		// token since the refresh token travels in the body.
		_ = client.RevokeRefreshToken(creds.RefreshToken)
	}

	if err := auth.DeleteCredentials(); err != nil {
		return fmt.Errorf("revoke credentials: %w", err)
	}

	Print("Credentials revoked. You are now logged out.\n")
	return nil
}

// printAccessStatus says, for a server in the Cloudflare Access table,
// whether a service token is in use and where it
// came from. It never prints the token. Silent for a plain server. Reports
// false when the server needs a token and none could be had, already explained.
func printAccessStatus(apiURL string) (ok bool) {
	u, err := url.Parse(apiURL)
	if err != nil {
		return true
	}
	host := u.Hostname()
	res := cfaccess.Default()
	inUse, src, fetchErr := res.Status(host)
	if !inUse && !cfaccess.IsAutoHost(host) {
		return true
	}
	Print("Server: %s\n", apiURL)
	if !inUse {
		Print("Cloudflare Access: no service token available: %v\n", fetchErr)
		Print("  Fix: gcloud auth login, or set CF_ACCESS_CLIENT_ID and CF_ACCESS_CLIENT_SECRET.\n")
		return false
	}
	from := src.String()
	if src == cfaccess.SourceCache || src == cfaccess.SourceGcloud {
		if p := res.CachePath(host); p != "" {
			from += ", cached in " + p
		}
	}
	Print("Cloudflare Access: service token in use, from %s\n", from)
	return true
}

func runAuthStatus(cmd *cobra.Command, args []string) error {
	accessOK := printAccessStatus(GetAPIURL())

	if !auth.HasCredentials() {
		if u := GetAPIURL(); u != "" && u != DefaultAPIURL {
			// Sessions are per server; say which one this is about.
			Print("Not logged in to %s.\n", u)
		} else {
			Print("Not logged in.\n")
		}
		Print("Run 'taufinity%s auth login' to authenticate.\n", serverFlagHint())
		return nil
	}

	creds, err := auth.LoadCredentials()
	if err != nil {
		return fmt.Errorf("load credentials: %w", err)
	}

	// An expired access token with a refresh token is renewed by the validate
	// call below; only a session that cannot be renewed is reported Expired.
	if creds.IsExpired() && !creds.HasRefreshToken() {
		Print("Status: Expired\n")
		Print("Email: %s\n", creds.Email)
		if creds.OrganizationName != "" {
			Print("Organization: %s\n", creds.OrganizationName)
		}
		Print("Expired: %s\n", creds.ExpiresAt.Format(time.RFC3339))
		Print("\nRun 'taufinity auth login' to re-authenticate.\n")
		return nil
	}

	// Validate with server
	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())
	resp, err := client.PostJSONWithAuth(context.Background(), "/api/cli/token/validate", nil)
	if err != nil {
		// Not reaching the app at all (Cloudflare Access, a proxy error page)
		// says nothing about the session; report that instead of "Invalid".
		var nonJSON *jsonresp.NonJSONError
		if be := cfaccess.AsBlocked(err); be != nil {
			if !accessOK && !be.TokenSent {
				// The reason and the fix are printed above already.
				return fmt.Errorf("could not reach %s: no Cloudflare Access service token", be.Host)
			}
			return be
		} else if errors.As(err, &nonJSON) {
			return err
		} else if !api.SessionEnded(err) {
			// A network error or a renewal that failed for a transient reason
			// says nothing about the session either; the credentials are kept.
			return err
		}
		// The session cannot be renewed: the refresh token was rejected (the
		// credentials are cleared) or none is stored.
		Print("Status: Invalid\n")
		Print("Email: %s\n", creds.Email)
		if creds.OrganizationName != "" {
			Print("Organization: %s\n", creds.OrganizationName)
		}
		Print("\nSession is no longer valid. Run 'taufinity%s auth login' to re-authenticate.\n", serverFlagHint())
		return nil
	}

	if !resp.IsSuccess() {
		// A 401 here survived one renewal and retry (see api.Client.authed).
		Print("Status: Invalid\n")
		Print("Email: %s\n", creds.Email)
		Print("\nSession rejected by server. Run 'taufinity%s auth login' to re-authenticate.\n", serverFlagHint())
		return nil
	}

	// The validate call may have renewed the session; show the stored values.
	if fresh, lerr := auth.LoadCredentials(); lerr == nil {
		creds = fresh
	}
	Print("Status: Authenticated\n")
	Print("Email: %s\n", creds.Email)
	if creds.OrganizationName != "" {
		Print("Organization: %s\n", creds.OrganizationName)
	}
	// Organization above is the org the login landed on. When an org is
	// pinned, org-scoped commands and the MCP bridge use that one instead,
	// and saying only the login org would name the wrong target.
	if org, src := GetOrg(), orgSource(); org != "" {
		Print("Default org: %s (%s)\n", org, src)
	}
	expires := creds.AccessTokenExpiresAt
	if expires.IsZero() {
		expires = creds.ExpiresAt
	}
	Print("Expires: %s\n", expires.Format(time.RFC3339))
	return nil
}

func runAuthToken(cmd *cobra.Command, args []string) error {
	if !auth.HasCredentials() {
		return fmt.Errorf("not authenticated - run 'taufinity auth login' first")
	}

	// Route through the client's renewing token path, checked with the server,
	// so a near-expiry access token, or one the server refuses before its local
	// expiry (a rotated signing key), is renewed (and rotated) before it is
	// handed out. With a 1h access token, reading the stored token directly
	// would frequently emit a stale or expired value into scripts.
	client := api.New(GetAPIURL())
	client.SetDebug(IsDebug())

	token, err := client.ValidatedToken(context.Background())
	if err != nil {
		return err
	}

	fmt.Println(token)
	return nil
}

// backupCodeProofField decides which request field a pasted proof code
// belongs in: a live TOTP code is 6 digits; a backup code is formatted
// "xxxxxxxx-xxxxxxxx" (17 chars including the dash). Length-based dispatch is
// good enough to pick the right field without asking the user to specify
// which kind they're entering. Strips internal spaces first — some
// authenticator apps display a TOTP code grouped as "123 456", and passing
// that through unstripped would misfire the length check. Extracted as a
// pure function so the dispatch logic is unit-testable without stdin
// plumbing.
func backupCodeProofField(input string) (field, value string) {
	cleaned := strings.ReplaceAll(input, " ", "")
	if len(cleaned) > 6 {
		return "backup_code", cleaned
	}
	return "totp_code", cleaned
}

// reportAuthFailure reports an auth failure event to telemetry, attaching the
// stored email when the CLI is already authenticated (e.g. token refresh failure).
func reportAuthFailure(code, message string) {
	e := telemetry.Event{
		EventType:    "auth.failure",
		ErrorCode:    code,
		ErrorMessage: message,
	}
	if creds, err := auth.LoadCredentials(); err == nil {
		e.Email = creds.Email
	}
	telemetry.Report(e)
}

// serverFlagHint returns the flag that reproduces the current target in a
// suggested command: " --env staging" for staging, " --api-url X" for any
// other non-production server, "" for production.
func serverFlagHint() string {
	switch u := GetAPIURL(); {
	case u == "" || u == DefaultAPIURL:
		return ""
	case u == StagingAPIURL:
		return " --env staging"
	default:
		return " --api-url " + u
	}
}
