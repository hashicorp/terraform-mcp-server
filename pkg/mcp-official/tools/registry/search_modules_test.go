// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"net/url"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchModulesTool(t *testing.T) {
	tool := SearchModulesTool()

	assert.Equal(t, "search_modules", tool.Name)
	assert.Equal(t, "Search and match Terraform modules based on name and relevance", tool.Annotations.Title)

	assert.True(t, tool.Annotations.ReadOnlyHint)
	require.NotNil(t, tool.Annotations.DestructiveHint)
	assert.False(t, *tool.Annotations.DestructiveHint)

	schema, ok := tool.InputSchema.(*jsonschema.Schema)
	require.True(t, ok)
	assert.Contains(t, schema.Required, "module_query")
	assert.NotContains(t, schema.Required, "current_offset")

	currentOffsetSchema := schema.Properties["current_offset"]
	assert.JSONEq(t, `0`, string(currentOffsetSchema.Default))
}

func TestSearchModulesParameterValidation(t *testing.T) {
	tool := SearchModulesTool()
	schema, ok := tool.InputSchema.(*jsonschema.Schema)
	require.True(t, ok)
	resolved, err := schema.Resolve(nil)
	require.NoError(t, err)

	tests := []struct {
		name        string
		params      map[string]any
		expectError bool
	}{
		{name: "query present", params: map[string]any{"module_query": "aws"}},
		{name: "empty query present", params: map[string]any{"module_query": ""}},
		{name: "query and offset present", params: map[string]any{"module_query": "aws", "current_offset": 15}},
		{name: "query missing", params: map[string]any{}, expectError: true},
		{name: "negative offset", params: map[string]any{"module_query": "aws", "current_offset": -1}, expectError: true},
		{name: "unknown parameter", params: map[string]any{"module_query": "aws", "unknown": true}, expectError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := resolved.Validate(tt.params)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestUnmarshalTerraformModules(t *testing.T) {
	t.Run("sorts matches by downloads", func(t *testing.T) {
		resp := []byte(`{
			"meta": {"limit": 15, "current_offset": 0},
			"modules": [
				{"id": "hashicorp/consul/aws/0.1.0", "namespace": "hashicorp", "name": "consul", "provider": "aws", "version": "0.1.0", "downloads": 50, "verified": true},
				{"id": "terraform-aws-modules/vpc/aws/3.14.0", "namespace": "terraform-aws-modules", "name": "vpc", "provider": "aws", "version": "3.14.0", "downloads": 200, "verified": true}
			]
		}`)

		out, err := unmarshalTerraformModules(resp, "aws")
		require.NoError(t, err)
		assert.Contains(t, out, "Available Terraform Modules (top matches) for aws")

		vpcIndex := strings.Index(out, "terraform-aws-modules/vpc/aws/3.14.0")
		consulIndex := strings.Index(out, "hashicorp/consul/aws/0.1.0")
		require.NotEqual(t, -1, vpcIndex)
		require.NotEqual(t, -1, consulIndex)
		assert.Less(t, vpcIndex, consulIndex, "higher download module should come first")
	})

	t.Run("empty modules array is not an error", func(t *testing.T) {
		resp := []byte(`{"meta": {"limit": 15, "current_offset": 0}, "modules": []}`)

		out, err := unmarshalTerraformModules(resp, "zzqxnomatch")
		require.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("missing modules field is not an error", func(t *testing.T) {
		out, err := unmarshalTerraformModules([]byte(`{}`), "zzqxnomatch")
		require.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("malformed json is still an error", func(t *testing.T) {
		_, err := unmarshalTerraformModules([]byte(`not json`), "aws")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshalling modules")
	})
}

func TestSearchModulesURI(t *testing.T) {
	tests := []struct {
		query  string
		q      string
		offset string
	}{
		{query: "vpc", q: "'vpc'", offset: "0"},
		{query: "aws vpc", q: "'aws vpc'", offset: "0"},
		{query: "vpc&offset=50", q: "'vpc&offset=50'", offset: "0"},
		{query: "a=b&verified=true", q: "'a=b&verified=true'", offset: "0"},
		{query: "x#y", q: "'x#y'", offset: "0"},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			u, err := url.Parse("https://registry.example/v1/" + searchModulesURI(tt.query, 0))
			require.NoError(t, err)
			assert.Equal(t, "/v1/modules/search", u.Path)
			values := u.Query()
			assert.Equal(t, []string{tt.q}, values["q"])
			assert.Equal(t, []string{tt.offset}, values["offset"])
			assert.Len(t, values, 2)
		})
	}

	assert.Equal(t, "modules?offset=15", searchModulesURI("", 15))
}
