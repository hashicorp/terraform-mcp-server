// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateWorkspaceVariableTool(t *testing.T) {
	tool := UpdateWorkspaceVariableTool()

	assert.Equal(t, "update_workspace_variable", tool.Name)
	assert.Contains(t, tool.Description, "Only the fields you provide are changed")

	require.NotNil(t, tool.Annotations)
	assert.Equal(t, "Update a variable in a Terraform workspace", tool.Annotations.Title)
	assert.False(t, tool.Annotations.ReadOnlyHint)
	require.NotNil(t, tool.Annotations.DestructiveHint)
	assert.False(t, *tool.Annotations.DestructiveHint)
}

func TestUpdateWorkspaceVariableToolInputSchema(t *testing.T) {
	schema := inputSchema(t, UpdateWorkspaceVariableTool().InputSchema)

	assert.Equal(t, []string{"terraform_org_name", "workspace_name", "variable_id"}, schema.Required)

	category := schema.Properties["category"]
	require.NotNil(t, category)
	assert.Equal(t, []any{"terraform", "env"}, category.Enum)

	require.NotNil(t, schema.AdditionalProperties)
	assert.NotNil(t, schema.AdditionalProperties.Not)
}

func TestUpdateWorkspaceVariableFunc_Validation(t *testing.T) {
	str := func(s string) *string { return &s }

	tests := []struct {
		name    string
		input   UpdateWorkspaceVariableArguments
		wantErr string
	}{
		{name: "blank org", input: UpdateWorkspaceVariableArguments{TerraformOrgName: " ", WorkspaceName: "ws", VariableID: "var-1", Value: str("x")}, wantErr: "terraform_org_name must not be blank"},
		{name: "blank workspace", input: UpdateWorkspaceVariableArguments{TerraformOrgName: "org", WorkspaceName: " ", VariableID: "var-1", Value: str("x")}, wantErr: "workspace_name must not be blank"},
		{name: "blank variable id", input: UpdateWorkspaceVariableArguments{TerraformOrgName: "org", WorkspaceName: "ws", VariableID: " ", Value: str("x")}, wantErr: "variable_id must not be blank"},
		{name: "nothing to update", input: UpdateWorkspaceVariableArguments{TerraformOrgName: "org", WorkspaceName: "ws", VariableID: "var-1"}, wantErr: "at least one of"},
		{name: "bad category", input: UpdateWorkspaceVariableArguments{TerraformOrgName: "org", WorkspaceName: "ws", VariableID: "var-1", Category: "secret"}, wantErr: "invalid category"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := UpdateWorkspaceVariableFunc(t.Context(), nil, tt.input)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestUpdateWorkspaceVariableFunc_EmptyValueIsAChange(t *testing.T) {
	// a fake HCPT so the update can go through without touching the network
	var updateBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		switch {
		case r.URL.Path == "/api/v2/organizations/org/workspaces/ws":
			_, _ = io.WriteString(w, `{"data":{"id":"ws-123","type":"workspaces","attributes":{"name":"ws"}}}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/workspaces/ws-123/vars/var-1":
			body, _ := io.ReadAll(r.Body)
			updateBody = string(body)
			_, _ = io.WriteString(w, `{"data":{"id":"var-1","type":"vars","attributes":{"key":"region","value":"","category":"terraform"}}}`)
		default:
			_, _ = io.WriteString(w, "{}")
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("TFE_ADDRESS", server.URL)
	t.Setenv("TFE_TOKEN", "test-token")

	empty := ""
	_, summary, err := UpdateWorkspaceVariableFunc(t.Context(), nil, UpdateWorkspaceVariableArguments{
		TerraformOrgName: "org",
		WorkspaceName:    "ws",
		VariableID:       "var-1",
		Value:            &empty,
	})

	// an empty string is a real change, so it gets past validation and is sent
	// to the API instead of being dropped
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.Equal(t, "var-1", summary.ID)
	assert.Contains(t, updateBody, `"value":""`)
}

func TestUpdateWorkspaceVariableToolOutputSchema(t *testing.T) {
	schema := inputSchema(t, UpdateWorkspaceVariableTool().OutputSchema)
	assert.Equal(t, "object", schema.Type)
	assert.Contains(t, schema.Required, "id")
	assert.NotContains(t, schema.Required, "value")
}
