// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hashicorp/go-tfe"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CreateNoCodeWorkspaceArguments holds the inputs for creating a no-code workspace.
type CreateNoCodeWorkspaceArguments struct {
	NoCodeModuleID string `json:"no_code_module_id"`
	WorkspaceName  string `json:"workspace_name"`
	ProjectID      string `json:"project_id"`
	AutoApply      bool   `json:"auto_apply,omitempty"`
}

// CreateNoCodeWorkspaceResponse reports the no-code workspace created by the tool.
type CreateNoCodeWorkspaceResponse struct {
	WorkspaceID    string `json:"workspace_id"`
	WorkspaceName  string `json:"workspace_name"`
	ProjectID      string `json:"project_id"`
	NoCodeModuleID string `json:"no_code_module_id"`
	AutoApply      bool   `json:"auto_apply"`
}

// CreateNoCodeWorkspaceTool describes the create_no_code_workspace tool.
func CreateNoCodeWorkspaceTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "create_no_code_workspace",
		Description: "Creates a new Terraform No Code module workspace. The tool uses MCP elicitation to discover and collect required variables from the user.",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"no_code_module_id": {
					Type:        "string",
					Description: "The ID of the No Code module to create a workspace for",
					Pattern:     `^nocode-`,
				},
				"workspace_name": {
					Type:        "string",
					Description: "The name of the workspace to create",
				},
				"project_id": {
					Type:        "string",
					Description: "The ID of the project to use",
				},
				"auto_apply": {
					Type:        "boolean",
					Description: "Whether to automatically apply changes in the workspace",
					Default:     json.RawMessage("false"),
				},
			},
			PropertyOrder:        []string{"no_code_module_id", "workspace_name", "project_id", "auto_apply"},
			Required:             []string{"no_code_module_id", "workspace_name", "project_id"},
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
		OutputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"workspace_id":      {Type: "string"},
				"workspace_name":    {Type: "string"},
				"project_id":        {Type: "string"},
				"no_code_module_id": {Type: "string"},
				"auto_apply":        {Type: "boolean"},
			},
			PropertyOrder:        []string{"workspace_id", "workspace_name", "project_id", "no_code_module_id", "auto_apply"},
			Required:             []string{"workspace_id", "workspace_name", "project_id", "no_code_module_id", "auto_apply"},
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
		Annotations: &mcp.ToolAnnotations{
			Title:           "Create a No Code module workspace",
			OpenWorldHint:   jsonschema.Ptr(true),
			ReadOnlyHint:    false,
			DestructiveHint: jsonschema.Ptr(true),
		},
	}
}

func CreateNoCodeWorkspaceFunc(ctx context.Context, request *mcp.CallToolRequest, input CreateNoCodeWorkspaceArguments) (*mcp.CallToolResult, *CreateNoCodeWorkspaceResponse, error) {
	noCodeModuleID := strings.TrimSpace(input.NoCodeModuleID)
	if noCodeModuleID == "" {
		return nil, nil, fmt.Errorf("no_code_module_id must not be blank")
	}
	if !strings.HasPrefix(noCodeModuleID, "nocode-") {
		return nil, nil, fmt.Errorf("no_code_module_id must start with 'nocode-'")
	}

	workspaceName := strings.TrimSpace(input.WorkspaceName)
	if workspaceName == "" {
		return nil, nil, fmt.Errorf("workspace_name must not be blank")
	}
	projectID := strings.TrimSpace(input.ProjectID)
	if projectID == "" {
		return nil, nil, fmt.Errorf("project_id must not be blank")
	}

	tfeClient, err := client.GetTfeClient(ctx, client.SessionIDFromRequest(request))
	if err != nil {
		return nil, nil, fmt.Errorf("getting Terraform client: %w", err)
	}

	project, moduleVariables, err := fetchNoCodeModuleData(ctx, tfeClient, projectID, noCodeModuleID)
	if err != nil {
		return nil, nil, err
	}

	elicitationSchema, err := buildNoCodeElicitationSchema(moduleVariables)
	if err != nil {
		return nil, nil, err
	}
	variables, inputResult, err := collectNoCodeVariables(request, noCodeModuleID, elicitationSchema)
	if err != nil || inputResult != nil {
		return inputResult, nil, err
	}

	workspace, err := tfeClient.RegistryNoCodeModules.CreateWorkspace(ctx, noCodeModuleID, &tfe.RegistryNoCodeModuleCreateWorkspaceOptions{
		Name:      workspaceName,
		Project:   project,
		Variables: variables,
		AutoApply: tfe.Bool(input.AutoApply),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("creating No Code module workspace %q: %w", workspaceName, err)
	}

	response := noCodeWorkspaceResponse(workspace, noCodeModuleID)
	return nil, &response, nil
}

type noCodeElicitationSchema struct {
	schema        *jsonschema.Schema
	variableNames []string
	requiredSet   map[string]struct{}
}

// noCodeVariablesInputID is the input request ID for the variables form.
const noCodeVariablesInputID = "no_code_variables"

// protocolVersion20260728 is the first protocol version where clients handle
// input requests themselves.
const protocolVersion20260728 = "2026-07-28"

// collectNoCodeVariables asks for the module's variables with an input request
// instead of sending an elicitation, since clients on 2026-07-28 or later don't
// accept server-initiated requests. The first call returns the form,
// and the client retries with the answer in InputResponses. go-sdk turns it
// into a normal elicitation for older clients so both work.
func collectNoCodeVariables(request *mcp.CallToolRequest, noCodeModuleID string, schema *noCodeElicitationSchema) ([]*tfe.Variable, *mcp.CallToolResult, error) {
	if len(schema.variableNames) == 0 {
		return nil, nil, nil
	}

	if request == nil || request.Params == nil || len(request.Params.InputResponses) == 0 {
		if !clientCanAnswerForm(request) {
			return nil, nil, fmt.Errorf("client does not support elicitation")
		}
		return nil, &mcp.CallToolResult{
			InputRequests: mcp.InputRequestMap{
				noCodeVariablesInputID: &mcp.ElicitParams{
					Mode:            "form",
					Message:         fmt.Sprintf("The No Code module '%s' requires %d variable(s) to create the workspace. Please provide values for the required variables.", noCodeModuleID, len(schema.schema.Required)),
					RequestedSchema: schema.schema,
				},
			},
		}, nil
	}

	response, ok := request.Params.InputResponses[noCodeVariablesInputID].(*mcp.ElicitResult)
	if !ok || response == nil {
		return nil, nil, fmt.Errorf("missing response for the variables form")
	}
	variables, err := processNoCodeElicitationResponse(response, schema)
	return variables, nil, err
}

// clientCanAnswerForm reports whether the client can fill in the form. Clients
// on 2026-07-28 or later answer input requests directly. Older clients need the
// elicitation capability and a session to get it, which stateless mode doesn't
// have.
func clientCanAnswerForm(request *mcp.CallToolRequest) bool {
	if request == nil {
		return true
	}
	session, ok := request.GetSession().(*mcp.ServerSession)
	if !ok || session == nil {
		return true
	}
	params := session.InitializeParams()
	if params == nil {
		return false
	}
	if params.ProtocolVersion >= protocolVersion20260728 {
		return true
	}
	return params.Capabilities != nil && params.Capabilities.Elicitation != nil
}

func noCodeWorkspaceResponse(workspace *tfe.Workspace, noCodeModuleID string) CreateNoCodeWorkspaceResponse {
	response := CreateNoCodeWorkspaceResponse{
		NoCodeModuleID: noCodeModuleID,
	}
	if workspace == nil {
		return response
	}

	response.WorkspaceID = workspace.ID
	response.WorkspaceName = workspace.Name
	response.AutoApply = workspace.AutoApply
	if workspace.Project != nil {
		response.ProjectID = workspace.Project.ID
	}
	return response
}

func mapTerraformTypeToJSON(terraformType string) string {
	switch terraformType {
	case "string", "number":
		return terraformType
	case "bool":
		return "boolean"
	default:
		return "string"
	}
}

func fetchNoCodeModuleData(ctx context.Context, tfeClient *tfe.Client, projectID, noCodeModuleID string) (*tfe.Project, []*tfe.RegistryModuleVariable, error) {
	project, err := tfeClient.Projects.Read(ctx, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("reading project %q: %w", projectID, err)
	}

	noCodeModule, err := tfeClient.RegistryNoCodeModules.Read(ctx, noCodeModuleID, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("reading No Code module %q: %w", noCodeModuleID, err)
	}

	moduleVariables, err := tfeClient.RegistryNoCodeModules.ReadVariables(ctx, noCodeModuleID, noCodeModule.VersionPin, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("reading variables for No Code module %q: %w", noCodeModuleID, err)
	}

	return project, moduleVariables.Items, nil
}

func buildNoCodeElicitationSchema(inputVariables []*tfe.RegistryModuleVariable) (*noCodeElicitationSchema, error) {
	properties := make(map[string]*jsonschema.Schema, len(inputVariables))
	variableNames := make([]string, 0, len(inputVariables))
	required := make([]string, 0, len(inputVariables))
	requiredSet := make(map[string]struct{}, len(inputVariables))

	for _, inputVariable := range inputVariables {
		// Form elicitation cannot collect secrets; omit values the module or a global variable can supply.
		if inputVariable.Sensitive {
			if inputVariable.Required && !inputVariable.HasGlobal {
				return nil, fmt.Errorf("required sensitive variable %q cannot be collected through MCP form elicitation and has no global value; set it as sensitive in an HCP Terraform variable set that applies globally and retry, or create the workspace in the HCP Terraform UI", inputVariable.Name)
			}
			continue
		}

		property := &jsonschema.Schema{
			Type:        mapTerraformTypeToJSON(inputVariable.VariableType),
			Title:       inputVariable.Name,
			Description: inputVariable.Description,
		}
		if enumOptions := noCodeEnumOptions(inputVariable.VariableType, inputVariable.Options); enumOptions != nil {
			property.Enum = enumOptions
		}
		properties[inputVariable.Name] = property
		variableNames = append(variableNames, inputVariable.Name)
		if inputVariable.Required {
			required = append(required, inputVariable.Name)
			requiredSet[inputVariable.Name] = struct{}{}
		}
	}

	return &noCodeElicitationSchema{
		schema: &jsonschema.Schema{
			Type:          "object",
			Properties:    properties,
			PropertyOrder: variableNames,
			Required:      required,
		},
		variableNames: variableNames,
		requiredSet:   requiredSet,
	}, nil
}

func noCodeEnumOptions(variableType string, options []string) []any {
	if len(options) == 0 {
		return nil
	}

	switch variableType {
	case "number":
		values := convertNoCodeFloatEnum(options)
		if len(values) == 0 {
			return nil
		}
		result := make([]any, len(values))
		for i, value := range values {
			result[i] = value
		}
		return result
	case "bool":
		values := convertNoCodeBoolEnum(options)
		if len(values) == 0 {
			return nil
		}
		result := make([]any, len(values))
		for i, value := range values {
			result[i] = value
		}
		return result
	default:
		result := make([]any, len(options))
		for i, value := range options {
			result[i] = value
		}
		return result
	}
}

func processNoCodeElicitationResponse(result *mcp.ElicitResult, schema *noCodeElicitationSchema) ([]*tfe.Variable, error) {
	switch result.Action {
	case "decline":
		return nil, fmt.Errorf("workspace creation declined by user")
	case "cancel":
		return nil, fmt.Errorf("workspace creation cancelled by user")
	case "accept":
		return extractNoCodeVariables(result.Content, schema)
	default:
		return nil, fmt.Errorf("unexpected elicitation response action: %s", result.Action)
	}
}

func extractNoCodeVariables(content map[string]any, schema *noCodeElicitationSchema) ([]*tfe.Variable, error) {
	variables := make([]*tfe.Variable, 0, len(schema.variableNames))
	for _, name := range schema.variableNames {
		value, exists := content[name]
		if !exists {
			if _, required := schema.requiredSet[name]; required {
				return nil, fmt.Errorf("required variable '%s' is missing from response", name)
			}
			continue
		}
		if stringValue, ok := value.(string); ok && stringValue == "" {
			if _, required := schema.requiredSet[name]; !required {
				continue
			}
		}

		property := schema.schema.Properties[name]
		converted, err := convertNoCodeVariableValue(name, property.Type, value)
		if err != nil {
			return nil, err
		}
		variables = append(variables, &tfe.Variable{Key: name, Value: converted, Category: tfe.CategoryTerraform})
	}
	return variables, nil
}

func convertNoCodeVariableValue(name, variableType string, value any) (string, error) {
	switch variableType {
	case "string":
		stringValue, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("variable '%s' must be a string, got %T", name, value)
		}
		if stringValue == "" {
			return "", fmt.Errorf("variable '%s' cannot be empty", name)
		}
		return stringValue, nil
	case "number":
		switch number := value.(type) {
		case float64:
			return fmt.Sprintf("%v", number), nil
		case int:
			return fmt.Sprintf("%d", number), nil
		case string:
			return number, nil
		default:
			return "", fmt.Errorf("variable '%s' must be a number, got %T", name, value)
		}
	case "boolean":
		boolean, ok := value.(bool)
		if !ok {
			return "", fmt.Errorf("variable '%s' must be a boolean, got %T", name, value)
		}
		return strconv.FormatBool(boolean), nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("marshaling variable %q: %w", name, err)
		}
		return string(data), nil
	}
}

func convertNoCodeFloatEnum(options []string) []float64 {
	values := make([]float64, 0, len(options))
	for _, option := range options {
		value, err := strconv.ParseFloat(option, 64)
		if err == nil {
			values = append(values, value)
		}
	}
	return values
}

func convertNoCodeBoolEnum(options []string) []bool {
	values := make([]bool, 0, len(options))
	for _, option := range options {
		value, err := strconv.ParseBool(option)
		if err == nil {
			values = append(values, value)
		}
	}
	return values
}
