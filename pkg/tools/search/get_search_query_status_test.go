// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/go-tfe"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type queryRunsStub struct {
	tfe.QueryRuns
	read func(context.Context, string) (*tfe.QueryRun, error)
}

func (s queryRunsStub) Read(ctx context.Context, queryRunID string) (*tfe.QueryRun, error) {
	return s.read(ctx, queryRunID)
}

type queryStatusWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func TestQueryStatusWaitBudgetIsTransportSafe(t *testing.T) {
	require.Equal(t, 20*time.Second, queryStatusWaitBudget)
	require.Less(t, queryStatusWaitBudget, 30*time.Second)
}

func (c *queryStatusWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestFormatQueryStatusTerminalAndNonterminal(t *testing.T) {
	t.Run("terminal has no retry hint", func(t *testing.T) {
		server := queryStatusTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			writeQueryStatusResponse(w, tfe.QueryRunFinished)
		})
		ctx := context.Background()
		response, err := waitForQueryStatus(ctx, ctx, queryStatusTFEClient(t, server), "qry-test", time.Millisecond, nil)
		require.NoError(t, err)
		assert.Equal(t, "qry-test", response.ID)
		assert.True(t, response.Terminal)
		assert.Zero(t, response.RetryAfterSeconds)

		text, err := FormatQueryStatus(response)
		require.NoError(t, err)
		assert.Contains(t, text, "get_search_query_summary")
		assert.Contains(t, text, `"query_run_id":"qry-test"`)
		assert.Contains(t, text, `"terminal":true`)
		assert.NotContains(t, text, `"retry_after_seconds"`)
	})

	t.Run("nonterminal asks the caller to poll again", func(t *testing.T) {
		server := queryStatusTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			writeQueryStatusResponse(w, tfe.QueryRunRunning)
		})
		pollCtx, cancel := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, errQueryStatusWaitBudgetExceeded)
		defer cancel()
		response, err := waitForQueryStatus(context.Background(), pollCtx, queryStatusTFEClient(t, server), "qry-test", time.Second, nil)
		require.NoError(t, err)
		assert.False(t, response.Terminal)
		assert.Equal(t, 5, response.RetryAfterSeconds)

		text, err := FormatQueryStatus(response)
		require.NoError(t, err)
		assert.Contains(t, text, "get_search_query_status again with the same query_run_id after 5 seconds")
		assert.Contains(t, text, `"query_run_id":"qry-test"`)
		assert.Contains(t, text, `"retry_after_seconds":5`)
	})
}

func TestWaitForQueryStatusPollsUntilFinished(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}

		status := "running"
		if reads.Add(1) > 1 {
			status = "finished"
		}
		w.Header().Set("Content-Type", "application/vnd.api+json")
		_, _ = fmt.Fprintf(w, `{"data":{"type":"queries","id":"qry-test","attributes":{"status":%q,"terraform-version":"1.14.0","generate-config-out":false}}}`, status)
	}))
	defer server.Close()

	tfeClient, err := tfe.NewClient(&tfe.Config{Address: server.URL, Token: "test-token", HTTPClient: server.Client()})
	require.NoError(t, err)

	ctx := context.Background()
	response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Millisecond, nil)

	require.NoError(t, err)
	assert.Equal(t, tfe.QueryRunFinished, response.Status)
	assert.True(t, response.Terminal)
	assert.Contains(t, response.Message, "get_search_query_summary")
	assert.Equal(t, int32(2), reads.Load())
}

func TestWaitForQueryStatusReturnsNonterminalStatus(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}
		reads.Add(1)
		w.Header().Set("Content-Type", "application/vnd.api+json")
		_, _ = w.Write([]byte(`{"data":{"type":"queries","id":"qry-test","attributes":{"status":"running","terraform-version":"1.14.0","generate-config-out":false}}}`))
	}))
	defer server.Close()

	tfeClient, err := tfe.NewClient(&tfe.Config{Address: server.URL, Token: "test-token", HTTPClient: server.Client()})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, errQueryStatusWaitBudgetExceeded)
	defer cancel()
	response, err := waitForQueryStatus(context.Background(), ctx, tfeClient, "qry-test", time.Second, nil)

	require.NoError(t, err)
	assert.False(t, response.Terminal)
	assert.Equal(t, tfe.QueryRunStatus("running"), response.Status)
	assert.Equal(t, 5, response.RetryAfterSeconds)
	assert.Contains(t, response.Message, "same query_run_id")
	assert.Contains(t, response.Message, "do not execute another query")
	assert.Equal(t, int32(1), reads.Load())
}

func TestWaitForQueryStatusReturnsEachTerminalStatus(t *testing.T) {
	for _, status := range []tfe.QueryRunStatus{tfe.QueryRunFinished, tfe.QueryRunErrored, tfe.QueryRunCanceled} {
		t.Run(string(status), func(t *testing.T) {
			var reads atomic.Int32
			server := queryStatusTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
				reads.Add(1)
				writeQueryStatusResponse(w, status)
			})
			tfeClient := queryStatusTFEClient(t, server)

			ctx := context.Background()
			response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Millisecond, nil)

			require.NoError(t, err)
			assert.Equal(t, status, response.Status)
			assert.True(t, response.Terminal)
			assert.Zero(t, response.RetryAfterSeconds)
			assert.Contains(t, response.Message, "get_search_query_summary")
			assert.Contains(t, response.Message, "does not imply selectable")
			assert.Equal(t, int32(1), reads.Load())
		})
	}
}

func TestWaitForQueryStatusPollsByIDWithoutWorkspaceRead(t *testing.T) {
	for _, test := range []struct {
		name              string
		queryRelationship string
	}{
		{name: "missing workspace relationship"},
		{
			name:              "workspace relationship does not require workspace access",
			queryRelationship: `,"relationships":{"workspace":{"data":{"type":"workspaces","id":"ws-test"}}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var queryReads, workspaceReads atomic.Int32
			server := queryStatusTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.api+json")
				switch r.URL.Path {
				case "/api/v2/queries/qry-test":
					status := "running"
					if queryReads.Add(1) > 1 {
						status = "finished"
					}
					_, _ = fmt.Fprintf(w, `{"data":{"type":"queries","id":"qry-test","attributes":{"status":%q}%s}}`, status, test.queryRelationship)
				case "/api/v2/workspaces/ws-test":
					workspaceReads.Add(1)
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"errors":[{"detail":"workspace access unavailable"}]}`))
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			tfeClient := queryStatusTFEClient(t, server)
			ctx := context.Background()

			response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Millisecond, nil)

			require.NoError(t, err)
			require.NotNil(t, response)
			assert.Equal(t, "qry-test", response.ID)
			assert.Equal(t, tfe.QueryRunFinished, response.Status)
			assert.True(t, response.Terminal)
			assert.Equal(t, int32(2), queryReads.Load())
			assert.Zero(t, workspaceReads.Load())
		})
	}
}

func TestWaitForQueryStatusReturnsLastStatusWhenInternalBudgetExpires(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	tfeClient := queryStatusStubClient(func(context.Context, string) (*tfe.QueryRun, error) {
		cancel(errQueryStatusWaitBudgetExceeded)
		return &tfe.QueryRun{ID: "qry-test", Status: tfe.QueryRunRunning}, nil
	})

	response, err := waitForQueryStatus(context.Background(), ctx, tfeClient, "qry-test", time.Second, nil)

	require.NoError(t, err)
	assert.Equal(t, tfe.QueryRunRunning, response.Status)
	assert.False(t, response.Terminal)
	assert.Equal(t, queryStatusRetryAfterSeconds, response.RetryAfterSeconds)
}

func TestWaitForQueryStatusPreservesCallerCancellationWhileWaiting(t *testing.T) {
	callerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiting := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	pollCtx := &queryStatusWaitContext{Context: callerCtx, waiting: waiting}
	reads := 0
	tfeClient := queryStatusStubClient(func(context.Context, string) (*tfe.QueryRun, error) {
		reads++
		return &tfe.QueryRun{ID: "qry-test", Status: tfe.QueryRunRunning}, nil
	})
	go func() {
		select {
		case <-waiting:
			cancel()
		case <-stop:
		}
	}()

	response, err := waitForQueryStatus(callerCtx, pollCtx, tfeClient, "qry-test", time.Second, nil)

	assert.Nil(t, response)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, reads)
}

func TestWaitForQueryStatusReturnsLastStatusWhenBudgetExpiresDuringRead(t *testing.T) {
	var reads atomic.Int32
	server := queryStatusTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			writeQueryStatusResponse(w, tfe.QueryRunRunning)
			return
		}
		<-r.Context().Done()
	})
	tfeClient := queryStatusTFEClient(t, server)
	ctx, cancel := context.WithTimeoutCause(context.Background(), 100*time.Millisecond, errQueryStatusWaitBudgetExceeded)
	defer cancel()

	response, err := waitForQueryStatus(context.Background(), ctx, tfeClient, "qry-test", time.Millisecond, nil)

	require.NoError(t, err)
	require.NotNil(t, response)
	assert.Equal(t, tfe.QueryRunRunning, response.Status)
	assert.False(t, response.Terminal)
	assert.Equal(t, queryStatusRetryAfterSeconds, response.RetryAfterSeconds)
	assert.Equal(t, int32(2), reads.Load())
}

func TestWaitForQueryStatusPreservesInitialReadFailureWhenBudgetExpires(t *testing.T) {
	server := queryStatusTestServer(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	tfeClient := queryStatusTFEClient(t, server)
	ctx, cancel := context.WithTimeoutCause(context.Background(), 100*time.Millisecond, errQueryStatusWaitBudgetExceeded)
	defer cancel()

	response, err := waitForQueryStatus(context.Background(), ctx, tfeClient, "qry-test", time.Second, nil)

	assert.Nil(t, response)
	assert.Error(t, err)
}

func TestWaitForQueryStatusPreservesCallerCancellationDuringRead(t *testing.T) {
	var reads atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	server := queryStatusTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			writeQueryStatusResponse(w, tfe.QueryRunRunning)
			return
		}
		cancel()
		<-r.Context().Done()
	})
	tfeClient := queryStatusTFEClient(t, server)

	response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Millisecond, nil)

	assert.Nil(t, response)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(2), reads.Load())
}

func TestWaitForQueryStatusPreservesCallerCancellationAfterSuccessfulRead(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	callerErr := errors.New("MCP request canceled")
	tfeClient := queryStatusStubClient(func(context.Context, string) (*tfe.QueryRun, error) {
		cancel(callerErr)
		return &tfe.QueryRun{ID: "qry-test", Status: tfe.QueryRunFinished}, nil
	})

	response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Second, nil)

	assert.Nil(t, response)
	assert.ErrorIs(t, err, callerErr)
}

func TestWaitForQueryStatusPreservesAPIErrorRacingInternalBudget(t *testing.T) {
	apiErr := errors.New("query run forbidden")
	ctx, cancel := context.WithCancelCause(context.Background())
	reads := 0
	tfeClient := queryStatusStubClient(func(context.Context, string) (*tfe.QueryRun, error) {
		reads++
		if reads == 1 {
			return &tfe.QueryRun{ID: "qry-test", Status: tfe.QueryRunRunning}, nil
		}
		cancel(errQueryStatusWaitBudgetExceeded)
		return nil, apiErr
	})

	response, err := waitForQueryStatus(context.Background(), ctx, tfeClient, "qry-test", time.Millisecond, nil)

	assert.Nil(t, response)
	assert.ErrorIs(t, err, apiErr)
}

func TestWaitForQueryStatusRejectsInvalidPollingConfiguration(t *testing.T) {
	tfeClient := &tfe.Client{}

	ctx := context.Background()
	response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", 0, nil)
	assert.Nil(t, response)
	assert.EqualError(t, err, "poll interval must be greater than zero")
}

func TestWaitForQueryStatusLogsPollingAndCancellation(t *testing.T) {
	var buf bytes.Buffer
	logger := log.New()
	logger.SetOutput(&buf)
	logger.SetLevel(log.DebugLevel)
	ctx, cancel := context.WithCancel(context.Background())
	reads := 0
	tfeClient := queryStatusStubClient(func(context.Context, string) (*tfe.QueryRun, error) {
		reads++
		if reads == 1 {
			return &tfe.QueryRun{ID: "qry-test", Status: tfe.QueryRunRunning}, nil
		}
		cancel()
		return nil, context.Canceled
	})

	response, err := waitForQueryStatus(ctx, ctx, tfeClient, "qry-test", time.Millisecond, logger)

	assert.Nil(t, response)
	assert.ErrorIs(t, err, context.Canceled)
	output := buf.String()
	assert.NotContains(t, output, "qry-test")
	assert.NotContains(t, output, "context canceled")
	assert.Contains(t, output, "poll_count=2")
	assert.Contains(t, output, "last_status=running")
	assert.Contains(t, output, "reason=caller_canceled")
	assert.Contains(t, output, "elapsed=")
	assert.NotContains(t, output, "test-token")
}

func TestReadQueryStatus(t *testing.T) {
	type requestDetails struct {
		method        string
		path          string
		authorization string
	}
	requests := make(chan requestDetails, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}

		requests <- requestDetails{method: r.Method, path: r.URL.Path, authorization: r.Header.Get("Authorization")}
		w.Header().Set("Content-Type", "application/vnd.api+json")
		_, _ = w.Write([]byte(`{"data":{"type":"queries","id":"qry-test","attributes":{"status":"running","terraform-version":"1.14.0","generate-config-out":false}}}`))
	}))
	defer server.Close()

	tfeClient, err := tfe.NewClient(&tfe.Config{
		Address:    server.URL,
		Token:      "test-token",
		HTTPClient: server.Client(),
	})
	require.NoError(t, err)

	response, err := readQueryStatus(context.Background(), tfeClient, "qry-test")

	require.NoError(t, err)
	request := <-requests
	assert.Equal(t, http.MethodGet, request.method)
	assert.Equal(t, "/api/v2/queries/qry-test", request.path)
	assert.Equal(t, "Bearer test-token", request.authorization)
	assert.Contains(t, response, `"query_run_id":"qry-test"`)
	assert.Contains(t, response, `"status":"running"`)
}

func TestReadQueryStatusReturnsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}

		w.Header().Set("Content-Type", "application/vnd.api+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"detail":"Query run not found"}]}`))
	}))
	defer server.Close()

	tfeClient, err := tfe.NewClient(&tfe.Config{Address: server.URL, Token: "test-token", HTTPClient: server.Client()})
	require.NoError(t, err)

	_, err = readQueryStatus(context.Background(), tfeClient, "qry-missing")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "resource not found")
}

func queryStatusTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func queryStatusTFEClient(t *testing.T, testServer *httptest.Server) *tfe.Client {
	t.Helper()
	tfeClient, err := tfe.NewClient(&tfe.Config{Address: testServer.URL, Token: "test-token", HTTPClient: testServer.Client()})
	require.NoError(t, err)
	return tfeClient
}

func writeQueryStatusResponse(w http.ResponseWriter, status tfe.QueryRunStatus) {
	w.Header().Set("Content-Type", "application/vnd.api+json")
	_, _ = fmt.Fprintf(w, `{"data":{"type":"queries","id":"qry-test","attributes":{"status":%q,"terraform-version":"1.14.0","generate-config-out":false}}}`, status)
}

func queryStatusStubClient(read func(context.Context, string) (*tfe.QueryRun, error)) *tfe.Client {
	return &tfe.Client{QueryRuns: queryRunsStub{read: read}}
}
