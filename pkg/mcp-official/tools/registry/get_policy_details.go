// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"text/template"

	"github.com/google/jsonschema-go/jsonschema"
	registryapi "github.com/hashicorp/terraform-mcp-server/pkg/client"
	"github.com/hashicorp/terraform-mcp-server/pkg/logging"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/client"
	"github.com/hashicorp/terraform-mcp-server/pkg/utils"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
)

type GetPolicyDetailsArguments struct {
	TerraformPolicyID string `json:"terraform_policy_id" jsonschema:"Matching terraform_policy_id retrieved from search_policies, e.g. 'policies/hashicorp/CIS-Policy-Set-for-AWS-Terraform/1.0.1'"`
}

func GetPolicyDetailsTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "get_policy_details",
		Description: "Fetches up-to-date documentation for a public Terraform Registry policy whose ID starts with 'policies/'. You must call 'search_policies' first to obtain the exact terraform_policy_id. For an authenticated Terraform Cloud or Enterprise policy ID that starts with 'pol-', use 'get_tfe_policy_details'.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Fetch detailed Terraform policy documentation using a terraform_policy_id",
			OpenWorldHint:   jsonschema.Ptr(true),
			ReadOnlyHint:    true,
			DestructiveHint: jsonschema.Ptr(false),
		},
	}
}

// GetPolicyDetailsFunc returns the get_policy_details handler.
// Logs from the shared registry client are forwarded to logger.
func GetPolicyDetailsFunc(logger *slog.Logger) mcp.ToolHandlerFor[GetPolicyDetailsArguments, any] {
	logrusLogger := logging.WrapSlog(logger)
	return func(ctx context.Context, request *mcp.CallToolRequest, input GetPolicyDetailsArguments) (*mcp.CallToolResult, any, error) {
		return getPolicyDetails(ctx, request, input, logrusLogger)
	}
}

func getPolicyDetails(ctx context.Context, request *mcp.CallToolRequest, input GetPolicyDetailsArguments, logger *log.Logger) (*mcp.CallToolResult, any, error) {
	terraformPolicyID := strings.TrimSpace(input.TerraformPolicyID)
	if terraformPolicyID == "" {
		return nil, nil, fmt.Errorf("terraform_policy_id cannot be empty - use search_policies first to find valid policy IDs")
	}

	httpClient, err := client.GetHttpClient(ctx, client.SessionIDFromRequest(request))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get http client for public Terraform registry: %w", err)
	}

	uri := (&url.URL{
		Path:     terraformPolicyID,
		RawQuery: url.Values{"include": {"policies,policy-modules,policy-library"}}.Encode(),
	}).String()
	policyResponse, err := registryapi.SendRegistryCall(ctx, httpClient, http.MethodGet, uri, logger, "v2")
	if err != nil {
		return nil, nil, fmt.Errorf("getting policy %s: %w - verify the terraform_policy_id is correct or use search_policies to find valid IDs", terraformPolicyID, err)
	}

	var policyDetails registryapi.TerraformPolicyDetails
	if err := json.Unmarshal(policyResponse, &policyDetails); err != nil {
		return nil, nil, fmt.Errorf("failed to parse policy details for %s", terraformPolicyID)
	}

	policyData := formatPolicyDetails(policyDetails, terraformPolicyID, logger)
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: policyData}},
	}, nil, nil
}

func formatPolicyDetails(policyDetails registryapi.TerraformPolicyDetails, terraformPolicyID string, logger *log.Logger) string {
	readme := strings.TrimSpace(utils.ExtractReadme(policyDetails.Data.Attributes.Readme))
	readme = strings.TrimSpace(strings.TrimSuffix(readme, "---"))

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("## Policy details about %s \n\n%s\n\n", terraformPolicyID, readme))

	var policyList strings.Builder
	var moduleList strings.Builder
	for _, policy := range policyDetails.Included {
		if policy.Type == "policy-modules" {
			const moduleTemplate = `
module "{{.Name}}" {
	source = "https://registry.terraform.io/v2/{{.PolicyID}}/policy-module/{{.Name}}.sentinel?checksum=sha256:{{.Shasum}}"
}
`
			templateData := struct {
				Name     string
				PolicyID string
				Shasum   string
			}{
				Name:     policy.Attributes.Name,
				PolicyID: terraformPolicyID,
				Shasum:   policy.Attributes.Shasum,
			}
			if err := template.Must(template.New("module").Parse(moduleTemplate)).Execute(&moduleList, templateData); err != nil {
				logger.WithError(err).Error("failed to render module template")
			}
		}

		if policy.Type == "policies" {
			policyList.WriteString(fmt.Sprintf("- POLICY_NAME: %s\n- POLICY_CHECKSUM: sha256:%s\n", policy.Attributes.Name, policy.Attributes.Shasum))
			policyList.WriteString("\n---\n")
		}
	}

	builder.WriteString("---\n\n")
	builder.WriteString("## Usage\n\n")
	builder.WriteString("Generate the content for a HashiCorp Configuration Language (HCL) file named `policies.hcl`. This file should define a set of policies. For each policy provided, create a distinct policy block using the following template.\n")
	builder.WriteString("\n```hcl\n")

	const hclTemplate = `
{{- if .ModuleList }}
{{ .ModuleList }}
{{- end }}
policy "<<POLICY_NAME>>" {
  source = "https://registry.terraform.io/v2/{{ .TerraformPolicyID }}/policy/<<POLICY_NAME>>.sentinel?checksum=<<POLICY_CHECKSUM>>"
  enforcement_level = "advisory"
}
`
	templateData := struct {
		ModuleList        string
		TerraformPolicyID string
	}{
		ModuleList:        moduleList.String(),
		TerraformPolicyID: terraformPolicyID,
	}
	var hclBuilder strings.Builder
	if err := template.Must(template.New("hclPolicy").Parse(hclTemplate)).Execute(&hclBuilder, templateData); err != nil {
		logger.WithError(err).Error("failed to render HCL policy template")
	}

	builder.WriteString(hclBuilder.String())
	builder.WriteString("\n```\n")
	builder.WriteString(fmt.Sprintf("Available policies with SHA for %s are: \n\n", terraformPolicyID))
	builder.WriteString(policyList.String())

	return builder.String()
}
