// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-mcp-server/pkg/utils"
	log "github.com/sirupsen/logrus"
)

const (
	// BreakerThresholdEnv is how many HCPT/TFE failures in a row open the
	// breaker. 0 turns the breaker off.
	BreakerThresholdEnv = "MCP_TFE_BREAKER_THRESHOLD"
	// BreakerCooldownEnv is how long the breaker stays open before it lets a
	// request through to check if the API is back, as a Go duration like 30s.
	BreakerCooldownEnv = "MCP_TFE_BREAKER_COOLDOWN"

	defaultBreakerThreshold = 5
	defaultBreakerCooldown  = 30 * time.Second

	// maxBreakerRetryAfter caps a Retry-After from HCPT so a bad header can't
	// keep the breaker open for hours.
	maxBreakerRetryAfter = 5 * time.Minute
)

// BreakerOpenError is returned instead of calling HCPT/TFE while the breaker is
// open. RetryAfter is how long until the breaker lets a request through again.
type BreakerOpenError struct {
	Address    string
	RetryAfter time.Duration
}

func (e *BreakerOpenError) Error() string {
	return fmt.Sprintf("the Terraform API at %s is unavailable right now, try again in %s", e.Address, e.RetryAfter.Round(time.Second))
}

type breakerState int

const (
	breakerClosed breakerState = iota
	breakerOpen
	breakerHalfOpen
)

// circuitBreaker stops calling HCPT/TFE for a bit once it looks down, so
// requests fail right away instead of each one sitting through retries, and
// we're not piling on while it recovers
//
// it opens after threshold 502s, 503s, 504s or network errors in a row, or
// right away if a read is still getting 503s after its retries, since that's
// what HCPT sends during maintenance. after the cooldown it lets one request
// through to check. if that works it closes, if not it waits another cooldown
type circuitBreaker struct {
	address   string
	threshold int
	cooldown  time.Duration
	logger    *log.Logger
	now       func() time.Time

	mu        sync.Mutex
	state     breakerState
	failures  int
	openUntil time.Time
	probing   bool
}

// outcome is what a single call to HCPT/TFE tells us about its health
type outcome int

const (
	// outcomeHealthy is any answer from the API that isn't a server error,
	// 4xx included. A bad token or a missing workspace says nothing about
	// whether HCPT is up.
	outcomeHealthy outcome = iota
	outcomeFailure
	// outcomeDown is a 503, which opens the breaker right away
	outcomeDown
	// outcomeUnknown is a call we can't judge, like one the caller canceled
	outcomeUnknown
)

// allow reports whether a call can go through. probe is true when it's the one
// call let through after the cooldown, and the caller must pass it to record.
func (b *circuitBreaker) allow() (probe bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case breakerOpen:
		if wait := b.openUntil.Sub(b.now()); wait > 0 {
			b.recordRejected()
			return false, &BreakerOpenError{Address: b.address, RetryAfter: wait}
		}
		b.state = breakerHalfOpen
		b.probing = true
		b.recordStateChange("half_open", breakerReasonCooldownOver)
		return true, nil
	case breakerHalfOpen:
		if b.probing {
			// Someone else is already checking, so don't pile on
			b.recordRejected()
			return false, &BreakerOpenError{Address: b.address, RetryAfter: time.Second}
		}
		b.probing = true
		return true, nil
	}
	return false, nil
}

// record updates the breaker with how a call went. retryAfter is HCPT's
// Retry-After on a 503, if it sent one.
func (b *circuitBreaker) record(probe bool, result outcome, retryAfter time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if probe {
		b.probing = false
	}

	// once it's open only the probe gets a say. anything else finishing now
	// started before it opened, so it can't tell us if HCPT is back
	if !probe && b.state != breakerClosed {
		return
	}

	switch result {
	case outcomeUnknown:
		// Leave it as is. If this was the probe, the next request probes instead.
		return
	case outcomeHealthy:
		b.failures = 0
		if b.state != breakerClosed {
			b.state = breakerClosed
			b.logger.WithField("address", b.address).Info("TFE circuit breaker closed, the API is responding again")
			b.recordStateChange("closed", breakerReasonCheckPassed)
		}
		return
	}

	b.failures++
	switch {
	case result == outcomeDown:
		b.open(max(b.cooldown, retryAfter), "the API returned 503 Service Unavailable", breakerReasonUnavailable)
	case b.state == breakerHalfOpen:
		b.open(b.cooldown, "the check after the cooldown failed", breakerReasonCheckFailed)
	case b.failures >= b.threshold:
		b.open(b.cooldown, fmt.Sprintf("%d failures in a row", b.failures), breakerReasonFailures)
	}
}

// open needs mu held. reason goes in the log, metricReason is the short label
// for the state change metric
func (b *circuitBreaker) open(cooldown time.Duration, reason, metricReason string) {
	wasOpen := b.state == breakerOpen
	b.state = breakerOpen
	b.openUntil = b.now().Add(cooldown)
	if !wasOpen {
		b.logger.WithFields(log.Fields{
			"address":  b.address,
			"reason":   reason,
			"cooldown": cooldown.String(),
		}).Warn("TFE circuit breaker opened, failing calls until the cooldown is up")
		b.recordStateChange("open", metricReason)
	}
}

// breakerTransport puts a circuitBreaker in front of every request to HCPT/TFE,
// including go-tfe's ping when a client is created.
type breakerTransport struct {
	next    http.RoundTripper
	breaker *circuitBreaker
}

func (t *breakerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// go-tfe uses this same client for signed URLs on other hosts, like log
	// downloads from Archivist. those aren't HCPT, so they skip the breaker
	if originKey(req.URL) != t.breaker.address {
		return t.next.RoundTrip(req)
	}

	probe, err := t.breaker.allow()
	if err != nil {
		return nil, err
	}

	resp, err := t.next.RoundTrip(req)
	t.breaker.record(probe, classifyTFEResponse(req, resp, err), retryAfter(resp))
	return resp, err
}

func classifyTFEResponse(req *http.Request, resp *http.Response, err error) outcome {
	if err != nil {
		// The caller gave up (client went away, tool call timed out), which
		// doesn't tell us anything about the API
		if req.Context().Err() != nil {
			return outcomeUnknown
		}
		return outcomeFailure
	}
	switch resp.StatusCode {
	case http.StatusServiceUnavailable:
		// a 503 on a read already got its retries, so it's a few 503s in a
		// row. a POST doesn't retry, so one 503 there could just be a blip
		if isIdempotent(req.Method) {
			return outcomeDown
		}
		return outcomeFailure
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		return outcomeFailure
	}
	// a 500 is HCPT answering with an error for that one request, usually a
	// specific workspace or run, so it doesn't mean HCPT is down
	return outcomeHealthy
}

// retryAfter reads a Retry-After in seconds from a 503. HTTP dates aren't
// handled since HCPT doesn't send them.
func retryAfter(resp *http.Response) time.Duration {
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		return 0
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || seconds <= 0 {
		return 0
	}
	return min(time.Duration(seconds)*time.Second, maxBreakerRetryAfter)
}

var (
	breakersMu sync.Mutex
	// breakers holds one breaker per HCPT/TFE host. We build a new go-tfe
	// client for most requests, so the breaker has to live outside of them.
	breakers = map[string]*circuitBreaker{}
	// The settings are read once, the first time a breaker is needed
	breakerThreshold    int
	breakerCooldown     time.Duration
	breakerSettingsRead bool
)

// withTFEBreaker wraps the client's transport in the shared breaker for
// address. It returns the client unchanged when the breaker is turned off.
func withTFEBreaker(client *http.Client, address string, logger *log.Logger) *http.Client {
	breaker := breakerFor(address, logger)
	if breaker == nil {
		return client
	}
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	client.Transport = &breakerTransport{next: next, breaker: breaker}
	return client
}

func breakerFor(address string, logger *log.Logger) *circuitBreaker {
	if logger == nil {
		logger = log.StandardLogger()
	}

	breakersMu.Lock()
	defer breakersMu.Unlock()
	if !breakerSettingsRead {
		breakerThreshold, breakerCooldown = breakerSettings(logger)
		breakerSettingsRead = true
	}
	if breakerThreshold == 0 {
		return nil
	}

	key := address
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		key = originKey(u)
	}
	if b, ok := breakers[key]; ok {
		return b
	}
	b := &circuitBreaker{
		address:   key,
		threshold: breakerThreshold,
		cooldown:  breakerCooldown,
		logger:    logger,
		now:       time.Now,
	}
	breakers[key] = b
	return b
}

// originKey is the scheme and host of u, which is what breakers are keyed on
func originKey(u *url.URL) string {
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func breakerSettings(logger *log.Logger) (int, time.Duration) {
	threshold := defaultBreakerThreshold
	if value := strings.TrimSpace(utils.GetEnv(BreakerThresholdEnv, "")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed >= 0 {
			threshold = parsed
		} else {
			logger.Warnf("Invalid %s %q, using the default of %d", BreakerThresholdEnv, value, defaultBreakerThreshold)
		}
	}

	cooldown := defaultBreakerCooldown
	if value := strings.TrimSpace(utils.GetEnv(BreakerCooldownEnv, "")); value != "" {
		if parsed, err := time.ParseDuration(value); err == nil && parsed > 0 {
			cooldown = parsed
		} else {
			logger.Warnf("Invalid %s %q, using the default of %s", BreakerCooldownEnv, value, defaultBreakerCooldown)
		}
	}
	return threshold, cooldown
}
