// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/go-tfe"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testBreaker returns a breaker with a clock the test controls
func testBreaker(threshold int, cooldown time.Duration) (*circuitBreaker, *time.Time) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	now := time.Date(2026, 12, 5, 11, 30, 0, 0, time.UTC)
	return &circuitBreaker{
		address:   "https://app.terraform.io",
		threshold: threshold,
		cooldown:  cooldown,
		logger:    logger,
		now:       func() time.Time { return now },
	}, &now
}

// call runs one call through the breaker and records how it went
func call(t *testing.T, b *circuitBreaker, result outcome) error {
	t.Helper()
	probe, err := b.allow()
	if err != nil {
		return err
	}
	b.record(probe, result, 0)
	return nil
}

func TestBreakerOpensAfterFailuresInARow(t *testing.T) {
	b, _ := testBreaker(3, 30*time.Second)

	require.NoError(t, call(t, b, outcomeFailure))
	require.NoError(t, call(t, b, outcomeFailure))
	require.NoError(t, call(t, b, outcomeHealthy), "a success resets the count")
	require.NoError(t, call(t, b, outcomeFailure))
	require.NoError(t, call(t, b, outcomeFailure))
	require.NoError(t, call(t, b, outcomeFailure))

	err := call(t, b, outcomeHealthy)
	var open *BreakerOpenError
	require.ErrorAs(t, err, &open)
	assert.Equal(t, 30*time.Second, open.RetryAfter)
	assert.Equal(t, "the Terraform API at https://app.terraform.io is unavailable right now, try again in 30s", open.Error())
}

func TestBreakerOpensRightAwayOn503(t *testing.T) {
	t.Run("uses the cooldown", func(t *testing.T) {
		b, _ := testBreaker(5, 30*time.Second)
		require.NoError(t, call(t, b, outcomeDown))

		var open *BreakerOpenError
		require.ErrorAs(t, call(t, b, outcomeHealthy), &open)
		assert.Equal(t, 30*time.Second, open.RetryAfter)
	})

	t.Run("uses a longer Retry-After from the API", func(t *testing.T) {
		b, _ := testBreaker(5, 30*time.Second)
		probe, err := b.allow()
		require.NoError(t, err)
		b.record(probe, outcomeDown, 2*time.Minute)

		var open *BreakerOpenError
		require.ErrorAs(t, call(t, b, outcomeHealthy), &open)
		assert.Equal(t, 2*time.Minute, open.RetryAfter)
	})
}

func TestBreakerIgnoresClientErrors(t *testing.T) {
	b, _ := testBreaker(2, 30*time.Second)
	// A bad token or a missing workspace is a healthy answer from the API
	for range 10 {
		require.NoError(t, call(t, b, outcomeHealthy))
	}
	assert.Equal(t, breakerClosed, b.state)
}

func TestBreakerLetsOneCallThroughAfterCooldown(t *testing.T) {
	t.Run("closes when the check works", func(t *testing.T) {
		b, now := testBreaker(1, 30*time.Second)
		require.NoError(t, call(t, b, outcomeFailure))
		require.Error(t, call(t, b, outcomeHealthy))

		*now = now.Add(31 * time.Second)
		probe, err := b.allow()
		require.NoError(t, err)
		assert.True(t, probe)

		// Everyone else waits on the check instead of piling on
		_, err = b.allow()
		var open *BreakerOpenError
		require.ErrorAs(t, err, &open)

		b.record(probe, outcomeHealthy, 0)
		assert.Equal(t, breakerClosed, b.state)
		require.NoError(t, call(t, b, outcomeHealthy))
	})

	t.Run("stays open when the check fails", func(t *testing.T) {
		b, now := testBreaker(5, 30*time.Second)
		require.NoError(t, call(t, b, outcomeDown))

		*now = now.Add(31 * time.Second)
		require.NoError(t, call(t, b, outcomeFailure), "the check goes through")

		var open *BreakerOpenError
		require.ErrorAs(t, call(t, b, outcomeHealthy), &open)
		assert.Equal(t, 30*time.Second, open.RetryAfter, "a fresh cooldown")
	})

	t.Run("a canceled check lets the next call check instead", func(t *testing.T) {
		b, now := testBreaker(1, 30*time.Second)
		require.NoError(t, call(t, b, outcomeFailure))

		*now = now.Add(31 * time.Second)
		require.NoError(t, call(t, b, outcomeUnknown))
		require.NoError(t, call(t, b, outcomeHealthy))
		assert.Equal(t, breakerClosed, b.state)
	})
}

func TestBreakerIgnoresCallsThatStartedBeforeItOpened(t *testing.T) {
	t.Run("a late failure doesn't push out the cooldown", func(t *testing.T) {
		b, now := testBreaker(1, 30*time.Second)
		require.NoError(t, call(t, b, outcomeFailure))

		// A slow call that was already in flight fails 20s later
		*now = now.Add(20 * time.Second)
		b.record(false, outcomeFailure, 0)

		var open *BreakerOpenError
		require.ErrorAs(t, call(t, b, outcomeHealthy), &open)
		assert.Equal(t, 10*time.Second, open.RetryAfter)
	})

	t.Run("a late success doesn't close it", func(t *testing.T) {
		b, _ := testBreaker(1, 30*time.Second)
		require.NoError(t, call(t, b, outcomeFailure))

		// A call that started before the outage comes back fine
		b.record(false, outcomeHealthy, 0)

		assert.Equal(t, breakerOpen, b.state)
		var open *BreakerOpenError
		require.ErrorAs(t, call(t, b, outcomeHealthy), &open)
	})

	t.Run("a late success doesn't close it while the probe is out", func(t *testing.T) {
		b, now := testBreaker(1, 30*time.Second)
		require.NoError(t, call(t, b, outcomeFailure))

		*now = now.Add(31 * time.Second)
		probe, err := b.allow()
		require.NoError(t, err)
		require.True(t, probe)

		b.record(false, outcomeHealthy, 0)
		assert.Equal(t, breakerHalfOpen, b.state, "only the probe decides")

		b.record(probe, outcomeFailure, 0)
		assert.Equal(t, breakerOpen, b.state)
	})
}

// go-tfe downloads logs from signed Archivist URLs with the same client, and
// those shouldn't count against HCPT or get blocked by its breaker
func TestBreakerSkipsOtherHosts(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	useBreakers(t, "", "1m")

	var hcptCalls, archivistCalls atomic.Int32
	hcpt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hcptCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hcpt.Close)
	archivist := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		archivistCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(archivist.Close)

	client := withTFEBreaker(&http.Client{}, hcpt.URL, logger)
	get := func(url string) error {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}

	// archivist 503s don't open the HCPT breaker
	for range 3 {
		require.NoError(t, get(archivist.URL))
	}
	require.NoError(t, get(hcpt.URL))
	assert.Equal(t, int32(3), archivistCalls.Load())
	assert.Equal(t, int32(1), hcptCalls.Load())

	// and when the HCPT breaker is open, archivist still gets called
	breaker := breakerFor(hcpt.URL, logger)
	breaker.mu.Lock()
	breaker.open(time.Minute, "test", breakerReasonFailures)
	breaker.mu.Unlock()

	var open *BreakerOpenError
	require.ErrorAs(t, get(hcpt.URL), &open)
	require.NoError(t, get(archivist.URL))
	assert.Equal(t, int32(4), archivistCalls.Load())
}

func TestClassifyTFEResponse(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://app.terraform.io/api/v2/ping", nil)
	for status, want := range map[int]outcome{
		http.StatusOK:              outcomeHealthy,
		http.StatusUnauthorized:    outcomeHealthy,
		http.StatusNotFound:        outcomeHealthy,
		http.StatusTooManyRequests: outcomeHealthy,
		// a 500 is about that one request, not HCPT being down
		http.StatusInternalServerError: outcomeHealthy,
		http.StatusBadGateway:          outcomeFailure,
		http.StatusGatewayTimeout:      outcomeFailure,
		http.StatusServiceUnavailable:  outcomeDown,
	} {
		assert.Equal(t, want, classifyTFEResponse(req, &http.Response{StatusCode: status}, nil), "status %d", status)
	}

	// a POST doesn't retry, so one 503 only counts as a failure
	post := httptest.NewRequest(http.MethodPost, "https://app.terraform.io/api/v2/runs", nil)
	assert.Equal(t, outcomeFailure, classifyTFEResponse(post, &http.Response{StatusCode: http.StatusServiceUnavailable}, nil))

	assert.Equal(t, outcomeFailure, classifyTFEResponse(req, nil, errors.New("connection refused")))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Equal(t, outcomeUnknown, classifyTFEResponse(req.WithContext(ctx), nil, context.Canceled))
}

func TestRetryAfter(t *testing.T) {
	resp := func(status int, header string) *http.Response {
		r := &http.Response{StatusCode: status, Header: http.Header{}}
		r.Header.Set("Retry-After", header)
		return r
	}
	assert.Equal(t, 90*time.Second, retryAfter(resp(http.StatusServiceUnavailable, "90")))
	assert.Equal(t, maxBreakerRetryAfter, retryAfter(resp(http.StatusServiceUnavailable, "86400")))
	assert.Zero(t, retryAfter(resp(http.StatusServiceUnavailable, "Wed, 21 Oct 2026 07:28:00 GMT")))
	assert.Zero(t, retryAfter(resp(http.StatusBadGateway, "90")))
	assert.Zero(t, retryAfter(nil))
}

// useBreakers gives the test its own set of breakers with these settings
func useBreakers(t *testing.T, threshold, cooldown string) {
	t.Helper()
	t.Setenv(BreakerThresholdEnv, threshold)
	t.Setenv(BreakerCooldownEnv, cooldown)

	breakersMu.Lock()
	saved, savedRead := breakers, breakerSettingsRead
	breakers, breakerSettingsRead = map[string]*circuitBreaker{}, false
	breakersMu.Unlock()

	t.Cleanup(func() {
		breakersMu.Lock()
		breakers, breakerSettingsRead = saved, savedRead
		breakersMu.Unlock()
	})
}

func TestBreakerSettings(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)

	for name, tt := range map[string]struct {
		threshold, cooldown string
		wantThreshold       int
		wantCooldown        time.Duration
	}{
		"defaults":      {wantThreshold: defaultBreakerThreshold, wantCooldown: defaultBreakerCooldown},
		"set":           {threshold: "3", cooldown: "1m", wantThreshold: 3, wantCooldown: time.Minute},
		"off":           {threshold: "0", wantThreshold: 0, wantCooldown: defaultBreakerCooldown},
		"bad threshold": {threshold: "lots", wantThreshold: defaultBreakerThreshold, wantCooldown: defaultBreakerCooldown},
		"bad cooldown":  {cooldown: "-5s", wantThreshold: defaultBreakerThreshold, wantCooldown: defaultBreakerCooldown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(BreakerThresholdEnv, tt.threshold)
			t.Setenv(BreakerCooldownEnv, tt.cooldown)
			threshold, cooldown := breakerSettings(logger)
			assert.Equal(t, tt.wantThreshold, threshold)
			assert.Equal(t, tt.wantCooldown, cooldown)
		})
	}
}

func TestBreakerIsSharedPerHost(t *testing.T) {
	useBreakers(t, "", "")
	a := breakerFor("https://App.Terraform.io/", nil)
	b := breakerFor("https://app.terraform.io", nil)
	c := breakerFor("https://tfe.example.com", nil)
	assert.Same(t, a, b)
	assert.NotSame(t, a, c)
}

func TestBreakerCanBeTurnedOff(t *testing.T) {
	useBreakers(t, "0", "")
	client := &http.Client{}
	assert.Same(t, client, withTFEBreaker(client, "https://app.terraform.io", nil))
	assert.Nil(t, client.Transport)
}

// During an outage the first call finds out HCPT is down, and the calls after
// it fail right away without reaching HCPT, including go-tfe's ping when a new
// client is created.
func TestTFEClientFailsFastWhileBreakerIsOpen(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	useFastTFERetries(t)
	useBreakers(t, "", "1m")

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/api/v2/organizations" {
			http.Error(w, "TFC API is temporarily unavailable due to maintenance", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(server.Close)

	client, err := tfe.NewClient(buildTFEConfig(server.URL, false, "token", "", logger))
	require.NoError(t, err)
	_, err = client.Organizations.List(t.Context(), nil)
	require.Error(t, err)
	var open *BreakerOpenError
	require.False(t, errors.As(err, &open), "the first call reaches the API")

	before := calls.Load()

	_, err = client.Organizations.List(t.Context(), nil)
	require.ErrorAs(t, err, &open)

	_, err = tfe.NewClient(buildTFEConfig(server.URL, false, "token", "", logger))
	require.ErrorAs(t, err, &open, "a new client fails on its ping too")

	assert.Equal(t, before, calls.Load(), "nothing reached the API while the breaker was open")
}

func TestBreakerConcurrentCalls(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	useBreakers(t, "", "")

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)

	client := withTFEBreaker(&http.Client{}, server.URL, logger)
	get := func() {
		resp, err := client.Get(server.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
	}

	var wg sync.WaitGroup
	for range 50 {
		wg.Go(get)
	}
	wg.Wait()

	before := calls.Load()
	get()
	assert.Equal(t, before, calls.Load(), "the breaker is open, so the next call doesn't reach the API")
}

// The breaker logs once when it opens, so the requests it turns away shouldn't
// each log a warning or error on top of that
func TestNoClientErrorLogsWhileBreakerIsOpen(t *testing.T) {
	useFastTFERetries(t)
	useBreakers(t, "", "1m")
	logger, hook := logtest.NewNullLogger()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	// The first client's ping gets the 503s and opens the breaker
	_, _ = newTfeClient(server.URL, false, "token", "", logger)
	hook.Reset()

	_, err := newTfeClient(server.URL, false, "token", "", logger)
	var open *BreakerOpenError
	require.ErrorAs(t, err, &open)
	for _, entry := range hook.AllEntries() {
		assert.Greater(t, entry.Level, log.WarnLevel, "unexpected log: %s", entry.Message)
	}
}
