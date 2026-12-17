// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package search

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveSearchScope(t *testing.T) {
	tests := []struct {
		name                    string
		organization, workspace string
		env                     map[string]string
		want                    SearchScope
		ready                   bool
	}{
		{"explicit user arguments override environment defaults", " user-org ", " user-workspace ", map[string]string{"TF_CLOUD_ORGANIZATION": " env-org ", "TF_MCP_QUERY_WORKSPACE": " env-workspace ", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"user-org", "argument"}, SearchScopeValue{"user-workspace", "argument"}}, true},
		{"arguments are trimmed fallback", " user-org ", " user-workspace ", map[string]string{"TF_CLOUD_ORGANIZATION": " ", "TF_MCP_QUERY_WORKSPACE": " ", "TF_WORKSPACE": "\t"}, SearchScope{SearchScopeValue{"user-org", "argument"}, SearchScopeValue{"user-workspace", "argument"}}, true},
		{"workspace argument overrides Terraform workspace", "org", "argument-workspace", map[string]string{"TF_MCP_QUERY_WORKSPACE": " ", "TF_WORKSPACE": " workspace "}, SearchScope{SearchScopeValue{"org", "argument"}, SearchScopeValue{"argument-workspace", "argument"}}, true},
		{"blank arguments use environment defaults", " \t", "\n", map[string]string{"TF_CLOUD_ORGANIZATION": "org", "TF_MCP_QUERY_WORKSPACE": "query", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"query", "TF_MCP_QUERY_WORKSPACE"}}, true},
		{"organization override preserves workspace default", "user-org", "", map[string]string{"TF_CLOUD_ORGANIZATION": "env-org", "TF_MCP_QUERY_WORKSPACE": "query"}, SearchScope{SearchScopeValue{"user-org", "argument"}, SearchScopeValue{"query", "TF_MCP_QUERY_WORKSPACE"}}, true},
		{"workspace override preserves organization default", "", "user-workspace", map[string]string{"TF_CLOUD_ORGANIZATION": "env-org", "TF_MCP_QUERY_WORKSPACE": "query"}, SearchScope{SearchScopeValue{"env-org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"user-workspace", "argument"}}, true},
		{"MCP workspace is accepted", "org", "", map[string]string{"TF_MCP_QUERY_WORKSPACE": " query ", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"org", "argument"}, SearchScopeValue{"query", "TF_MCP_QUERY_WORKSPACE"}}, true},
		{"Terraform defaults are used directly", "", "", map[string]string{"TF_CLOUD_ORGANIZATION": " org ", "TF_WORKSPACE": " workspace "}, SearchScope{SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"workspace", "TF_WORKSPACE"}}, true},
		{"Terraform organization with MCP workspace", "", "", map[string]string{"TF_CLOUD_ORGANIZATION": "org", "TF_MCP_QUERY_WORKSPACE": "query", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"query", "TF_MCP_QUERY_WORKSPACE"}}, true},
		{"missing organization with workspace argument", "", "workspace", map[string]string{"TF_CLOUD_ORGANIZATION": " "}, SearchScope{Workspace: SearchScopeValue{"workspace", "argument"}}, false},
		{"whitespace values are missing", " \t", "\n", map[string]string{"TF_CLOUD_ORGANIZATION": " ", "TF_MCP_QUERY_WORKSPACE": " ", "TF_WORKSPACE": "\n"}, SearchScope{}, false},
		{"import workspace never defaults query workspace", "org", "", map[string]string{"TF_MCP_IMPORT_WORKSPACE": "import"}, SearchScope{Organization: SearchScopeValue{"org", "argument"}}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range []string{"TF_CLOUD_ORGANIZATION", "TF_MCP_QUERY_WORKSPACE", "TF_WORKSPACE", "TF_MCP_IMPORT_WORKSPACE"} {
				t.Setenv(name, "")
			}
			for name, value := range test.env {
				t.Setenv(name, value)
			}
			got := ResolveSearchScope(test.organization, test.workspace)
			assert.Equal(t, test.want, got)
			assert.Equal(t, test.ready, got.Ready())
		})
	}
}

func TestResolveImportScope(t *testing.T) {
	for _, test := range []struct {
		name                    string
		organization, workspace string
		env                     map[string]string
		want                    SearchScope
		ready                   bool
	}{
		{"explicit target overrides defaults", " user-org ", " user-target ", map[string]string{"TF_CLOUD_ORGANIZATION": "env-org", "TF_MCP_IMPORT_WORKSPACE": "env-target", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"user-org", "argument"}, SearchScopeValue{"user-target", "argument"}}, true},
		{"import workspace precedes Terraform workspace", "", "", map[string]string{"TF_CLOUD_ORGANIZATION": "org", "TF_MCP_IMPORT_WORKSPACE": "target", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"target", "TF_MCP_IMPORT_WORKSPACE"}}, true},
		{"Terraform workspace is import fallback", "", "", map[string]string{"TF_CLOUD_ORGANIZATION": "org", "TF_WORKSPACE": "fallback"}, SearchScope{SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, SearchScopeValue{"fallback", "TF_WORKSPACE"}}, true},
		{"query workspace never defaults import target", "org", "", map[string]string{"TF_MCP_QUERY_WORKSPACE": "query"}, SearchScope{Organization: SearchScopeValue{"org", "argument"}}, false},
		{"missing target scope", "", "", nil, SearchScope{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range []string{"TF_CLOUD_ORGANIZATION", "TF_MCP_QUERY_WORKSPACE", "TF_MCP_IMPORT_WORKSPACE", "TF_WORKSPACE"} {
				t.Setenv(name, "")
			}
			for name, value := range test.env {
				t.Setenv(name, value)
			}
			got := ResolveImportScope(test.organization, test.workspace)
			assert.Equal(t, test.want, got)
			assert.Equal(t, test.ready, got.Ready())
		})
	}
}

func TestSearchScopeNeedsInteraction(t *testing.T) {
	assert.False(t, (SearchScope{Organization: SearchScopeValue{"org", "argument"}, Workspace: SearchScopeValue{"ws", "argument"}}).NeedsInteraction())
	assert.True(t, (SearchScope{Organization: SearchScopeValue{"org", "TF_CLOUD_ORGANIZATION"}, Workspace: SearchScopeValue{"ws", "argument"}}).NeedsInteraction())
	assert.True(t, (SearchScope{}).NeedsInteraction())
}

func TestAcceptedSearchScope(t *testing.T) {
	scope, err := AcceptedSearchScope(map[string]any{ScopeOrganizationInput: " org ", ScopeWorkspaceInput: " ws "})
	require.NoError(t, err)
	assert.Equal(t, SearchScope{SearchScopeValue{"org", "user_input"}, SearchScopeValue{"ws", "user_input"}}, scope)

	_, err = AcceptedSearchScope(map[string]any{ScopeOrganizationInput: "org"})
	require.ErrorContains(t, err, ScopeWorkspaceInput)
}

func TestSearchScopeDescriptionsUseCanonicalOrganizationAndIndependentTargets(t *testing.T) {
	assert.Contains(t, QueryOrganizationDescription, ScopeOrganizationInput)
	assert.Contains(t, QueryWorkspaceDescription, "requests confirmation")
	assert.Contains(t, QueryWorkspaceDescription, "Import scope is resolved independently")
	assert.Contains(t, ImportOrganizationDescription, "independent")
	assert.Contains(t, ImportWorkspaceDescription, "TF_MCP_IMPORT_WORKSPACE")
	assert.Contains(t, ImportWorkspaceDescription, "TF_MCP_QUERY_WORKSPACE is never")
}
