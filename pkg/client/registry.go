// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-cleanhttp"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/hashicorp/terraform-mcp-server/pkg/utils"
	"github.com/hashicorp/terraform-mcp-server/version"
	log "github.com/sirupsen/logrus"
)

const DefaultPublicRegistryURL = "https://registry.terraform.io"

// retryLogURLPattern matches absolute URLs and the relative URL forms supported
// by the Terraform registry protocols.
var retryLogURLPattern = regexp.MustCompile(`(?:[A-Za-z][A-Za-z0-9+.-]*://|\.\.?/|/)[^\s"<>]+`)

// Signed query parameters contain temporary authorization material and must not
// be written to retry logs.
var signedURLQueryKeys = map[string]struct{}{
	"signature":        {},
	"sig":              {},
	"x-amz-signature":  {},
	"x-goog-signature": {},
}

type redactingRetryLogger struct {
	logger *log.Logger
}

func (l redactingRetryLogger) Printf(format string, args ...interface{}) {
	message := fmt.Sprintf(format, args...)
	l.logger.Print(retryLogURLPattern.ReplaceAllStringFunc(message, redactRetryURL))
}

// redactRetryURL preserves useful URL context while removing sensitive
// Archivist object paths, signed query values, and embedded credentials.
func redactRetryURL(raw string) string {
	trailing := ""
	for len(raw) > 0 && strings.ContainsRune(".,;:!?)]}", rune(raw[len(raw)-1])) {
		trailing = string(raw[len(raw)-1]) + trailing
		raw = raw[:len(raw)-1]
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "[redacted-url]" + trailing
	}

	if u.User != nil {
		u.User = url.User("redacted")
	}

	hostIsArchivist := strings.Contains(strings.ToLower(u.Hostname()), "archivist")
	objectPath := "/v1/object/"
	if idx := strings.Index(strings.ToLower(u.Path), objectPath); idx >= 0 {
		u.Path = u.Path[:idx+len(objectPath)] + "___REDACTED___"
		u.RawPath = ""
		u.RawQuery = ""
		u.Fragment = ""
		return u.String() + trailing
	}

	if hostIsArchivist {
		u.Path = "/___REDACTED___"
		u.RawPath = ""
		u.RawQuery = ""
		u.Fragment = ""
		return u.String() + trailing
	}

	for parameter := range strings.SplitSeq(u.RawQuery, "&") {
		key := parameter
		if idx := strings.IndexByte(key, '='); idx >= 0 {
			key = key[:idx]
		}
		key, err = url.QueryUnescape(key)
		if err != nil {
			continue
		}
		if _, ok := signedURLQueryKeys[strings.ToLower(key)]; ok {
			u.RawQuery = "___REDACTED___"
			u.Fragment = ""
			return u.String() + trailing
		}
	}

	return u.String() + trailing
}

// CreateHTTPClient initializes a retryable HTTP client
func CreateHTTPClient(insecureSkipVerify bool, logger *log.Logger) *http.Client {
	return newRetryHTTPClient(insecureSkipVerify, logger, false)
}

// tfeRetryWait is how long we wait before retrying a failed HCPT/TFE call. it
// goes up by this much each time, so the 3 retries wait 0.5s, 1s and 1.5s
var tfeRetryWait = 500 * time.Millisecond

// createTFEHTTPClient is CreateHTTPClient for HCPT/TFE. on top of 429s it also
// retries 5xx and network errors on requests that are safe to send twice, but
// only a few times with a short wait, so an outage fails in a few seconds
// instead of hanging
//
// we leave go-tfe's own server error retries off (see buildTFEConfig) since it
// retries 30 times with a linear backoff, which ends up being about 6 minutes
func createTFEHTTPClient(insecureSkipVerify bool, logger *log.Logger) *http.Client {
	return newRetryHTTPClient(insecureSkipVerify, logger, true)
}

func newRetryHTTPClient(insecureSkipVerify bool, logger *log.Logger, retryServerErrors bool) *http.Client {
	retryClient := retryablehttp.NewClient()
	if logger == nil {
		// Assign an untyped nil interface: a typed nil *logrus.Logger would
		// still satisfy retryablehttp.Logger and panic on the first request.
		retryClient.Logger = nil
	} else {
		retryClient.Logger = redactingRetryLogger{logger: logger}
	}

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureSkipVerify},
	}
	transport.Proxy = http.ProxyFromEnvironment

	retryClient.HTTPClient = cleanhttp.DefaultClient()
	retryClient.HTTPClient.Timeout = 10 * time.Second
	retryClient.HTTPClient.Transport = &requestIDTransport{base: transport}
	retryClient.RetryMax = 3
	// By default retryablehttp drops the last response once retries run out,
	// so a 429 would come back as a generic error instead of a RegistryError
	retryClient.ErrorHandler = retryablehttp.PassthroughErrorHandler

	retryClient.Backoff = func(min, max time.Duration, attemptNum int, resp *http.Response) time.Duration {
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			resetAfter := resp.Header.Get("x-ratelimit-reset")
			resetAfterInt, err := strconv.ParseInt(resetAfter, 10, 64)
			if err != nil {
				return 0
			}
			resetAfterTime := time.Unix(resetAfterInt, 0)
			return time.Until(resetAfterTime)
		}
		if retryServerErrors {
			return time.Duration(attemptNum+1) * tfeRetryWait
		}
		return 0
	}

	retryClient.CheckRetry = func(ctx context.Context, resp *http.Response, err error) (bool, error) {
		// Don't retry once the caller has given up
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			resetAfter := resp.Header.Get("x-ratelimit-reset")
			return resetAfter != "", nil
		}
		if retryServerErrors {
			// a 5xx or network error on a POST or PATCH might mean HCPT got the
			// request and just didn't answer, so retrying could create a second
			// run or workspace. that includes 503s, since a proxy can return one
			// after the request already reached HCPT
			safe, _ := ctx.Value(idempotentRequestKey{}).(bool)
			if err != nil {
				return safe, nil
			}
			switch resp.StatusCode {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return safe, nil
			}
		}
		return false, nil
	}

	client := retryClient.StandardClient()
	if retryServerErrors {
		client.Transport = &idempotentMarkTransport{next: client.Transport}
	}
	return client
}

// idempotentRequestKey marks requests that are safe to send twice. CheckRetry
// only gets the context, not the request, so this is how it knows the method.
type idempotentRequestKey struct{}

type idempotentMarkTransport struct {
	next http.RoundTripper
}

func (t *idempotentMarkTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if isIdempotent(req.Method) {
		req = req.WithContext(context.WithValue(req.Context(), idempotentRequestKey{}, true))
	}
	return t.next.RoundTrip(req)
}

// isIdempotent reports whether a request with this method is safe to send twice
func isIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// RegistryError is returned for any non-200 from the registry, so we can tell
// a missing provider or module apart from a rate limit or an outage.
type RegistryError struct {
	StatusCode int
}

func (e *RegistryError) Error() string {
	return fmt.Sprintf("registry returned %d %s", e.StatusCode, http.StatusText(e.StatusCode))
}

func SendRegistryCall(ctx context.Context, client *http.Client, method string, uri string, logger *log.Logger, callOptions ...string) ([]byte, error) {
	ver := "v1"
	if len(callOptions) > 0 {
		ver = callOptions[0] // API version will be the first optional arg to this function
	}
	baseURL := DefaultPublicRegistryURL
	if len(callOptions) > 1 && callOptions[1] != "" {
		baseURL = callOptions[1]
	}

	url, err := url.Parse(fmt.Sprintf("%s/%s/%s", baseURL, ver, uri))
	if err != nil {
		return nil, fmt.Errorf("error parsing terraform registry URL: %w", err)
	}
	logger.Debugf("Requested URL: %s", url)

	req, err := http.NewRequestWithContext(ctx, method, url.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", fmt.Sprintf("terraform-mcp-server/%s", version.GetHumanVersion()))
	// Set X-Forwarded-For if client IP is in context
	if clientIP, ok := ctx.Value(contextKey(ClientIPKey)).(string); ok && clientIP != "" {
		req.Header.Set("X-Forwarded-For", clientIP)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Read some of the body so the connection can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &RegistryError{StatusCode: resp.StatusCode}
	}

	// Read the response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	logger.Debugf("Response status: %s", resp.Status)
	logger.Tracef("Response body: %s", string(body))
	return body, nil
}

func SendPaginatedRegistryCall(ctx context.Context, client *http.Client, uriPrefix string, logger *log.Logger) ([]ProviderDocData, error) {
	var results []ProviderDocData
	page := 1

	for {
		uri := fmt.Sprintf("%s&page[number]=%d", uriPrefix, page)
		resp, err := SendRegistryCall(ctx, client, "GET", uri, logger, "v2")
		if err != nil {
			return nil, utils.LogAndReturnError(logger, fmt.Sprintf("calling paginated registry API (page %d)", page), err)
		}

		var wrapper struct {
			Data []ProviderDocData `json:"data"`
		}
		if err := json.Unmarshal(resp, &wrapper); err != nil {
			return nil, utils.LogAndReturnError(logger, fmt.Sprintf("unmarshalling page %d", page), err)
		}

		if len(wrapper.Data) == 0 {
			break
		}

		results = append(results, wrapper.Data...)
		page++
	}

	return results, nil
}
