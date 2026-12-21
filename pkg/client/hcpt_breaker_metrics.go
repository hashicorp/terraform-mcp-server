// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// reasons a breaker changed state, used as the reason label
const (
	breakerReasonFailures     = "failures_in_a_row"
	breakerReasonUnavailable  = "service_unavailable"
	breakerReasonCheckFailed  = "check_failed"
	breakerReasonCooldownOver = "cooldown_over"
	breakerReasonCheckPassed  = "check_passed"
)

type breakerInstruments struct {
	stateChanges metric.Int64Counter
	rejected     metric.Int64Counter
}

// breakerMetrics is nil until RegisterBreakerMetrics runs, so with metrics off
// the breaker records nothing
var breakerMetrics atomic.Pointer[breakerInstruments]

// RegisterBreakerMetrics adds the breaker metrics to meter:
//   - mcp_tfe_breaker_state_changes_total, by state and reason
//   - mcp_tfe_breaker_rejected_total, calls turned away while it's open
//   - mcp_tfe_breaker_open, 1 while it's open or half open, 0 when closed
//
// all labeled with the tfe address, which is one per server in practice
func RegisterBreakerMetrics(meter metric.Meter) error {
	stateChanges, err := meter.Int64Counter("mcp_tfe_breaker_state_changes_total",
		metric.WithDescription("HCP Terraform / TFE circuit breaker state changes, by state (open, half_open, closed) and reason"))
	if err != nil {
		return fmt.Errorf("failed to create breaker state change counter: %w", err)
	}
	rejected, err := meter.Int64Counter("mcp_tfe_breaker_rejected_total",
		metric.WithDescription("Calls to HCP Terraform / TFE that failed right away because the circuit breaker was open"))
	if err != nil {
		return fmt.Errorf("failed to create breaker rejected counter: %w", err)
	}
	_, err = meter.Int64ObservableGauge("mcp_tfe_breaker_open",
		metric.WithDescription("1 while the HCP Terraform / TFE circuit breaker is open or half open, 0 when it's closed"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			for address, open := range breakerOpenStates() {
				value := int64(0)
				if open {
					value = 1
				}
				o.Observe(value, metric.WithAttributes(breakerAddressAttr(address)))
			}
			return nil
		}))
	if err != nil {
		return fmt.Errorf("failed to create breaker open gauge: %w", err)
	}

	breakerMetrics.Store(&breakerInstruments{stateChanges: stateChanges, rejected: rejected})
	return nil
}

func breakerAddressAttr(address string) attribute.KeyValue {
	return attribute.String("server.address", address)
}

// breakerOpenStates is whether each breaker is open or half open right now
func breakerOpenStates() map[string]bool {
	breakersMu.Lock()
	all := make([]*circuitBreaker, 0, len(breakers))
	for _, b := range breakers {
		all = append(all, b)
	}
	breakersMu.Unlock()

	states := make(map[string]bool, len(all))
	for _, b := range all {
		b.mu.Lock()
		states[b.address] = b.state != breakerClosed
		b.mu.Unlock()
	}
	return states
}

func (b *circuitBreaker) recordStateChange(state, reason string) {
	m := breakerMetrics.Load()
	if m == nil {
		return
	}
	m.stateChanges.Add(context.Background(), 1, metric.WithAttributes(
		breakerAddressAttr(b.address),
		attribute.String("state", state),
		attribute.String("reason", reason),
	))
}

func (b *circuitBreaker) recordRejected() {
	m := breakerMetrics.Load()
	if m == nil {
		return
	}
	m.rejected.Add(context.Background(), 1, metric.WithAttributes(breakerAddressAttr(b.address)))
}
