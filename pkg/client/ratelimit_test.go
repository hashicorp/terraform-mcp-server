// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestRateLimitMiddleware(t *testing.T) {
	logger := log.New()
	logger.SetLevel(log.ErrorLevel) // Reduce noise in tests

	// Create a very restrictive rate limit for testing
	config := RateLimitConfig{
		GlobalLimit:     rate.Every(time.Second), // 1 request per second
		GlobalBurst:     1,
		PerSessionLimit: rate.Every(time.Second), // 1 request per second per session
		PerSessionBurst: 1,
	}

	middleware := NewRateLimitMiddleware(config, logger)
	
	// Create a mock handler that always succeeds
	mockHandler := func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				mcp.NewTextContent("success"),
			},
		}, nil
	}

	// Wrap the handler with rate limiting middleware
	rateLimitedHandler := middleware.Middleware()(mockHandler)

	// Create a test request
	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "test_tool",
		},
	}

	ctx := context.Background()

	// First request should succeed
	result, err := rateLimitedHandler(ctx, request)
	if err != nil {
		t.Fatalf("First request should succeed, got error: %v", err)
	}
	if result == nil {
		t.Fatal("Expected result, got nil")
	}

	// Second request should be rate limited
	_, err = rateLimitedHandler(ctx, request)
	if err == nil {
		t.Fatal("Second request should be rate limited")
	}
	if err.Error() != "rate limit exceeded: too many requests globally" {
		t.Fatalf("Expected global rate limit error, got: %v", err)
	}
}

func TestLoadRateLimitConfigFromEnv(t *testing.T) {
	// Test default config
	config := LoadRateLimitConfigFromEnv()
	
	if config.GlobalLimit != rate.Every(time.Second/10) {
		t.Errorf("Expected default global limit of 10 RPS, got %v", config.GlobalLimit)
	}
	
	if config.GlobalBurst != 20 {
		t.Errorf("Expected default global burst of 20, got %d", config.GlobalBurst)
	}
}

func TestParseRateLimit(t *testing.T) {
	tests := []struct {
		input       string
		expectedRPS float64
		expectedBurst int
	}{
		{"10:20", 10.0, 20},
		{"5.5:15", 5.5, 15},
		{"1:1", 1.0, 1},
		{"invalid", 0, 0},
		{"10", 0, 0},
		{"10:20:30", 0, 0},
		{"", 0, 0},
	}

	for _, test := range tests {
		rps, burst := parseRateLimit(test.input)
		if rps != test.expectedRPS || burst != test.expectedBurst {
			t.Errorf("parseRateLimit(%q) = (%v, %v), expected (%v, %v)", 
				test.input, rps, burst, test.expectedRPS, test.expectedBurst)
		}
	}
}

func TestLoadRateLimitConfigFromEnvWithCustomValues(t *testing.T) {
	// Set environment variables
	t.Setenv("MCP_RATE_LIMIT_GLOBAL", "15:30")
	t.Setenv("MCP_RATE_LIMIT_SESSION", "8:16")

	config := LoadRateLimitConfigFromEnv()

	if config.GlobalLimit != rate.Limit(15) {
		t.Errorf("Expected global limit of 15 RPS, got %v", config.GlobalLimit)
	}
	
	if config.GlobalBurst != 30 {
		t.Errorf("Expected global burst of 30, got %d", config.GlobalBurst)
	}

	if config.PerSessionLimit != rate.Limit(8) {
		t.Errorf("Expected session limit of 8 RPS, got %v", config.PerSessionLimit)
	}
	
	if config.PerSessionBurst != 16 {
		t.Errorf("Expected session burst of 16, got %d", config.PerSessionBurst)
	}
}

// withToken is a request whose token MCP_REQUIRE_TOKEN or the org allowlist
// already checked
func withToken(token string) context.Context {
	ctx := context.WithValue(context.Background(), contextKey(TerraformToken), token)
	return withVerifiedToken(ctx, strings.TrimSpace(token))
}

// withUncheckedToken is a request with a token nothing has checked, from ip
func withUncheckedToken(token, ip string) context.Context {
	ctx := context.WithValue(context.Background(), contextKey(TerraformToken), token)
	return context.WithValue(ctx, securityClientIPKey, ip)
}

// Stateless requests have no session, so each token gets its own bucket, and a
// client that's over its limit doesn't use up the global one.
func TestClientRateLimit(t *testing.T) {
	logger, hook := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Every(time.Hour), GlobalBurst: 3,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 1,
	}, logger)

	a, b, c := withToken("token-a"), withToken("token-b"), withToken("token-c")

	require.NoError(t, limiter.Allow(a, "", "list_runs"))
	err := limiter.Allow(a, "", "list_runs")
	require.EqualError(t, err, "rate limit exceeded: too many requests from this client")
	require.Error(t, limiter.Allow(a, "", "list_runs"))

	// a's rejected calls didn't touch the global limit, so b and c still fit
	require.NoError(t, limiter.Allow(b, "", "list_runs"))
	require.NoError(t, limiter.Allow(c, "", "list_runs"))
	require.EqualError(t, limiter.Allow(withToken("token-d"), "", "list_runs"), "rate limit exceeded: too many requests globally")

	events := securityEvents(hook)
	require.Len(t, events, 3)
	assert.Equal(t, "client rate limit exceeded", events[0]["reason"])
	assert.Equal(t, "global rate limit exceeded", events[2]["reason"])
}

func TestClientKey(t *testing.T) {
	t.Run("hashes the token", func(t *testing.T) {
		key := clientKey(withToken("secret-token"))
		assert.True(t, strings.HasPrefix(key, "token:"))
		assert.NotContains(t, key, "secret-token", "the token itself shouldn't be kept")
		assert.Equal(t, key, clientKey(withToken(" secret-token ")), "surrounding spaces are ignored")
		assert.NotEqual(t, key, clientKey(withToken("other-token")))
	})

	t.Run("falls back to the client ip", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), securityClientIPKey, "203.0.113.9")
		assert.Equal(t, "ip:203.0.113.9", clientKey(ctx))
	})

	t.Run("uses the ip when the token wasn't checked", func(t *testing.T) {
		assert.Equal(t, "ip:203.0.113.9", clientKey(withUncheckedToken("made-up-token", "203.0.113.9")))
	})

	t.Run("uses the ip when the checked token isn't the one in use", func(t *testing.T) {
		ctx := withVerifiedToken(withUncheckedToken("other-token", "203.0.113.9"), "checked-token")
		assert.Equal(t, "ip:203.0.113.9", clientKey(ctx))
	})

	t.Run("empty when there's nothing to go on", func(t *testing.T) {
		assert.Empty(t, clientKey(context.Background()))
	})
}

func TestSessionsDontUseClientLimiters(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 1,
	}, logger)

	ctx := withToken("token-a")
	require.NoError(t, limiter.Allow(ctx, "session-1", "list_runs"))
	require.EqualError(t, limiter.Allow(ctx, "session-1", "list_runs"), "rate limit exceeded: too many requests from this session")
	assert.Empty(t, limiter.clientLimiters)
}

func TestIdleClientLimitersAreDropped(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: 5, PerSessionBurst: 10,
	}, logger)
	now := time.Now()
	limiter.now = func() time.Time { return now }

	require.NoError(t, limiter.Allow(withToken("token-a"), "", "list_runs"))
	now = now.Add(limiter.clientIdleTTL / 2)
	require.NoError(t, limiter.Allow(withToken("token-b"), "", "list_runs"))
	require.Len(t, limiter.clientLimiters, 2)

	// a has been idle for the full ttl, b for half of it
	now = now.Add(limiter.clientIdleTTL / 2)
	require.NoError(t, limiter.Allow(withToken("token-c"), "", "list_runs"))
	assert.Len(t, limiter.clientLimiters, 2)
	assert.NotContains(t, limiter.clientLimiters, clientKey(withToken("token-a")))
}

func TestIdleTTL(t *testing.T) {
	assert.Equal(t, 10*time.Minute, idleTTL(5, 10), "short refill uses the minimum")
	assert.Equal(t, 1000*time.Second, idleTTL(0.1, 100), "slow refill keeps limiters until they'd be full again")
	assert.Equal(t, 10*time.Minute, idleTTL(rate.Inf, 1))
}

func TestClientRateLimitConcurrent(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 5,
	}, logger)

	// 20 clients each send 10 calls at once, so each should get exactly its burst of 5
	var wg sync.WaitGroup
	var allowed [20]atomic.Int32
	for client := range allowed {
		ctx := withToken(fmt.Sprintf("token-%d", client))
		for range 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if limiter.Allow(ctx, "", "list_runs") == nil {
					allowed[client].Add(1)
				}
			}()
		}
	}
	wg.Wait()

	for client := range allowed {
		assert.Equal(t, int32(5), allowed[client].Load(), "client %d", client)
	}
	assert.Len(t, limiter.clientLimiters, 20)
}

func TestClientLimitersAreCapped(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 1,
	}, logger)
	now := time.Now()
	limiter.now = func() time.Time { return now }

	for i := range maxClientLimiters {
		now = now.Add(time.Millisecond)
		require.NoError(t, limiter.Allow(withToken(fmt.Sprintf("token-%d", i)), "", "list_runs"))
	}

	// a new client still gets its own limit when the map is full. the one
	// that's gone the longest without a call makes room for it
	now = now.Add(time.Millisecond)
	newClient := withToken("one-too-many")
	require.NoError(t, limiter.Allow(newClient, "", "list_runs"))
	require.EqualError(t, limiter.Allow(newClient, "", "list_runs"), "rate limit exceeded: too many requests from this client")
	assert.Len(t, limiter.clientLimiters, maxClientLimiters)
	assert.NotContains(t, limiter.clientLimiters, clientKey(withToken("token-0")))

	// clients that still have a limiter are still limited
	require.Error(t, limiter.Allow(withToken("token-1"), "", "list_runs"))
}

func TestFullClientMapDropsIdleLimitersRightAway(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 1,
	}, logger)
	now := time.Now()
	limiter.now = func() time.Time { return now }

	for i := range maxClientLimiters {
		require.NoError(t, limiter.Allow(withToken(fmt.Sprintf("token-%d", i)), "", "list_runs"))
	}

	// they've all gone idle, but the regular cleanup isn't due yet since it
	// just ran. a new client shouldn't have to wait for it
	limiter.lastSweep = now.Add(limiter.clientIdleTTL)
	now = now.Add(limiter.clientIdleTTL)
	newClient := withToken("new-client")
	require.NoError(t, limiter.Allow(newClient, "", "list_runs"))
	require.Error(t, limiter.Allow(newClient, "", "list_runs"))
	assert.Len(t, limiter.clientLimiters, 1)
}

func TestIPKey(t *testing.T) {
	assert.Equal(t, "203.0.113.9", ipKey("203.0.113.9"))
	assert.Equal(t, "2001:db8:1:2::/64", ipKey("2001:db8:1:2:aaaa:bbbb:cccc:dddd"))
	assert.Equal(t, ipKey("2001:db8:1:2::1"), ipKey("2001:db8:1:2:ffff::9"), "same /64 shares a key")
	assert.NotEqual(t, ipKey("2001:db8:1:2::1"), ipKey("2001:db8:1:3::1"))
	assert.Equal(t, "203.0.113.9", ipKey("::ffff:203.0.113.9"), "ipv4 mapped addresses stay ipv4")
	assert.Equal(t, "not-an-ip", ipKey("not-an-ip"))
}

// A client with a whole IPv6 /64 can't get a fresh limit by switching
// addresses
func TestIPv6ClientsShareTheirSlash64(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 1,
	}, logger)

	require.NoError(t, limiter.Allow(withUncheckedToken("", "2001:db8:1:2::1"), "", "list_runs"))
	require.Error(t, limiter.Allow(withUncheckedToken("", "2001:db8:1:2::2"), "", "list_runs"))
	require.NoError(t, limiter.Allow(withUncheckedToken("", "2001:db8:1:3::1"), "", "list_runs"))
}

// Without MCP_REQUIRE_TOKEN or the org allowlist nothing checks the token, so
// sending a new one on every call can't get around the per-client limit
func TestUncheckedTokensShareTheClientIPLimit(t *testing.T) {
	logger, _ := securityTestLogger()
	limiter := NewRateLimitMiddleware(RateLimitConfig{
		GlobalLimit: rate.Inf, GlobalBurst: 1,
		PerSessionLimit: rate.Every(time.Hour), PerSessionBurst: 2,
	}, logger)

	require.NoError(t, limiter.Allow(withUncheckedToken("token-1", "203.0.113.9"), "", "list_runs"))
	require.NoError(t, limiter.Allow(withUncheckedToken("token-2", "203.0.113.9"), "", "list_runs"))
	require.EqualError(t, limiter.Allow(withUncheckedToken("token-3", "203.0.113.9"), "", "list_runs"),
		"rate limit exceeded: too many requests from this client")

	// another ip has its own limit, and there's still only one limiter per ip
	require.NoError(t, limiter.Allow(withUncheckedToken("token-4", "198.51.100.7"), "", "list_runs"))
	assert.Len(t, limiter.clientLimiters, 2)
}
