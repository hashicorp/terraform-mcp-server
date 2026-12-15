// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"testing"

	"github.com/hashicorp/go-tfe"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateNoCodeWorkspaceTool(t *testing.T) {
	tool := CreateNoCodeWorkspaceTool()
	assert.Equal(t, "create_no_code_workspace", tool.Name)
	assert.Contains(t, tool.Description, "Creates a new Terraform No Code module workspace")

	schema := inputSchema(t, tool.InputSchema)
	assert.Equal(t, []string{"no_code_module_id", "workspace_name", "project_id", "auto_apply"}, schema.PropertyOrder)
	assert.Equal(t, []string{"no_code_module_id", "workspace_name", "project_id"}, schema.Required)
	assert.Equal(t, "string", schema.Properties["no_code_module_id"].Type)
	assert.Equal(t, `^nocode-`, schema.Properties["no_code_module_id"].Pattern)
	assert.Equal(t, "boolean", schema.Properties["auto_apply"].Type)
	assert.JSONEq(t, "false", string(schema.Properties["auto_apply"].Default))
	require.NotNil(t, schema.AdditionalProperties)
	assert.NotNil(t, schema.AdditionalProperties.Not)

	require.NotNil(t, tool.Annotations)
	assert.True(t, *tool.Annotations.OpenWorldHint)
	assert.False(t, tool.Annotations.ReadOnlyHint)
	assert.True(t, *tool.Annotations.DestructiveHint)
}

func TestCreateNoCodeWorkspaceOutputSchema(t *testing.T) {
	schema := inputSchema(t, CreateNoCodeWorkspaceTool().OutputSchema)
	assert.Equal(t, []string{"workspace_id", "workspace_name", "project_id", "no_code_module_id", "auto_apply"}, schema.PropertyOrder)
	assert.Equal(t, schema.PropertyOrder, schema.Required)
}

func TestCreateNoCodeWorkspaceFuncRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name    string
		input   CreateNoCodeWorkspaceArguments
		wantErr string
	}{
		{name: "blank module", input: CreateNoCodeWorkspaceArguments{WorkspaceName: "workspace", ProjectID: "project"}, wantErr: "no_code_module_id must not be blank"},
		{name: "invalid module prefix", input: CreateNoCodeWorkspaceArguments{NoCodeModuleID: "mod-123", WorkspaceName: "workspace", ProjectID: "project"}, wantErr: "no_code_module_id must start with 'nocode-'"},
		{name: "blank workspace", input: CreateNoCodeWorkspaceArguments{NoCodeModuleID: "nocode-123", ProjectID: "project"}, wantErr: "workspace_name must not be blank"},
		{name: "blank project", input: CreateNoCodeWorkspaceArguments{NoCodeModuleID: "nocode-123", WorkspaceName: "workspace"}, wantErr: "project_id must not be blank"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := CreateNoCodeWorkspaceFunc(t.Context(), nil, test.input)
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestBuildNoCodeElicitationSchema(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)

	assert.Equal(t, []string{"name"}, schema.schema.Required)
	assert.Equal(t, []string{"name", "description"}, schema.schema.PropertyOrder)
	assert.Equal(t, "string", schema.schema.Properties["name"].Type)
	assert.Equal(t, "Required name", schema.schema.Properties["name"].Description)
	assert.Equal(t, "string", schema.schema.Properties["description"].Type)
}

func TestBuildNoCodeElicitationSchemaConvertsEnumOptions(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema([]*tfe.RegistryModuleVariable{
		{Name: "region", VariableType: "string", Options: []string{"us-east-1", "us-west-2"}},
		{Name: "count", VariableType: "number", Options: []string{"1.5", "invalid"}},
		{Name: "enabled", VariableType: "bool", Options: []string{"true", "false", "invalid"}},
	})
	require.NoError(t, err)

	assert.Equal(t, []any{"us-east-1", "us-west-2"}, schema.schema.Properties["region"].Enum)
	assert.Equal(t, []any{1.5}, schema.schema.Properties["count"].Enum)
	assert.Equal(t, []any{true, false}, schema.schema.Properties["enabled"].Enum)
}

func TestBuildNoCodeElicitationSchemaOmitsSensitiveVariablesWithFallbacks(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema([]*tfe.RegistryModuleVariable{
		{Name: "visible", VariableType: "string", Required: true},
		{Name: "optional_secret", VariableType: "string", Sensitive: true},
		{Name: "global_secret", VariableType: "string", Required: true, Sensitive: true, HasGlobal: true},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"visible"}, schema.variableNames)
	assert.NotContains(t, schema.schema.Properties, "optional_secret")
	assert.NotContains(t, schema.schema.Properties, "global_secret")
}

func TestBuildNoCodeElicitationSchemaRejectsRequiredSensitiveVariable(t *testing.T) {
	_, err := buildNoCodeElicitationSchema([]*tfe.RegistryModuleVariable{{
		Name:         "db_password",
		VariableType: "string",
		Required:     true,
		Sensitive:    true,
	}})

	require.EqualError(t, err, `required sensitive variable "db_password" cannot be collected through MCP form elicitation and has no global value; set it as sensitive in an HCP Terraform variable set that applies globally and retry, or create the workspace in the HCP Terraform UI`)
}

func TestExtractNoCodeVariables(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)

	variables, err := extractNoCodeVariables(map[string]any{"name": "example"}, schema)
	require.NoError(t, err)
	require.Len(t, variables, 1)
	assert.Equal(t, "name", variables[0].Key)
	assert.Equal(t, "example", variables[0].Value)

	variables, err = extractNoCodeVariables(map[string]any{"name": "example", "description": ""}, schema)
	require.NoError(t, err)
	assert.Len(t, variables, 1)
}

func TestProcessNoCodeElicitationResponse(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)

	for _, test := range []struct {
		action  string
		wantErr string
	}{
		{action: "decline", wantErr: "workspace creation declined by user"},
		{action: "cancel", wantErr: "workspace creation cancelled by user"},
		{action: "unknown", wantErr: "unexpected elicitation response action: unknown"},
	} {
		t.Run(test.action, func(t *testing.T) {
			_, err := processNoCodeElicitationResponse(&mcp.ElicitResult{Action: test.action}, schema)
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestCollectNoCodeVariablesSkipsElicitationForEmptyModule(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(nil)
	require.NoError(t, err)

	variables, inputResult, err := collectNoCodeVariables(nil, "nocode-123", schema)
	require.NoError(t, err)
	assert.Nil(t, variables)
	assert.Nil(t, inputResult)
}

func TestCollectNoCodeVariablesReturnsInputRequestFirst(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)

	for name, request := range map[string]*mcp.CallToolRequest{
		"nil request":  nil,
		"no responses": {Params: &mcp.CallToolParamsRaw{}},
	} {
		t.Run(name, func(t *testing.T) {
			variables, inputResult, err := collectNoCodeVariables(request, "nocode-123", schema)
			require.NoError(t, err)
			assert.Nil(t, variables)
			require.NotNil(t, inputResult)
			form, ok := inputResult.InputRequests[noCodeVariablesInputID].(*mcp.ElicitParams)
			require.True(t, ok, "expected an elicitation form input request")
			assert.Equal(t, "form", form.Mode)
			assert.Same(t, schema.schema, form.RequestedSchema)
			assert.Contains(t, form.Message, "nocode-123")
		})
	}
}

func TestCollectNoCodeVariablesUsesInputResponse(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)
	content := map[string]any{}
	for _, name := range schema.schema.Required {
		content[name] = testNoCodeValue(schema.schema.Properties[name].Type)
	}
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		InputResponses: mcp.InputResponseMap{
			noCodeVariablesInputID: &mcp.ElicitResult{Action: "accept", Content: content},
		},
	}}

	variables, inputResult, err := collectNoCodeVariables(request, "nocode-123", schema)
	require.NoError(t, err)
	assert.Nil(t, inputResult)
	assert.Len(t, variables, len(content))
}

func TestCollectNoCodeVariablesDeclined(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		InputResponses: mcp.InputResponseMap{
			noCodeVariablesInputID: &mcp.ElicitResult{Action: "decline"},
		},
	}}

	_, inputResult, err := collectNoCodeVariables(request, "nocode-123", schema)
	assert.Nil(t, inputResult)
	require.EqualError(t, err, "workspace creation declined by user")
}

func TestCollectNoCodeVariablesRejectsWrongResponse(t *testing.T) {
	schema, err := buildNoCodeElicitationSchema(testNoCodeModuleVariables())
	require.NoError(t, err)
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		InputResponses: mcp.InputResponseMap{"something_else": &mcp.ElicitResult{Action: "accept"}},
	}}

	_, _, err = collectNoCodeVariables(request, "nocode-123", schema)
	require.EqualError(t, err, "missing response for the variables form")
}

func testNoCodeValue(jsonType string) any {
	switch jsonType {
	case "number":
		return float64(1)
	case "boolean":
		return true
	default:
		return "value"
	}
}

func TestNoCodeWorkspaceResponseUsesWorkspaceValues(t *testing.T) {
	response := noCodeWorkspaceResponse(&tfe.Workspace{
		ID:        "ws-123",
		Name:      "created-workspace",
		AutoApply: true,
		Project:   &tfe.Project{ID: "prj-123"},
	}, "nocode-123")

	assert.Equal(t, CreateNoCodeWorkspaceResponse{
		WorkspaceID:    "ws-123",
		WorkspaceName:  "created-workspace",
		ProjectID:      "prj-123",
		NoCodeModuleID: "nocode-123",
		AutoApply:      true,
	}, response)
}

func TestNoCodeWorkspaceResponseHandlesMissingProject(t *testing.T) {
	response := noCodeWorkspaceResponse(&tfe.Workspace{ID: "ws-123", AutoApply: false}, "nocode-123")

	assert.Equal(t, "ws-123", response.WorkspaceID)
	assert.Empty(t, response.ProjectID)
	assert.False(t, response.AutoApply)
}

func TestNoCodeVariableConversions(t *testing.T) {
	tests := []struct {
		name         string
		variableType string
		value        any
		want         string
		wantError    string
	}{
		{name: "string", variableType: "string", value: "value", want: "value"},
		{name: "number", variableType: "number", value: float64(1.5), want: "1.5"},
		{name: "boolean", variableType: "boolean", value: true, want: "true"},
		{name: "invalid string", variableType: "string", value: true, wantError: "must be a string"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := convertNoCodeVariableValue("value", test.variableType, test.value)
			if test.wantError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func testNoCodeModuleVariables() []*tfe.RegistryModuleVariable {
	return []*tfe.RegistryModuleVariable{
		{
			Name:         "name",
			VariableType: "string",
			Description:  "Required name",
			Required:     true,
		},
		{
			Name:         "description",
			VariableType: "string",
		},
	}
}
