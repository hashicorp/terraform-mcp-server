// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"
	"golang.org/x/time/rate"
)

// RateLimitConfig holds rate limiting configuration
type RateLimitConfig struct {
	GlobalLimit     rate.Limit // Global requests per second
	GlobalBurst     int        // Global burst capacity
	PerSessionLimit rate.Limit // Per-session requests per second
	PerSessionBurst int        // Per-session burst capacity
}

// DefaultRateLimitConfig returns a sensible default configuration
func DefaultRateLimitConfig() RateLimitConfig {
	return RateLimitConfig{
		GlobalLimit:     rate.Every(time.Second / 10), // 10 requests per second
		GlobalBurst:     20,
		PerSessionLimit: rate.Every(time.Second / 5), // 5 requests per second per session
		PerSessionBurst: 10,
	}
}

// LoadRateLimitConfigFromEnv loads rate limiting configuration from environment variables
func LoadRateLimitConfigFromEnv() RateLimitConfig {
	config := DefaultRateLimitConfig()

	// Global rate limiting (format: "rps:burst")
	if globalLimit := os.Getenv("MCP_RATE_LIMIT_GLOBAL"); globalLimit != "" {
		if rps, burst := parseRateLimit(globalLimit); rps > 0 && burst > 0 {
			config.GlobalLimit = rate.Limit(rps)
			config.GlobalBurst = burst
			log.Infof("Global rate limit set to %f rps with burst %d", rps, burst)
		} else {
			log.Warnf("Invalid MCP_RATE_LIMIT_GLOBAL format, using default %f rps with burst %d", config.GlobalLimit, config.GlobalBurst)
		}
	}

	// Per-session rate limiting (format: "rps:burst")
	if sessionLimit := os.Getenv("MCP_RATE_LIMIT_SESSION"); sessionLimit != "" {
		if rps, burst := parseRateLimit(sessionLimit); rps > 0 && burst > 0 {
			config.PerSessionLimit = rate.Limit(rps)
			config.PerSessionBurst = burst
			log.Infof("Per-session rate limit set to %f rps with burst %d", rps, burst)
		} else {
			log.Warnf("Invalid MCP_RATE_LIMIT_SESSION format, using default %f rps with burst %d", config.PerSessionLimit, config.PerSessionBurst)
		}
	}

	return config
}

// parseRateLimit parses "rps:burst" format
func parseRateLimit(limit string) (float64, int) {
	parts := strings.Split(limit, ":")
	if len(parts) != 2 {
		return 0, 0
	}

	rps, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	burst, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))

	if err1 != nil || err2 != nil {
		return 0, 0
	}

	return rps, burst
}

// RateLimitMiddleware creates a comprehensive rate limiting middleware
type RateLimitMiddleware struct {
	config          RateLimitConfig
	globalLimiter   *rate.Limiter
	sessionLimiters map[string]*rate.Limiter
	mu              sync.RWMutex
	logger          *log.Logger

	// clientLimiters are the per-client limits for stateless requests, since
	// there's no session to key on. We never find out when a stateless client
	// is done, so idle ones get dropped instead. They have their own lock so
	// stateless calls don't wait on the session limiters
	clientMu       sync.Mutex
	clientLimiters map[string]*clientLimiter
	clientIdleTTL  time.Duration
	lastSweep      time.Time
	now            func() time.Time
}

// maxClientLimiters caps how many client limiters are kept at once.
const maxClientLimiters = 10000

type clientLimiter struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// NewRateLimitMiddleware creates a new rate limiting middleware
func NewRateLimitMiddleware(config RateLimitConfig, logger *log.Logger) *RateLimitMiddleware {
	return &RateLimitMiddleware{
		config:          config,
		globalLimiter:   rate.NewLimiter(config.GlobalLimit, config.GlobalBurst),
		sessionLimiters: make(map[string]*rate.Limiter),
		logger:          logger,
		clientLimiters:  make(map[string]*clientLimiter),
		clientIdleTTL:   idleTTL(config.PerSessionLimit, config.PerSessionBurst),
		now:             time.Now,
	}
}

// idleTTL is how long an unused client limiter sticks around. It's never
// shorter than an empty bucket takes to refill, so dropping one can't give a
// client extra calls.
func idleTTL(limit rate.Limit, burst int) time.Duration {
	ttl := 10 * time.Minute
	if limit > 0 && limit != rate.Inf {
		if refill := time.Duration(float64(burst) / float64(limit) * float64(time.Second)); refill > ttl {
			ttl = refill
		}
	}
	return ttl
}

// clientKey picks what to rate limit a stateless request on: a hash of the
// token (so we never keep the token itself) when MCP_REQUIRE_TOKEN or the
// organization allowlist checked it, otherwise the client IP. An unchecked
// token can be anything, so a client could send a new one on every call to get
// a fresh limit, and the server's own TFE_TOKEN is the same for everyone.
// Returns "" when there's nothing to go on.
func clientKey(ctx context.Context) string {
	token, _ := ctx.Value(contextKey(TerraformToken)).(string)
	if token = strings.TrimSpace(token); token != "" && token == verifiedToken(ctx) {
		sum := sha256.Sum256([]byte(token))
		return "token:" + hex.EncodeToString(sum[:])
	}
	if ip, _ := ctx.Value(securityClientIPKey).(string); ip != "" {
		return "ip:" + ipKey(ip)
	}
	return ""
}

// ipKey is the part of the client IP we limit on. IPv4 is the whole address.
// IPv6 is its /64, since one client usually gets a whole /64 and could use a
// new address on every call to get a fresh limit
func ipKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// allowClient checks key's per-client limit and drops idle limiters while
// it's at it.
func (m *RateLimitMiddleware) allowClient(key string) bool {
	now := m.now()
	m.clientMu.Lock()
	defer m.clientMu.Unlock()

	if now.Sub(m.lastSweep) >= m.clientIdleTTL {
		m.dropIdleClients(now)
	}

	c, ok := m.clientLimiters[key]
	if !ok {
		// cap how many limiters we keep. when it's full, drop the idle ones
		// right away, and if that doesn't free anything, drop the one that's
		// gone the longest without a call. a new client always gets a limit
		if len(m.clientLimiters) >= maxClientLimiters {
			m.dropIdleClients(now)
		}
		if len(m.clientLimiters) >= maxClientLimiters {
			m.dropLeastRecentClient()
		}
		c = &clientLimiter{limiter: rate.NewLimiter(m.config.PerSessionLimit, m.config.PerSessionBurst)}
		m.clientLimiters[key] = c
	}
	c.lastSeen = now
	return c.limiter.AllowN(now, 1)
}

// dropIdleClients drops limiters that haven't been used for clientIdleTTL.
// Callers hold clientMu
func (m *RateLimitMiddleware) dropIdleClients(now time.Time) {
	for k, c := range m.clientLimiters {
		if now.Sub(c.lastSeen) >= m.clientIdleTTL {
			delete(m.clientLimiters, k)
		}
	}
	m.lastSweep = now
}

// dropLeastRecentClient drops the limiter that's gone the longest without a
// call. Callers hold clientMu
func (m *RateLimitMiddleware) dropLeastRecentClient() {
	var oldestKey string
	var oldest time.Time
	for k, c := range m.clientLimiters {
		if oldestKey == "" || c.lastSeen.Before(oldest) {
			oldestKey, oldest = k, c.lastSeen
		}
	}
	delete(m.clientLimiters, oldestKey)
}

// getSessionLimiter gets or creates a rate limiter for a session
func (m *RateLimitMiddleware) getSessionLimiter(sessionID string) *rate.Limiter {
	m.mu.RLock()
	limiter, exists := m.sessionLimiters[sessionID]
	m.mu.RUnlock()

	if exists {
		return limiter
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Double-check after acquiring write lock
	if limiter, exists := m.sessionLimiters[sessionID]; exists {
		return limiter
	}

	limiter = rate.NewLimiter(m.config.PerSessionLimit, m.config.PerSessionBurst)
	m.sessionLimiters[sessionID] = limiter
	return limiter
}

// Allow checks the per-session limit (or per-client when there's no session),
// then the global limit. The caller's own limit goes first so a client that's
// over it can't eat into the global limit for everyone else. It doesn't depend
// on either MCP SDK, and rejections get logged as security events with the
// request id and client IP from ctx.
func (m *RateLimitMiddleware) Allow(ctx context.Context, sessionID, toolName string) error {
	if sessionID != "" {
		sessionLimiter := m.getSessionLimiter(sessionID)
		if !sessionLimiter.Allow() {
			LogSecurityEvent(ctx, m.logger, SecurityEvent{
				Event:  SecurityEventRateLimited,
				Tool:   toolName,
				Reason: "session rate limit exceeded",
			})
			return errors.New("rate limit exceeded: too many requests from this session")
		}
	} else if key := clientKey(ctx); key != "" {
		if !m.allowClient(key) {
			LogSecurityEvent(ctx, m.logger, SecurityEvent{
				Event:  SecurityEventRateLimited,
				Tool:   toolName,
				Reason: "client rate limit exceeded",
			})
			return errors.New("rate limit exceeded: too many requests from this client")
		}
	}

	if !m.globalLimiter.Allow() {
		LogSecurityEvent(ctx, m.logger, SecurityEvent{
			Event:  SecurityEventRateLimited,
			Tool:   toolName,
			Reason: "global rate limit exceeded",
		})
		return errors.New("rate limit exceeded: too many requests globally")
	}

	m.logger.Debugf("Rate limit check passed for tool: %s", toolName)
	return nil
}

// Middleware returns the tool handler middleware function
func (m *RateLimitMiddleware) Middleware() server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if err := m.Allow(ctx, getSessionIDFromContext(ctx), request.Params.Name); err != nil {
				return nil, err
			}
			return next(ctx, request)
		}
	}
}

// getSessionIDFromContext extracts session ID from context
// This is a helper function that tries to get session ID from the context
func getSessionIDFromContext(ctx context.Context) string {
	// Try to get session from context
	if session := server.ClientSessionFromContext(ctx); session != nil {
		return session.SessionID()
	}
	return ""
}

// DeleteSession removes the rate limiter for a session when it ends.
func (m *RateLimitMiddleware) DeleteSession(sessionID string) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessionLimiters, sessionID)
	m.logger.Debugf("Cleaned up sessionLimiters for session: %s", sessionID)
}
