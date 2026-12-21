// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/go-tfe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newProviderListTFEClient(t *testing.T, server *httptest.Server) *tfe.Client {
	t.Helper()
	tfeClient, err := tfe.NewClient(&tfe.Config{
		Address:    server.URL,
		Token:      "test-token",
		HTTPClient: server.Client(),
	})
	require.NoError(t, err)
	return tfeClient
}

func TestProviderListSchemaListTextRejectsPartialProviderIdentifier(t *testing.T) {
	for _, tc := range []struct {
		name, namespace, provider string
	}{
		{name: "namespace only", namespace: "hashicorp"},
		{name: "name only", provider: "aws"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, err := ProviderListSchemaListText(context.Background(), nil, "org", "workspace", tc.namespace, tc.provider)
			require.Empty(t, text)
			require.EqualError(t, err, "provider_namespace and provider_name must either both be supplied or both be omitted")
		})
	}
}

// ── helpers ───────────────────────────────────────────────────────────────────

// providerListServer spins up a test HTTP server that serves a fixed providers
// list at /api/v2/search/provider-versions and a fixed schema at
// /api/v2/search/provider-versions/:ns/:name/:version.
type providerListServer struct {
	server    *httptest.Server
	providers []providerEntry
	schemas   map[string]json.RawMessage // key: "ns/name/version"
}

type providerEntry struct {
	Namespace string
	Name      string
	Version   string
}

func newProviderListServer(providers []providerEntry, schemas map[string]json.RawMessage) *providerListServer {
	pls := &providerListServer{
		providers: providers,
		schemas:   schemas,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", pls.handler)
	pls.server = httptest.NewServer(mux)
	return pls
}

func (s *providerListServer) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/vnd.api+json")

	// Validate auth header
	if r.Header.Get("Authorization") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	// /api/v2/search/provider-versions → list
	if r.URL.Path == "/api/v2/search/provider-versions" {
		type item struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
				Version   string `json:"version"`
			} `json:"attributes"`
		}
		var items []item
		for _, p := range s.providers {
			it := item{
				ID:   p.Namespace + "/" + p.Name + "/" + p.Version,
				Type: "provider-versions",
			}
			it.Attributes.Namespace = p.Namespace
			it.Attributes.Name = p.Name
			it.Attributes.Version = p.Version
			items = append(items, it)
		}
		resp := map[string]any{"data": items}
		if items == nil {
			resp["data"] = []any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	// /api/v2/search/provider-versions/:ns/:name/:version → schema
	// Strip leading /api/v2/search/provider-versions/
	const prefix = "/api/v2/search/provider-versions/"
	if len(r.URL.Path) > len(prefix) {
		key := r.URL.Path[len(prefix):]
		schema, ok := s.schemas[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		type attrs struct {
			Namespace           string          `json:"namespace"`
			Name                string          `json:"name"`
			Version             string          `json:"version"`
			ListResourceSchemas json.RawMessage `json:"list-resource-schemas"`
		}
		type data struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes attrs  `json:"attributes"`
		}
		parts := splitKey(key)
		resp := map[string]any{
			"data": data{
				ID:   key,
				Type: "provider-versions",
				Attributes: attrs{
					Namespace:           parts[0],
					Name:                parts[1],
					Version:             parts[2],
					ListResourceSchemas: schema,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	w.WriteHeader(http.StatusNotFound)
}

func splitKey(key string) [3]string {
	// key format: "namespace/name/version"
	var parts [3]string
	idx := 0
	start := 0
	for i, ch := range key {
		if ch == '/' && idx < 2 {
			parts[idx] = key[start:i]
			idx++
			start = i + 1
		}
	}
	parts[idx] = key[start:]
	return parts
}

// ── listSupportedProviders ────────────────────────────────────────────────────

// ── discoverProviderSelection ─────────────────────────────────────────────────

func TestDiscoverProviderSelection_Found(t *testing.T) {
	providers := []providerEntry{
		{Namespace: "hashicorp", Name: "aws", Version: "5.1.0"},
		{Namespace: "hashicorp", Name: "google", Version: "4.2.0"},
	}
	s := newProviderListServer(providers, nil)
	defer s.server.Close()

	selection, err := discoverProviderSelection(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws")
	require.NoError(t, err)
	assert.Equal(t, noCodeProviderSelection{Namespace: "hashicorp", Name: "aws", Version: "5.1.0"}, selection)
}
func TestDiscoverProviderSelection_WithOrgFilter(t *testing.T) {
	var capturedOrg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedOrg = r.URL.Query().Get("filter[organization][name]")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
	}))
	defer srv.Close()

	_, _ = discoverProviderSelection(context.Background(), newProviderListTFEClient(t, srv), "example org&group=test", "example", "provider")
	assert.Equal(t, "example org&group=test", capturedOrg)
}

func TestDiscoverProviderSelection_CaseInsensitive(t *testing.T) {
	providers := []providerEntry{
		{Namespace: "HashiCorp", Name: "AWS", Version: "5.1.0"},
	}
	s := newProviderListServer(providers, nil)
	defer s.server.Close()

	selection, err := discoverProviderSelection(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws")
	require.NoError(t, err)
	assert.Equal(t, noCodeProviderSelection{Namespace: "HashiCorp", Name: "AWS", Version: "5.1.0"}, selection)
}

func TestDiscoverProviderSelection_NotFound(t *testing.T) {
	providers := []providerEntry{
		{Namespace: "hashicorp", Name: "google", Version: "4.0.0"},
	}
	s := newProviderListServer(providers, nil)
	defer s.server.Close()

	_, err := discoverProviderSelection(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hashicorp/aws is not in the search-compatible catalog")
	assert.Contains(t, err.Error(), "search_provider_docs")
	assert.NotContains(t, err.Error(), "search_providers")
}

// ── fetchProviderSchema ───────────────────────────────────────────────────────

func TestProviderListFetchGenerateWithAtlasSchemaDetail(t *testing.T) {
	const org, workspace = "test-org", "test-workspace"
	var listReads, detailReads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		switch r.URL.Path {
		case "/api/v2/organizations/test-org/workspaces/test-workspace":
			_, _ = w.Write([]byte(`{"data":{"id":"ws-test","type":"workspaces","attributes":{"name":"test-workspace"}}}`))
		case "/api/v2/search/provider-versions":
			if got := r.URL.Query().Get("filter[organization][name]"); got != org {
				t.Errorf("catalog organization filter = %q, want %q", got, org)
			}
			listReads++
			_, _ = w.Write([]byte(`{"data":[{"type":"search-compatible-provider-versions","id":"catalog-version","attributes":{"namespace":"hashicorp","name":"aws","version":"6.66.0"}}]}`))
		case "/api/v2/search/provider-versions/hashicorp/aws/6.66.0":
			if got := r.URL.Query().Get("filter[organization][name]"); got != org {
				t.Errorf("schema organization filter = %q, want %q", got, org)
			}
			detailReads++
			// Atlas's detail serializer includes schemas only, not namespace,
			// name or version. Do not backfill these from model knowledge.
			_, _ = w.Write([]byte(`{"data":{"type":"search-compatible-provider-versions","id":"catalog-version","attributes":{"list-resource-schemas":{"aws_sqs_queue":{"block":{"attributes":{"region":{"type":"string","optional":true}}}}}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newProviderListTFEClient(t, srv)
	listed, err := ProviderListSchemaListText(context.Background(), c, org, workspace, "", "")
	require.NoError(t, err)
	var catalog struct {
		SupportedProviders []struct{ Namespace, Name, Version string } `json:"supported_providers"`
		Note               string                                      `json:"note"`
	}
	require.NoError(t, json.Unmarshal([]byte(listed), &catalog))
	require.Len(t, catalog.SupportedProviders, 1)
	require.NotContains(t, catalog.Note, "optionally provider_version")
	selected := catalog.SupportedProviders[0]
	fetched, err := ProviderListSchemaListText(context.Background(), c, org, workspace, selected.Namespace, selected.Name)
	require.NoError(t, err)
	var detail struct {
		Namespace string          `json:"namespace"`
		Name      string          `json:"name"`
		Version   string          `json:"version"`
		Schemas   json.RawMessage `json:"list_resource_schemas"`
		Note      string          `json:"note"`
	}
	require.NoError(t, json.Unmarshal([]byte(fetched), &detail))
	require.Equal(t, selected.Namespace, detail.Namespace)
	require.Equal(t, selected.Name, detail.Name)
	require.Equal(t, selected.Version, detail.Version)
	require.Contains(t, detail.Note, `provider_name="aws"`)
	require.Contains(t, detail.Note, `provider_version="6.66.0"`)
	guide, err := GenerateQueryConfigurationText(string(detail.Schemas), detail.Name, detail.Namespace, detail.Version, "aws_sqs_queue")
	require.NoError(t, err)
	require.Contains(t, guide, "aws_sqs_queue")
	require.Equal(t, 2, listReads, "LIST and FETCH each read the catalog")
	require.Equal(t, 1, detailReads)
}

func TestFetchProviderSchemaRejectsConflictingDetailMetadata(t *testing.T) {
	for _, tc := range []struct{ name, attrs string }{
		{"namespace", `"namespace":"different",`},
		{"name", `"name":"different",`},
		{"version", `"version":"9.0.0",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.api+json")
				_, _ = w.Write([]byte(`{"data":{"attributes":{` + tc.attrs + `"list-resource-schemas":{"aws_sqs_queue":{"block":{"attributes":{}}}}}}}`))
			}))
			defer srv.Close()
			_, err := fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, srv), "test-org", "hashicorp", "aws", "6.66.0")
			require.ErrorContains(t, err, "metadata conflicts with catalog selection")
			require.NotContains(t, err.Error(), "aws_sqs_queue")
		})
	}
}

// ── tool definition ───────────────────────────────────────────────────────────

// ── toolErrorf ────────────────────────────────────────────────────────────────

// ── URL building (splitKey helper) ───────────────────────────────────────────

func TestSplitKey(t *testing.T) {
	tests := []struct {
		key      string
		expected [3]string
	}{
		{"hashicorp/aws/5.0.0", [3]string{"hashicorp", "aws", "5.0.0"}},
		{"ns/name/1.2.3", [3]string{"ns", "name", "1.2.3"}},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			assert.Equal(t, tt.expected, splitKey(tt.key))
		})
	}
}

// Ported from the removed mark3labs wrapper tests; they now call the shared
// ...Text functions that the official tools use.

func TestListSupportedProviders_ReturnsList(t *testing.T) {
	providers := []providerEntry{
		{Namespace: "hashicorp", Name: "aws", Version: "5.0.0"},
		{Namespace: "hashicorp", Name: "google", Version: "4.0.0"},
	}
	s := newProviderListServer(providers, nil)
	defer s.server.Close()

	text, err := listSupportedProvidersText(context.Background(), newProviderListTFEClient(t, s.server), "")
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &out))

	supported := out["supported_providers"].([]any)
	assert.Len(t, supported, 2)
	assert.Equal(t, "hashicorp", supported[0].(map[string]any)["namespace"])
	assert.Equal(t, "aws", supported[0].(map[string]any)["name"])
}

func TestListSupportedProviders_EmptyList(t *testing.T) {
	s := newProviderListServer(nil, nil)
	defer s.server.Close()

	_, err := listSupportedProvidersText(context.Background(), newProviderListTFEClient(t, s.server), "")
	// Empty list is an error
	require.Error(t, err)
}

func TestListSupportedProviders_PreservesAPIErrorDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"errors":[{"status":"422","title":"Invalid organization","detail":"Organization is not enabled for search"}]}`))
	}))
	defer srv.Close()

	_, err := listSupportedProvidersText(context.Background(), newProviderListTFEClient(t, srv), "test-org")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Invalid organization")
	assert.Contains(t, err.Error(), "Organization is not enabled for search")
}

func TestListSupportedProviders_WithOrgFilter(t *testing.T) {
	var capturedOrg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedOrg = r.URL.Query().Get("filter[organization][name]")
		w.Header().Set("Content-Type", "application/vnd.api+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				map[string]any{
					"id":   "hashicorp/aws/5.0.0",
					"type": "provider-versions",
					"attributes": map[string]any{
						"namespace": "hashicorp",
						"name":      "aws",
						"version":   "5.0.0",
					},
				},
			},
		})
	}))
	defer srv.Close()

	_, err := listSupportedProvidersText(context.Background(), newProviderListTFEClient(t, srv), "example org&group=test")
	require.NoError(t, err)
	assert.Equal(t, "example org&group=test", capturedOrg)
}

func TestFetchProviderSchema_Success(t *testing.T) {
	schema := json.RawMessage(`{"aws_instance":{"block":{"attributes":{"id":{"type":"string"}}}}}`)
	schemas := map[string]json.RawMessage{
		"hashicorp/aws/5.0.0": schema,
	}
	s := newProviderListServer(nil, schemas)
	defer s.server.Close()

	text, err := fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws", "5.0.0")
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &out))
	assert.Equal(t, "hashicorp", out["namespace"])
	assert.Equal(t, "aws", out["name"])
	assert.Equal(t, "5.0.0", out["version"])
	assert.NotNil(t, out["list_resource_schemas"])
	assert.Contains(t, out["note"].(string), "generate_search_query_configuration")
	assert.Contains(t, out["note"].(string), "exact resource type keys")
}

func TestFetchProviderSchema_NotInCatalog(t *testing.T) {
	s := newProviderListServer(nil, map[string]json.RawMessage{})
	defer s.server.Close()

	_, err := fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws", "5.0.0")
	require.Error(t, err)
}

func TestFetchProviderSchema_PreservesAPIErrorDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":[{"status":"400","title":"Invalid provider version","detail":"The requested version has no search schema"}]}`))
	}))
	defer srv.Close()

	_, err := fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, srv), "test-org", "hashicorp", "aws", "5.0.0")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Invalid provider version")
	assert.Contains(t, err.Error(), "The requested version has no search schema")
}

func TestFetchProviderSchema_NilListResourceSchemas(t *testing.T) {
	// Provider exists but has null list_resource_schemas
	schemas := map[string]json.RawMessage{
		"hashicorp/aws/5.0.0": nil,
	}
	s := newProviderListServer(nil, schemas)
	defer s.server.Close()

	_, err := fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, s.server), "", "hashicorp", "aws", "5.0.0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no list_resource_schemas")
}

func TestFetchProviderSchema_WithOrgFilter(t *testing.T) {
	var capturedOrg string
	var capturedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedOrg = r.URL.Query().Get("filter[organization][name]")
		capturedPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/vnd.api+json")
		schema := json.RawMessage(`{"aws_instance":{}}`)
		type attrs struct {
			Namespace           string          `json:"namespace"`
			Name                string          `json:"name"`
			Version             string          `json:"version"`
			ListResourceSchemas json.RawMessage `json:"list-resource-schemas"`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":   "hashicorp/aws/5.0.0",
				"type": "provider-versions",
				"attributes": attrs{
					Namespace:           "hashicorp",
					Name:                "aws",
					Version:             "5.0.0",
					ListResourceSchemas: schema,
				},
			},
		})
	}))
	defer srv.Close()

	_, _ = fetchProviderSchemaText(context.Background(), newProviderListTFEClient(t, srv), "example org&group=test", "example/namespace", "test provider", "1.0/test")
	assert.Equal(t, "example org&group=test", capturedOrg)
	assert.Equal(t, "/api/v2/search/provider-versions/example%2Fnamespace/test%20provider/1.0%2Ftest", capturedPath)
}
