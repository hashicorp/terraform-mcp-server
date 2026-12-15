// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useBreakerMetrics registers the breaker metrics on a manual reader for the
// test and turns them back off after
func useBreakerMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	require.NoError(t, RegisterBreakerMetrics(provider.Meter("test")))
	t.Cleanup(func() {
		breakerMetrics.Store(nil)
		require.NoError(t, provider.Shutdown(context.Background()))
	})
	return reader
}

func int64Points(t *testing.T, reader *sdkmetric.ManualReader, name string) map[attribute.Distinct]metricdata.DataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	points := map[attribute.Distinct]metricdata.DataPoint[int64]{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					points[p.Attributes.Equivalent()] = p
				}
			case metricdata.Gauge[int64]:
				for _, p := range data.DataPoints {
					points[p.Attributes.Equivalent()] = p
				}
			}
		}
	}
	return points
}

func stateChange(address, state, reason string) attribute.Distinct {
	set := attribute.NewSet(
		attribute.String("server.address", address),
		attribute.String("state", state),
		attribute.String("reason", reason),
	)
	return set.Equivalent()
}

func addressOnly(address string) attribute.Distinct {
	set := attribute.NewSet(attribute.String("server.address", address))
	return set.Equivalent()
}

func TestBreakerRecordsStateChanges(t *testing.T) {
	reader := useBreakerMetrics(t)
	b, now := testBreaker(2, 30*time.Second)
	address := b.address

	// opens after 2 failures, then turns away the next call
	require.NoError(t, call(t, b, outcomeFailure))
	require.NoError(t, call(t, b, outcomeFailure))
	require.Error(t, call(t, b, outcomeHealthy))

	// the check after the cooldown fails, so it opens again
	*now = now.Add(31 * time.Second)
	require.NoError(t, call(t, b, outcomeFailure))

	// the next check works and it closes
	*now = now.Add(31 * time.Second)
	require.NoError(t, call(t, b, outcomeHealthy))

	// a 503 opens it right away
	require.NoError(t, call(t, b, outcomeDown))

	changes := int64Points(t, reader, "mcp_tfe_breaker_state_changes_total")
	assert.EqualValues(t, 1, changes[stateChange(address, "open", breakerReasonFailures)].Value)
	assert.EqualValues(t, 2, changes[stateChange(address, "half_open", breakerReasonCooldownOver)].Value)
	assert.EqualValues(t, 1, changes[stateChange(address, "open", breakerReasonCheckFailed)].Value)
	assert.EqualValues(t, 1, changes[stateChange(address, "closed", breakerReasonCheckPassed)].Value)
	assert.EqualValues(t, 1, changes[stateChange(address, "open", breakerReasonUnavailable)].Value)
	assert.Len(t, changes, 5)

	rejected := int64Points(t, reader, "mcp_tfe_breaker_rejected_total")
	assert.EqualValues(t, 1, rejected[addressOnly(address)].Value)
}

func TestBreakerCountsCallsTurnedAwayDuringTheCheck(t *testing.T) {
	reader := useBreakerMetrics(t)
	b, now := testBreaker(1, 30*time.Second)

	require.NoError(t, call(t, b, outcomeFailure))
	*now = now.Add(31 * time.Second)

	// the probe is out, so the next two calls will be turned away
	probe, err := b.allow()
	require.NoError(t, err)
	require.True(t, probe)
	_, err = b.allow()
	require.Error(t, err)
	_, err = b.allow()
	require.Error(t, err)

	rejected := int64Points(t, reader, "mcp_tfe_breaker_rejected_total")
	assert.EqualValues(t, 2, rejected[addressOnly(b.address)].Value)
}

func TestBreakerOpenGauge(t *testing.T) {
	reader := useBreakerMetrics(t)
	b, _ := testBreaker(1, 30*time.Second)
	b.address = "https://gauge-test.example.com"
	breakersMu.Lock()
	breakers[b.address] = b
	breakersMu.Unlock()
	t.Cleanup(func() {
		breakersMu.Lock()
		delete(breakers, b.address)
		breakersMu.Unlock()
	})

	assert.EqualValues(t, 0, int64Points(t, reader, "mcp_tfe_breaker_open")[addressOnly(b.address)].Value)

	require.NoError(t, call(t, b, outcomeFailure))
	assert.EqualValues(t, 1, int64Points(t, reader, "mcp_tfe_breaker_open")[addressOnly(b.address)].Value)
}

func TestBreakerRecordsNothingWhenMetricsAreOff(t *testing.T) {
	breakerMetrics.Store(nil)
	b, _ := testBreaker(1, 30*time.Second)

	// no panic, and nothing to record into
	require.NoError(t, call(t, b, outcomeFailure))
	require.Error(t, call(t, b, outcomeHealthy))
}
