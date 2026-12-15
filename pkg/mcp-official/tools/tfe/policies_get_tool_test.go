// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hashicorp/go-tfe"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTFEPolicyDetailsTool(t *testing.T) {
	tool := GetTFEPolicyDetailsTool()

	assert.Equal(t, "get_tfe_policy_details", tool.Name)
	assert.Contains(t, tool.Description, "individually managed")
	assert.Contains(t, tool.Description, "get_policy_details")
	assert.Contains(t, tool.Description, "policies/")
	assert.Nil(t, tool.InputSchema, "get_tfe_policy_details relies on the SDK deriving its input schema")
	assert.Nil(t, tool.OutputSchema, "get_tfe_policy_details relies on the SDK deriving its scalar output schema")

	require.NotNil(t, tool.Annotations)
	assert.Equal(t, "Get TFC/TFE policy details", tool.Annotations.Title)
	require.NotNil(t, tool.Annotations.OpenWorldHint)
	assert.True(t, *tool.Annotations.OpenWorldHint)
	assert.True(t, tool.Annotations.ReadOnlyHint)
	require.NotNil(t, tool.Annotations.DestructiveHint)
	assert.False(t, *tool.Annotations.DestructiveHint)
}

func TestGetTFEPolicyDetailsArgumentsSchema(t *testing.T) {
	schema, err := jsonschema.For[GetTFEPolicyDetailsArguments](nil)
	require.NoError(t, err)

	assert.Equal(t, "object", schema.Type)
	assert.Equal(t, []string{"policy_id"}, schema.Required)
	policyID := schema.Properties["policy_id"]
	require.NotNil(t, policyID)
	assert.Equal(t, "string", policyID.Type)
	assert.Contains(t, policyID.Description, "pol-")
}

func TestGetTFEPolicyDetailsFuncRejectsBlankPolicyID(t *testing.T) {
	tests := []struct {
		name     string
		policyID string
	}{
		{name: "empty", policyID: ""},
		{name: "whitespace only", policyID: " \t\n "},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := GetTFEPolicyDetailsFunc(t.Context(), nil, GetTFEPolicyDetailsArguments{PolicyID: test.policyID})

			require.EqualError(t, err, "policy_id must not be blank")
		})
	}
}

func TestTFEPolicyDetailsCoversPolicyAttributes(t *testing.T) {
	assertMapsAllAttributes(t, reflect.TypeOf(tfe.Policy{}), reflect.TypeOf(TFEPolicyDetails{}), map[string]string{
		"Enforce": "deprecated in favor of EnforcementLevel",
	})
}

func TestTFEPolicyDetails(t *testing.T) {
	query := "data.terraform.main"
	updatedAt := time.Date(2026, time.December, 14, 10, 30, 0, 123, time.UTC)

	details := tfePolicyDetails(&tfe.Policy{
		ID:               "pol-123",
		Name:             "require-tags",
		Description:      "Requires owner tags",
		Kind:             tfe.OPA,
		EnforcementLevel: tfe.EnforcementMandatory,
		PolicySetCount:   2,
		Query:            &query,
		UpdatedAt:        updatedAt,
		Organization:     &tfe.Organization{Name: "example-org"},
	})

	assert.Equal(t, &TFEPolicyDetails{
		ID:               "pol-123",
		Name:             "require-tags",
		Description:      "Requires owner tags",
		Kind:             "opa",
		EnforcementLevel: "mandatory",
		PolicySetCount:   2,
		Query:            query,
		UpdatedAt:        updatedAt.Format(time.RFC3339Nano),
		OrganizationName: "example-org",
	}, details)

	minimal := tfePolicyDetails(&tfe.Policy{ID: "pol-456", Name: "minimal"})
	assert.Empty(t, minimal.Query)
	assert.Empty(t, minimal.UpdatedAt)
	assert.Empty(t, minimal.OrganizationName)
}
