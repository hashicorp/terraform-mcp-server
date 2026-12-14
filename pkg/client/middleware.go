// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-tfe"
	"github.com/hashicorp/terraform-mcp-server/pkg/utils"
	log "github.com/sirupsen/logrus"
)

const OrganizationAllowlistEnv = "MCP_ORGANIZATION_ALLOWLIST"

// RequireTokenEnv turns on RequireTerraformTokenMiddleware when set to "true".
const RequireTokenEnv = "MCP_REQUIRE_TOKEN"

const (
	// RemoteIPMethodEnv selects how the client IP is sourced for X-Forwarded-For.
	// The valid values are: "RemoteAddr" (default), "X-Real-IP", "X-Forwarded-For".
	RemoteIPMethodEnv = "MCP_REMOTE_IP_METHOD"

	// XFFTrustedHopsEnv is how many trusted proxies sit in front of the server,
	// so 1 if it's just a load balancer. Only used with the X-Forwarded-For method.
	XFFTrustedHopsEnv = "MCP_XFF_TRUSTED_HOPS"

	RemoteIPMethodRemoteAddr = "RemoteAddr"
	RemoteIPMethodXRealIP    = "X-Real-IP"
	RemoteIPMethodXFF        = "X-Forwarded-For"
)

var ErrMalformedOrganizationAllowlist = errors.New("malformed organization allowlist")

// CORSConfig holds CORS configuration
type CORSConfig struct {
	AllowedOrigins []string
	Mode           string // "strict", "development", "disabled"
}

// ParseOrganizationAllowlistCSV parses a CSV list of HCP Terraform organization names.
func ParseOrganizationAllowlistCSV(allowlistCSV string) ([]string, error) {
	var allowlist []string
	for _, organizationName := range strings.Split(allowlistCSV, ",") {
		organizationName = strings.TrimSpace(organizationName)
		if organizationName != "" {
			allowlist = append(allowlist, strings.ToLower(organizationName))
		}
	}
	if len(allowlist) == 0 {
		return nil, ErrMalformedOrganizationAllowlist
	}
	return allowlist, nil
}

// LoadCORSConfigFromEnv loads CORS configuration from environment variables
func LoadCORSConfigFromEnv() CORSConfig {
	originsStr := os.Getenv("MCP_ALLOWED_ORIGINS")
	mode := os.Getenv("MCP_CORS_MODE")

	// Default to strict mode if not specified
	if mode == "" {
		mode = "strict"
	}

	var origins []string
	if originsStr != "" {
		origins = strings.Split(originsStr, ",")
		// Trim spaces
		for i := range origins {
			origins[i] = strings.TrimSpace(origins[i])
		}
	}

	return CORSConfig{
		AllowedOrigins: origins,
		Mode:           mode,
	}
}

// isOriginAllowed checks if the given origin is allowed based on the configuration
func isOriginAllowed(origin string, allowedOrigins []string, mode string) bool {
	// If mode is disabled, allow all origins
	if mode == "disabled" {
		return true
	}

	// Check if origin is in the allowed list
	for _, allowed := range allowedOrigins {
		if origin == allowed {
			return true
		}
	}

	// In development mode, also allow localhost origins
	if mode == "development" {
		if strings.HasPrefix(origin, "http://localhost:") ||
			strings.HasPrefix(origin, "https://localhost:") ||
			strings.HasPrefix(origin, "http://127.0.0.1:") ||
			strings.HasPrefix(origin, "https://127.0.0.1:") ||
			strings.HasPrefix(origin, "http://[::1]:") ||
			strings.HasPrefix(origin, "https://[::1]:") {
			return true
		}
	}

	return false
}

// securityHandler wraps the StreamableHTTP handler with origin validation
type securityHandler struct {
	handler        http.Handler
	allowedOrigins []string
	corsMode       string
	logger         *log.Logger
}

// ServeHTTP implements the http.Handler interface
func (h *securityHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Validate Origin header
	origin := r.Header.Get("Origin")
	if origin != "" {
		if !isOriginAllowed(origin, h.allowedOrigins, h.corsMode) {
			h.logger.Warnf("Rejected request from unauthorized origin: %s (CORS mode: %s)", origin, h.corsMode)
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}

		// Log allowed origins at debug level to avoid too much noise in production
		h.logger.Debugf("Allowed request from origin: %s", origin)

		// If we have a valid origin, add CORS headers
		w.Header().Set("Access-Control-Max-Age", "3600")
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Mcp-Session-Id, Authorization")
	}

	// Handle OPTIONS requests for CORS preflight
	if r.Method == http.MethodOptions {
		h.logger.Debugf("Handling OPTIONS preflight request from origin: %s", origin)
		w.WriteHeader(http.StatusOK)
		return
	}

	// If origin is valid or not present, delegate to the wrapped handler
	h.handler.ServeHTTP(w, r)
}

// NewSecurityHandler creates a new security handler
func NewSecurityHandler(handler http.Handler, allowedOrigins []string, corsMode string, logger *log.Logger) http.Handler {
	return &securityHandler{
		handler:        handler,
		allowedOrigins: allowedOrigins,
		corsMode:       corsMode,
		logger:         logger,
	}
}

// tokenValidationTimeout is how long we wait on HCPT to check a token. every
// request hits this, so if HCPT is slow or down we fail fast instead of
// leaving the request hanging
var tokenValidationTimeout = 15 * time.Second

type organizationLister interface {
	List(ctx context.Context, options *tfe.OrganizationListOptions) (*tfe.OrganizationList, error)
}

// OrganizationAllowlistMiddleware rejects HTTP requests whose bearer token cannot access an allowlisted organization.
func OrganizationAllowlistMiddleware(allowlist []string, logger *log.Logger) func(http.Handler) http.Handler {
	allowedOrganizations := make(map[string]struct{}, len(allowlist))
	for _, organizationName := range allowlist {
		organizationName = strings.TrimSpace(strings.ToLower(organizationName))
		if organizationName != "" {
			allowedOrganizations[organizationName] = struct{}{}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if len(allowedOrganizations) == 0 {
				next.ServeHTTP(w, r)
				return
			}

			if r.Header.Get(TerraformAddress) != "" || r.URL.Query().Get(TerraformAddress) != "" {
				if logger != nil {
					logger.Warn("Rejecting request: Terraform address cannot be specified via header or query parameter")
				}
				http.Error(w, "Cannot specify Terraform address via header or query parameter", http.StatusForbidden)
				return
			}

			token := strings.TrimSpace(getTokenFromAuthHeader(r))
			if token == "" {
				LogSecurityEvent(r.Context(), logger, SecurityEvent{
					Event:  SecurityEventMissingToken,
					Reason: "organization allowlist requires Authorization bearer token",
				})
				http.Error(w, "Authorization bearer token is required", http.StatusUnauthorized)
				return
			}

			ctx, cancel := context.WithTimeout(r.Context(), tokenValidationTimeout)
			defer cancel()

			lister, err := organizationListerForRequest(ctx, token, logger)
			if writeBreakerOpen(w, err) {
				return
			}
			if err != nil {
				logger.WithError(err).Error("Failed to initialize organization allowlist client")
				http.Error(w, "Failed to validate organization allowlist", http.StatusBadGateway)
				return
			}

			allowed, err := tokenHasAllowedOrganization(ctx, lister, allowedOrganizations)
			if writeBreakerOpen(w, err) {
				return
			}
			if err != nil {
				if errors.Is(err, tfe.ErrUnauthorized) {
					LogSecurityEvent(r.Context(), logger, SecurityEvent{
						Event:  SecurityEventInvalidToken,
						Reason: "Terraform token is unauthorized",
					})
					http.Error(w, "Terraform token is unauthorized", http.StatusUnauthorized)
					return
				}
				logger.WithError(err).Error("Failed to validate organization membership for supplied authorization token")
				http.Error(w, "Failed to validate organization membership for supplied authorization token", http.StatusBadGateway)
				return
			}
			if !allowed {
				LogSecurityEvent(r.Context(), logger, SecurityEvent{
					Event:  SecurityEventOrganizationNotAllowed,
					Reason: "token does not have access to any organizations allowed by this server",
				})
				http.Error(w, "Supplied authorization token does not have access to any organizations allowed by this server", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r.WithContext(withVerifiedToken(r.Context(), token)))
		})
	}
}

// RequireTerraformTokenMiddleware rejects requests without a valid Authorization
// bearer token when MCP_REQUIRE_TOKEN is true. The token is checked against
// HCP Terraform by listing organizations, the same call the organization
// allowlist makes, so junk tokens are rejected and user, team and organization
// tokens all work. It keeps tokenless clients off the hosted server once the
// organization allowlist is removed.
func RequireTerraformTokenMiddleware(logger *log.Logger) func(http.Handler) http.Handler {
	required := utils.GetEnv(RequireTokenEnv, "") == "true"
	return func(next http.Handler) http.Handler {
		if !required {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := strings.TrimSpace(getTokenFromAuthHeader(r))
			if token == "" {
				LogSecurityEvent(r.Context(), logger, SecurityEvent{
					Event:  SecurityEventMissingToken,
					Reason: "Authorization bearer token is required",
				})
				http.Error(w, "Authorization bearer token is required", http.StatusUnauthorized)
				return
			}

			ctx, cancel := context.WithTimeout(r.Context(), tokenValidationTimeout)
			defer cancel()

			lister, err := organizationListerForRequest(ctx, token, logger)
			if writeBreakerOpen(w, err) {
				return
			}
			if err != nil {
				if logger != nil {
					logger.WithError(err).Error("Failed to initialize token validation client")
				}
				http.Error(w, "Failed to validate Terraform token", http.StatusBadGateway)
				return
			}
			if _, err := lister.List(ctx, &tfe.OrganizationListOptions{
				ListOptions: tfe.ListOptions{PageSize: 1},
			}); err != nil {
				if writeBreakerOpen(w, err) {
					return
				}
				if errors.Is(err, tfe.ErrUnauthorized) {
					LogSecurityEvent(r.Context(), logger, SecurityEvent{
						Event:  SecurityEventInvalidToken,
						Reason: "Terraform token is unauthorized",
					})
					http.Error(w, "Terraform token is unauthorized", http.StatusUnauthorized)
					return
				}
				if logger != nil {
					logger.WithError(err).Error("Failed to validate Terraform token")
				}
				http.Error(w, "Failed to validate Terraform token", http.StatusBadGateway)
				return
			}

			next.ServeHTTP(w, r.WithContext(withVerifiedToken(r.Context(), token)))
		})
	}
}

// verifiedTokenKey holds the token that RequireTerraformTokenMiddleware or the
// organization allowlist checked against HCP Terraform. Anything else in the
// request is whatever the client sent, so only this one can be trusted to say
// who the client is
type verifiedTokenKey struct{}

func withVerifiedToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, verifiedTokenKey{}, token)
}

func verifiedToken(ctx context.Context) string {
	token, _ := ctx.Value(verifiedTokenKey{}).(string)
	return token
}

// writeBreakerOpen returns a 503 with Retry-After when the TFE breaker is open,
// so the client knows HCPT is down and when to try again instead of getting a
// generic 502. returns false for any other error
func writeBreakerOpen(w http.ResponseWriter, err error) bool {
	var open *BreakerOpenError
	if !errors.As(err, &open) {
		return false
	}
	seconds := max(1, int(open.RetryAfter.Round(time.Second)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	http.Error(w, "The Terraform API is unavailable right now, try again later", http.StatusServiceUnavailable)
	return true
}

var organizationListerForRequest = func(ctx context.Context, token string, logger *log.Logger) (organizationLister, error) {
	terraformAddress := utils.GetEnv(TerraformAddress, DefaultTerraformAddress)
	clientIP, _ := ctx.Value(contextKey(ClientIPKey)).(string)
	tfeClient, err := NewTfeClientForToken(terraformAddress, parseTerraformSkipTLSVerify(ctx), token, clientIP, logger)
	if err != nil {
		return nil, err
	}
	return tfeClient.Organizations, nil
}

func tokenHasAllowedOrganization(ctx context.Context, lister organizationLister, allowedOrganizations map[string]struct{}) (bool, error) {
	pageNumber := 1
	for {
		orgs, err := lister.List(ctx, &tfe.OrganizationListOptions{
			ListOptions: tfe.ListOptions{
				PageNumber: pageNumber,
				PageSize:   100,
			},
		})
		if err != nil {
			return false, err
		}
		if orgs == nil {
			return false, nil
		}

		for _, org := range orgs.Items {
			if org == nil {
				continue
			}
			if _, ok := allowedOrganizations[strings.ToLower(org.Name)]; ok {
				return true, nil
			}
		}

		if orgs.Pagination == nil || orgs.NextPage == 0 {
			return false, nil
		}
		pageNumber = orgs.NextPage
	}
}

// getTokenFromAuthHeader extracts token from Authorization Bearer header
func getTokenFromAuthHeader(r *http.Request) string {
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	}
	return ""
}

// TerraformContextMiddleware adds Terraform-related header values to the request context
// This middleware extracts Terraform configuration from HTTP headers, query parameters,
// or environment variables and adds them to the request context for use by MCP tools
func TerraformContextMiddleware(logger *log.Logger) func(http.Handler) http.Handler {
	clientIPCfg := LoadClientIPConfigFromEnv()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Every request gets its own request id. It goes out as X-Request-Id on
			// our calls to HCPT, TFE and the registry, and back to the client, so we
			// can match up a request on both sides. We always make our own and don't
			// use one the client sends.
			requestID := NewRequestID()
			ctx := WithRequestID(r.Context(), requestID)
			w.Header().Set(RequestIDHeader, requestID)

			// TFE_ADDRESS is never sourced from the client in streamable-http mode.
			// Allowing a client to set the address via header or query parameter would
			// let it redirect requests (and the Authorization token) to an arbitrary
			// server. We Reject those attempts and source the address via server-side only.
			if r.Header.Get(TerraformAddress) != "" || r.URL.Query().Get(TerraformAddress) != "" {
				logger.Warn("Rejecting request: Terraform address cannot be specified via header or query parameter")
				http.Error(w, "Cannot specify Terraform address via header or query parameter", http.StatusForbidden)
				return
			}
			terraformAddress := utils.GetEnv(TerraformAddress, DefaultTerraformAddress)
			ctx = context.WithValue(ctx, contextKey(TerraformAddress), terraformAddress)
			if logger != nil {
				logger.Debug("Terraform address configured server-side")
			}

			// TFE_SKIP_TLS_VERIFY is a server setting like TFE_ADDRESS, so it only comes
			// from env. If a client could set it, they could turn off cert checks on the
			// server's calls to HCP Terraform.
			if r.Header.Get(TerraformSkipTLSVerify) != "" || r.URL.Query().Get(TerraformSkipTLSVerify) != "" {
				if logger != nil {
					logger.Warn("Ignoring TFE_SKIP_TLS_VERIFY sent by the client, it can only be set on the server")
				}
			}
			ctx = context.WithValue(ctx, contextKey(TerraformSkipTLSVerify), utils.GetEnv(TerraformSkipTLSVerify, ""))

			// The token is the only value that can come from the client.
			clientHeaders := []string{TerraformToken}
			for _, header := range clientHeaders {
				var headerValue string

				// The allowlist validates the Authorization bearer token, so it must
				// also be the token used for downstream Terraform API requests.
				if header == TerraformToken {
					headerValue = getTokenFromAuthHeader(r)
				}

				if headerValue == "" {
					headerValue = r.Header.Get(header)
				}

				if headerValue == "" {
					headerValue = r.URL.Query().Get(header)

					if header == TerraformToken && headerValue != "" {
						logger.Info(fmt.Sprintf("Terraform token was provided in query parameters by client %v, terminating request", r.RemoteAddr))
						http.Error(w, "Terraform token should not be provided in query parameters for security reasons, use the Authorization header", http.StatusBadRequest)
						return
					}
				}

				if headerValue == "" {
					headerValue = utils.GetEnv(header, "")
				}

				// Add to context using the header name as key
				ctx = context.WithValue(ctx, contextKey(header), headerValue)

				// Log the source of the configuration (without exposing sensitive values)
				if header == TerraformToken && headerValue != "" {
					logger.Debug("Terraform token provided via request context")
				}
			}

			// The client IP always goes in the security event logs. It's only sent
			// to HCP Terraform as X-Forwarded-For when forwarding is turned on.
			clientIP := getClientIP(r, clientIPCfg)
			if clientIP != "" {
				ctx = context.WithValue(ctx, securityClientIPKey, clientIP)
			}
			if utils.GetEnv(ForwardClientIP, "") == "true" && clientIP != "" {
				ctx = context.WithValue(ctx, contextKey(ClientIPKey), clientIP)
				logger.Debugf("Client IP captured for forwarding (method=%s): %s", clientIPCfg.Method, clientIP)
			}
			// Call the next handler with the enriched context
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ClientIPConfig controls how the client IP is sourced for forwarding.
type ClientIPConfig struct {
	// The Method is one of the RemoteIPMethod consts. It defaults to RemoteAddr.
	Method string
	// TrustedHops is the number of trusted proxies in front of the server.
	// Only used when the selected method is X-Forwarded-For.
	TrustedHops int
}

// The LoadClientIPConfigFromEnv reads the client-IP sourcing config from the env.
// The default is RemoteAddr, which trusts only the direct connection.
func LoadClientIPConfigFromEnv() ClientIPConfig {
	method := strings.TrimSpace(os.Getenv(RemoteIPMethodEnv))
	switch method {
	case RemoteIPMethodXRealIP, RemoteIPMethodXFF, RemoteIPMethodRemoteAddr:
	default:
		method = RemoteIPMethodRemoteAddr
	}

	hops := 0
	if raw := strings.TrimSpace(os.Getenv(XFFTrustedHopsEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			hops = n
		}
	}

	return ClientIPConfig{Method: method, TrustedHops: hops}
}

// The getClientIP returns the client IP from the request based on the cfg. It returns a
// validated IP str, or "" if none could be determined.
//
// RemoteAddr (the default) trusts only the direct TCP peer. X-Real-IP and
// X-Forwarded-For are opt-in, since those headers are client-supplied and can be
// spoofed unless a trusted proxy sets them.
func getClientIP(r *http.Request, cfg ClientIPConfig) string {
	switch cfg.Method {
	case RemoteIPMethodXRealIP:
		if ip := parseIP(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
		return remoteAddrIP(r)

	case RemoteIPMethodXFF:
		// Using Values instead of Get so we read every X-Forwarded-For line. Get only
		// returns the first one, which could be a line the client sent itself.
		if ip := ipFromXFF(r.Header.Values("X-Forwarded-For"), cfg.TrustedHops); ip != "" {
			return ip
		}
		return remoteAddrIP(r)

	default: // RemoteIPMethodRemoteAddr
		return remoteAddrIP(r)
	}
}

// remoteAddrIP returns the validated IP from r.RemoteAddr, it handles >  IPv4, IPv6,
// and addresses with or without a port.
func remoteAddrIP(r *http.Request) string {
	addr := r.RemoteAddr
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return parseIP(host)
	}
	return parseIP(addr)
}

// ipFromXFF returns the client IP from the X-Forwarded-For header values.
//
// Each proxy adds the IP it got the request from, not its own IP. So with hops
// trusted proxies in front of us, the client IP is the hops-th entry from the
// right. Anything further left came from the client and can be faked. If there
// are multiple header lines they get joined in order first.
//
//	hops=1, "198.51.100.7"                    -> "198.51.100.7"
//	hops=1, "1.2.3.4, 198.51.100.7"           -> "198.51.100.7" (1.2.3.4 came from the client)
//	hops=2, "1.2.3.4, 198.51.100.7, 10.0.0.5" -> "198.51.100.7"
//
// Returns "" when there's no header, hops is 0 or less, there are fewer
// entries than hops, or the entry isn't a valid IP.
func ipFromXFF(values []string, hops int) string {
	if len(values) == 0 || hops <= 0 {
		return ""
	}
	var parts []string
	for _, value := range values {
		parts = append(parts, strings.Split(value, ",")...)
	}
	idx := len(parts) - hops
	if idx < 0 {
		return ""
	}
	return parseIP(parts[idx])
}

func parseIP(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return ""
	}
	return ip.String()
}
