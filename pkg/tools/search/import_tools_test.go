// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/go-tfe"

	"github.com/stretchr/testify/require"
)

type importRewriteTransport struct {
	backend *url.URL
	next    http.RoundTripper
}

func (tr importRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme, copy.URL.Host, copy.Host = tr.backend.Scheme, tr.backend.Host, tr.backend.Host
	return tr.next.RoundTrip(copy)
}

// All requests are GETs against a synthetic backend; no CLI or HCP Run is
// started. The Plan JSON contains values that must never be copied into MCP.
func importWireBackend(t *testing.T, status, planStatus string) (*httptest.Server, *int) {
	return importWireBackendForListType(t, status, planStatus, "aws_s3_buckets")
}

func importWireBackendForListType(t *testing.T, status, planStatus, listType string) (*httptest.Server, *int) {
	return importWireBackendWithPlan(t, status, planStatus, listType, "")
}

func importWireBackendWithPlan(t *testing.T, status, planStatus, listType, planJSON string) (*httptest.Server, *int) {
	return importWireBackendWithPlanAndProvider(t, status, planStatus, listType, planJSON, "hashicorp", "aws")
}

func importWireBackendWithPlanAndProvider(t *testing.T, status, planStatus, listType, planJSON, providerNamespace, providerName string) (*httptest.Server, *int) {
	t.Helper()
	planJSONReads := new(int)
	var backend *httptest.Server
	backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/api/v2/ping":
			w.WriteHeader(http.StatusOK)
		case "/api/v2/queries/qry-example":
			_, _ = fmt.Fprintf(w, `{"data":{"type":"queries","id":"qry-example","attributes":{"status":"finished","generate-config-out":true,"log-read-url":%q},"relationships":{"workspace":{"data":{"type":"workspaces","id":"ws-source"}},"no-code-query":{"data":{"type":"no-code-queries","id":"ncqry-test"}}}}}`, backend.URL+"/logs?X-Amz-Signature=signed-secret-sentinel")
		case "/api/v2/workspaces/ws-source":
			_, _ = fmt.Fprint(w, `{"data":{"type":"workspaces","id":"ws-source","attributes":{"name":"source"},"relationships":{"organization":{"data":{"type":"organizations","id":"org"}}}}}`)
		case "/api/v2/search/no-code-query/ncqry-test":
			_, _ = fmt.Fprintf(w, `{"data":{"id":"ncqry-test","attributes":{"no-code-query-providers":[{"namespace":%q,"name":%q,"version":"6.66.0","no-code-query-resources":[{"body":{"resource_type":%q}}]}]},"relationships":{"workspace":{"data":{"id":"ws-source"}}}}}`, providerNamespace, providerName, listType)
		case "/logs":
			address := "list." + listType + ".all"
			identity := map[string]any{"bucket": "sample"}
			if listType == "aws_sqs_queue" {
				identity = map[string]any{"url": "https://example.invalid/queue"}
			}
			found := map[string]any{"address": address, "resource_type": listType, "display_name": "sample", "identity": identity, "identity_version": 0}
			if listType == "aws_s3_buckets" {
				found["config"] = `resource "aws_s3_bucket" "sample" {}`
				found["import_config"] = `import { to = aws_s3_bucket.sample id = "review-before-use" }`
				found["resource_object"] = map[string]any{
					"password": "resource-object-secret-sentinel",
					"tags_all": map[string]any{"inherited": "yes"},
					"tags": map[string]any{
						"team":   "search",
						"nested": map[string]any{"secret": "nested-tag-secret-sentinel"},
					},
				}
			}
			foundJSON, _ := json.Marshal(map[string]any{"type": "list_resource_found", "list_resource_found": found})
			completeJSON, _ := json.Marshal(map[string]any{"type": "list_complete", "list_complete": map[string]any{"address": address, "resource_type": listType, "total": 1}})
			body := []byte("\x02Starting query\n" + `{"type":"provider_installation_start","provider":"aws"}` + "\n" + string(foundJSON) + "\n" + string(completeJSON) + "\n\x03")
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			if offset < len(body) {
				_, _ = w.Write(body[offset:min(len(body), offset+limit)])
			}
		case "/api/v2/organizations/org/workspaces/target":
			_, _ = fmt.Fprint(w, `{"data":{"type":"workspaces","id":"ws-example","attributes":{"name":"target","execution-mode":"remote","terraform-version":"1.14.0"},"relationships":{"organization":{"data":{"type":"organizations","id":"org"}}}}}`)
		case "/api/v2/workspaces/ws-example/current-state-version":
			w.WriteHeader(http.StatusNotFound)
		case "/api/v2/runs/run-example":
			_, _ = fmt.Fprintf(w, `{"data":{"type":"runs","id":"run-example","attributes":{"status":%q,"plan-only":true,"auto-apply":false},"relationships":{"workspace":{"data":{"type":"workspaces","id":"ws-example"}},"plan":{"data":{"type":"plans","id":"plan-example"}},"configuration-version":{"data":{"type":"configuration-versions","id":"cv-example"}}}}}`, status)
		case "/api/v2/plans/plan-example":
			_, _ = fmt.Fprintf(w, `{"data":{"type":"plans","id":"plan-example","attributes":{"status":%q}}}`, planStatus)
		case "/api/v2/plans/plan-example/json-output":
			*planJSONReads++
			if planJSON == "__EMPTY__" {
				return
			}
			if planJSON == "" {
				planJSON = `{"format_version":"1.2","terraform_version":"1.14.0","complete":true,"errored":false,"planned_values":{"root_module":{"resources":[{"address":"aws_s3_bucket.sample","identity_schema_version":0}]}},"resource_changes":[{"address":"aws_s3_bucket.sample","mode":"managed","type":"aws_s3_bucket","provider_name":"registry.terraform.io/hashicorp/aws","change":{"actions":["no-op"],"importing":{"id":"private-import-id-sentinel"},"after_identity":{"bucket":"sample"}}}],"output_changes":{"stable":{"actions":["no-op"]}},"deferred_changes":[],"resource_drift":[]}`
			}
			_, _ = fmt.Fprint(w, planJSON)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(backend.Close)
	return backend, planJSONReads
}

func TestImportToolsCanonicalizeMixedCaseQueryProviderThroughLockAndPlan(t *testing.T) {
	backend, _ := importWireBackendWithPlanAndProvider(t, "planned_and_finished", "finished", "aws_s3_buckets", "", "HashiCorp", "AWS")
	c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
	require.NoError(t, err)

	provider := queryResultProvider{Source: "registry.terraform.io/hashicorp/aws", Version: "6.66.0"}
	identity := map[string]any{"bucket": "sample"}
	marker, err := queryResultMarker("qry-example", provider, "aws_s3_buckets", identity)
	require.NoError(t, err)
	bindings := []ImportBinding{{QueryResultMarker: marker, TargetAddress: "aws_s3_bucket.sample"}}

	prepared, err := ReadPrepareImport(context.Background(), c, PrepareImportInput{
		OrganizationName: "org",
		WorkspaceName:    "target",
		QueryRunID:       "qry-example",
		Selections:       []ImportSelection{{QueryResultMarker: marker, ManagedType: "aws_s3_bucket"}},
		LockedProviders:  map[string]string{provider.Source: "6.66.0"},
	})
	require.NoError(t, err)
	require.Equal(t, "prepared", prepared.Status)
	require.Equal(t, provider.Source, prepared.Types[0].ProviderSource)
	require.Equal(t, provider, prepared.ImportContext.Providers["aws_s3_buckets"])
	require.Equal(t, map[string]string{provider.Source: "6.66.0"}, prepared.ImportContext.LockedProviders)

	verified, err := ReadVerifyImportPlan(context.Background(), c, VerifyImportInput{
		OrganizationName: "org",
		WorkspaceName:    "target",
		RunID:            "run-example",
		ImportContext:    prepared.ImportContext,
		Bindings:         bindings,
	})
	require.NoError(t, err)
	require.Equal(t, "plan_available", verified.Status)
	require.Equal(t, 1, verified.Changes["none"])
	require.Equal(t, 1, verified.ObjectIdentity["matched"])
	require.Empty(t, verified.Attention)
}

func TestImportRunUIURLOnlyForKnownHTTPSBrowserHosts(t *testing.T) {
	for _, tc := range []struct {
		base, org, workspace, runID, want string
	}{
		{"https://app.terraform.io/api/v2/", "my-org", "my_workspace", "run-example", "https://app.terraform.io/app/my-org/workspaces/my_workspace/runs/run-example"},
		{"https://app.staging.terraform.io/api/v2/", "my-org", "my_workspace", "run-example", "https://app.staging.terraform.io/app/my-org/workspaces/my_workspace/runs/run-example"},
		{"http://app.terraform.io/api/v2/", "my-org", "my_workspace", "run-example", ""},
		{"https://user:secret@app.terraform.io/api/v2/", "my-org", "my_workspace", "run-example", ""},
		{"https://app.terraform.io/api/v2/?token=secret", "my-org", "my_workspace", "run-example", ""},
		{"https://app.terraform.io/api/v2/#secret", "my-org", "my_workspace", "run-example", ""},
		{"https://app.terraform.io:8443/api/v2/", "my-org", "my_workspace", "run-example", ""},
		{"https://api.internal.example/api/v2/", "my-org", "my_workspace", "run-example", ""},
		{"https://app.terraform.io.evil.example/api/v2/", "my-org", "my_workspace", "run-example", ""},
		{"https://app.terraform.io/api/v2/", "bad/org", "my_workspace", "run-example", "https://app.terraform.io/app/bad%2Forg/workspaces/my_workspace/runs/run-example"},
		{"https://app.terraform.io/api/v2/", "my-org", "my_workspace", "opaque?run", "https://app.terraform.io/app/my-org/workspaces/my_workspace/runs/opaque%3Frun"},
		{"https://app.terraform.io/api/v2/", "", "my_workspace", "opaque-run", ""},
	} {
		t.Run(tc.base+"/"+tc.org+"/"+tc.runID, func(t *testing.T) {
			base, err := url.Parse(tc.base)
			require.NoError(t, err)
			require.Equal(t, tc.want, importRunUIURL(*base, tc.org, tc.workspace, tc.runID))
		})
	}
}

func TestVerifyImportPlanReturnsKnownHostRunUIURLAfterAssociationCheck(t *testing.T) {
	backend, _ := importWireBackend(t, "planned_and_finished", "finished")
	backendURL, err := url.Parse(backend.URL)
	require.NoError(t, err)
	// Keep all API reads inside the mock while exercising the trusted staging
	// HCP address from which a browser Run URL can be constructed.
	c, err := tfe.NewClient(&tfe.Config{Address: "https://app.staging.terraform.io", Token: "test-token", HTTPClient: &http.Client{Transport: importRewriteTransport{backend: backendURL, next: http.DefaultTransport}}})
	require.NoError(t, err)
	importContext, bindings, _ := importTestImportContext(t)
	result, err := ReadVerifyImportPlan(context.Background(), c, VerifyImportInput{OrganizationName: "org", WorkspaceName: "target", RunID: "run-example", ImportContext: importContext, Bindings: bindings})
	require.NoError(t, err)
	require.Equal(t, "plan_available", result.Status)
	require.Equal(t, "plan-example", result.PlanID)
	require.Equal(t, "https://app.staging.terraform.io/app/org/workspaces/target/runs/run-example", result.RunUIURL)
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"run_ui_url":"https://app.staging.terraform.io/app/org/workspaces/target/runs/run-example"`)
}

func TestPrepareImportKeepsSameNameSearchListAndManagedType(t *testing.T) {
	backend, _ := importWireBackendForListType(t, "planned_and_finished", "finished", "aws_sqs_queue")
	c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
	require.NoError(t, err)
	provider := queryResultProvider{Source: "registry.terraform.io/hashicorp/aws", Version: "6.66.0"}
	identity := map[string]any{"url": "https://example.invalid/queue"}
	marker, err := queryResultMarker("qry-example", provider, "aws_sqs_queue", identity)
	require.NoError(t, err)
	input := PrepareImportInput{
		OrganizationName: "org", WorkspaceName: "target", QueryRunID: "qry-example",
		Selections:      []ImportSelection{{QueryResultMarker: marker, ManagedType: "aws_sqs_queue"}},
		LockedProviders: map[string]string{provider.Source: "6.18.0"},
	}
	prepared, err := ReadPrepareImport(context.Background(), c, input)
	require.NoError(t, err)
	require.Equal(t, "prepared", prepared.Status)
	require.Len(t, prepared.SelectedResults, 1)
	require.Equal(t, "aws_sqs_queue", prepared.SelectedResults[0].ResourceType)
	require.Equal(t, "aws_sqs_queue", prepared.ImportContext.SelectedResults[0].ListType)
	require.Equal(t, "aws_sqs_queue", prepared.ImportContext.SelectedResults[0].ManagedType)
	require.Equal(t, "6.66.0", prepared.Types[0].SearchProviderVersion)
	require.Equal(t, "6.18.0", prepared.Types[0].LockedProviderVersion)
	require.Equal(t, "unknown", prepared.Types[0].ManagedTypeSupport, "no historical target schema was read")
	for _, hint := range []string{"confirmed existing local tree", "exact locked provider releases", "effective provider scope", "returned drafts and historical schema", "review changed files"} {
		require.Contains(t, prepared.NextAction, hint)
	}
	require.Contains(t, prepared.NextAction, "speculative Plan requires separate approval")
	for _, forbidden := range []string{"terraform plan -no-color", "get_plan_json_output", "plan_only=true", "authentication", "Run URL", "terraform apply"} {
		require.NotContains(t, prepared.NextAction, forbidden)
	}
	for _, guidance := range []string{prepared.NextAction, PrepareImportDescription, VerifyImportPlanDescription} {
		for _, name := range []string{"TF_TOKEN_", "TFE_ADDRESS", "TFE_HOSTNAME", "TFE_TOKEN"} {
			require.NotContains(t, guidance, name)
		}
	}
	for _, name := range []string{"TF_CLOUD_", "TF_WORKSPACE", "TF_MCP_IMPORT_WORKSPACE"} {
		require.NotContains(t, prepared.NextAction, name, "tool output must not prescribe CLI environment overrides")
	}
	require.Contains(t, PrepareImportDescription, "TF_MCP_IMPORT_WORKSPACE")
	require.Contains(t, VerifyImportPlanDescription, "requests confirmation")
	require.NotContains(t, prepared.NextAction, ".envrc")
	require.Contains(t, PrepareImportDescription, "does not read")
	require.Contains(t, PrepareImportDescription, "exact provider releases")
	require.Contains(t, PrepareImportDescription, "custom/private sources require")
	require.Contains(t, PrepareImportDescription, "Search list types do not prove managed types")
	require.Contains(t, VerifyImportPlanDescription, "search for or substitute")
	require.Contains(t, VerifyImportPlanDescription, "continue to terraform apply")
	require.Contains(t, VerifyImportPlanDescription, "terraform import or apply_run")

	input.LockedProviders = map[string]string{"registry.example.com/hashicorp/aws": "6.18.0"}
	blocked, err := ReadPrepareImport(context.Background(), c, input)
	require.Nil(t, blocked)
	require.ErrorContains(t, err, "lock_versions_invalid")
	require.ErrorContains(t, err, `"registry.terraform.io/hashicorp/aws"`)
	input.LockedProviders = map[string]string{provider.Source: "6.18.0"}

	input.Selections[0].ManagedType = "google_sqs_queue"
	blocked, err = ReadPrepareImport(context.Background(), c, input)
	require.Nil(t, blocked)
	require.EqualError(t, err, "selection_invalid", "provider-source mismatch still fails")

	input.Selections[0].ManagedType = "aws_sqs_queue"
	input.Selections[0].QueryResultMarker, err = queryResultMarker("qry-other", provider, "aws_sqs_queue", identity)
	require.NoError(t, err)
	blocked, err = ReadPrepareImport(context.Background(), c, input)
	require.Nil(t, blocked)
	require.EqualError(t, err, "selection_invalid", "unknown QueryRun marker still fails")
}

func TestVerifyImportPlanAttentionOnlyIncludesSelectedExceptions(t *testing.T) {
	base := `{"format_version":"1.2","terraform_version":"1.14.0","complete":true,"errored":false,"planned_values":{"root_module":{"resources":[{"address":"aws_s3_bucket.sample","identity_schema_version":0}]}},"resource_changes":[{"address":"aws_s3_bucket.sample","mode":"managed","type":"aws_s3_bucket","provider_name":"registry.terraform.io/hashicorp/aws","change":{"actions":["no-op"],"importing":{"id":"private-import-id-sentinel"},"after_identity":{"bucket":"sample"}}}],"output_changes":{},"deferred_changes":[],"resource_drift":[]}`
	for _, tc := range []struct {
		name, planJSON, change, identity string
	}{
		{"identity mismatch", strings.Replace(base, `"after_identity":{"bucket":"sample"}`, `"after_identity":{"bucket":"different"}`, 1), "none", "mismatched"},
		{"identity version differs", strings.Replace(base, `"identity_schema_version":0`, `"identity_schema_version":1`, 1), "none", "unverified"},
		{"identity version absent", strings.Replace(base, `"identity_schema_version":0`, `"identity_schema_version":null`, 1), "none", "unverified"},
		{"import marker missing", strings.Replace(base, `"importing":{"id":"private-import-id-sentinel"},`, "", 1), "import_missing", "unverified"},
		{"selected address missing", strings.Replace(base, `"address":"aws_s3_bucket.sample","mode"`, `"address":"aws_s3_bucket.other","mode"`, 1), "not_in_plan", "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := importWireBackendWithPlan(t, "planned_and_finished", "finished", "aws_s3_buckets", tc.planJSON)
			c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
			require.NoError(t, err)
			importContext, bindings, _ := importTestImportContext(t)
			result, err := ReadVerifyImportPlan(context.Background(), c, VerifyImportInput{OrganizationName: "org", WorkspaceName: "target", RunID: "run-example", ImportContext: importContext, Bindings: bindings})
			require.NoError(t, err)
			require.Equal(t, "plan_available", result.Status)
			require.Equal(t, 1, result.Changes[tc.change])
			require.Equal(t, 1, result.ObjectIdentity[tc.identity])
			require.Len(t, result.Attention, 1)
			require.Equal(t, tc.change, result.Attention[0].Change)
			require.Equal(t, tc.identity, result.Attention[0].ObjectIdentity)
			if tc.name == "identity version differs" {
				require.Equal(t, "identity_schema_version_differs", result.Attention[0].IdentityReason)
				require.Contains(t, result.NextAction, "object identity is unverified")
			}
			if tc.name == "identity version absent" {
				require.Equal(t, "identity_schema_version_not_compared", result.Attention[0].IdentityReason)
				require.Contains(t, result.NextAction, "identity uncertainty")
			}
		})
	}
}

func TestVerifyImportPlanEightCleanImportsHaveNoAttention(t *testing.T) {
	importContext, _, _ := importTestImportContext(t)
	importContext.SelectedResults = nil
	provider := importContext.Providers["aws_s3_buckets"]
	var bindings []ImportBinding
	var resources, changes []string
	for i := range 8 {
		name := fmt.Sprintf("sample_%d", i)
		addr := "aws_s3_bucket." + name
		identity := map[string]any{"bucket": name}
		marker, err := queryResultMarker("qry-example", provider, "aws_s3_buckets", identity)
		require.NoError(t, err)
		importContext.SelectedResults = append(importContext.SelectedResults, ImportContextSelection{QueryResultMarker: marker, ListType: "aws_s3_buckets", ManagedType: "aws_s3_bucket", Identity: identity, SearchIdentityVersion: 0})
		bindings = append(bindings, ImportBinding{QueryResultMarker: marker, TargetAddress: addr})
		resources = append(resources, fmt.Sprintf(`{"address":%q,"identity_schema_version":0}`, addr))
		changes = append(changes, fmt.Sprintf(`{"address":%q,"mode":"managed","type":"aws_s3_bucket","provider_name":"registry.terraform.io/hashicorp/aws","change":{"actions":["no-op"],"importing":{"identity":{"bucket":%q}},"after_identity":{"bucket":%q}}}`, addr, name, name))
	}
	var err error
	importContext.SelectionDigest, err = importDigest(*importContext)
	require.NoError(t, err)
	planJSON := fmt.Sprintf(`{"format_version":"1.2","terraform_version":"1.14.0","complete":true,"errored":false,"planned_values":{"root_module":{"resources":[%s]}},"resource_changes":[%s],"output_changes":{},"deferred_changes":[],"resource_drift":[]}`, strings.Join(resources, ","), strings.Join(changes, ","))
	backend, _ := importWireBackendWithPlan(t, "planned_and_finished", "finished", "aws_s3_buckets", planJSON)
	c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
	require.NoError(t, err)
	result, err := ReadVerifyImportPlan(context.Background(), c, VerifyImportInput{OrganizationName: "org", WorkspaceName: "target", RunID: "run-example", ImportContext: importContext, Bindings: bindings, DetailAddresses: []string{bindings[0].TargetAddress}})
	require.NoError(t, err)
	require.Equal(t, "plan_available", result.Status)
	require.Equal(t, 8, result.Changes["none"])
	require.Equal(t, 8, result.ObjectIdentity["matched"])
	require.Empty(t, result.Attention)
	require.Len(t, result.Detail, 1, "requested detail remains available for a clean import")
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), `"attention"`)

	// Selected imports can all be clean while the rest of the Plan needs review.
	withOutputChange := strings.Replace(planJSON, `"output_changes":{}`, `"output_changes":{"other":{"actions":["update"]}}`, 1)
	backendWithOutput, _ := importWireBackendWithPlan(t, "planned_and_finished", "finished", "aws_s3_buckets", withOutputChange)
	cWithOutput, err := tfe.NewClient(&tfe.Config{Address: backendWithOutput.URL, Token: "test-token", HTTPClient: backendWithOutput.Client()})
	require.NoError(t, err)
	result, err = ReadVerifyImportPlan(context.Background(), cWithOutput, VerifyImportInput{OrganizationName: "org", WorkspaceName: "target", RunID: "run-example", ImportContext: importContext, Bindings: bindings})
	require.NoError(t, err)
	require.Empty(t, result.Attention)
	require.Equal(t, 1, result.Plan.OutputChanges)
	require.Contains(t, result.Diagnostics, "plan_actions_require_review")
}

func TestTerraformImportSyntaxVersionPrereleaseAndMalformed(t *testing.T) {
	for _, tt := range []struct {
		version    string
		old, known bool
	}{
		{"1.14.0", false, true},
		{"v1.17.0-dev.20261012+build.1", false, true},
		{"1.17.0-alpha.1", false, true},
		{"1.17.0-beta.1", false, true},
		{"1.17.0-rc.1", false, true},
		{"1.4.9-dev.1", true, true},
		{"1.4.9-alpha.1", true, true},
		{"1.4.9-beta.1", true, true},
		{"1.4.9-rc.1", true, true},
		{"1.5.0-alpha.1", false, true},
		{"1.5.0-alpha20230517", false, true},
		{"1.5.0-beta.1", false, true},
		{"1.5.0-beta1", false, true},
		{"1.5.0-rc.1", false, true},
		{"1.5.0-rc1", false, true},
		{"1.5.0-dev.1", false, true},
		{"1.5.0-dev", false, true},
		{"1.5.0", false, true},
		{"1.17.0 arbitrary", false, false},
		{"1.17.0-", false, false},
		{"1.17.0/secret", false, false},
		{"1.999999999999999999999999999.0", false, false},
	} {
		t.Run(tt.version, func(t *testing.T) {
			old, known := terraformImportSyntaxVersion(tt.version)
			require.Equal(t, tt.old, old)
			require.Equal(t, tt.known, known)
		})
	}
}

func TestTerraformVersionBeforeResourceIdentityPrereleases(t *testing.T) {
	for _, tt := range []struct {
		version    string
		old, known bool
	}{
		{"1.11.9-rc.1", true, true},
		{"1.12.0-alpha.1", false, true},
		{"1.12.0-beta.1", false, true},
		{"1.12.0-rc.1", false, true},
		{"1.12.0-dev.1", false, true},
		{"1.12.0", false, true},
		{"~> 1.12", false, false},
		{"latest", false, false},
	} {
		t.Run(tt.version, func(t *testing.T) {
			old, known := terraformVersionBefore(tt.version, minimumResourceIdentityVersion)
			require.Equal(t, tt.old, old)
			require.Equal(t, tt.known, known)
		})
	}
}

func TestPrepareImportAllowsCallerProposedDifferentNameWithoutClaimingSupport(t *testing.T) {
	backend, _ := importWireBackend(t, "planned_and_finished", "finished")
	c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
	require.NoError(t, err)
	provider := queryResultProvider{Source: "registry.terraform.io/hashicorp/aws", Version: "6.66.0"}
	marker, err := queryResultMarker("qry-example", provider, "aws_s3_buckets", map[string]any{"bucket": "sample"})
	require.NoError(t, err)
	prepared, err := ReadPrepareImport(context.Background(), c, PrepareImportInput{
		OrganizationName: "org", WorkspaceName: "target", QueryRunID: "qry-example",
		Selections:      []ImportSelection{{QueryResultMarker: marker, ManagedType: "aws_s3_bucket_logging"}},
		LockedProviders: map[string]string{"hashicorp/aws": "6.18.0"},
	})
	require.NoError(t, err)
	require.Equal(t, "prepared", prepared.Status)
	require.Equal(t, "aws_s3_buckets", prepared.ImportContext.SelectedResults[0].ListType)
	require.Equal(t, "aws_s3_bucket_logging", prepared.ImportContext.SelectedResults[0].ManagedType)
	require.Equal(t, "unknown", prepared.Types[0].ManagedTypeSupport, "different-name pairing is not proof of target support")
	require.Equal(t, map[string]string{provider.Source: "6.18.0"}, prepared.ImportContext.LockedProviders)
}

func TestVerifyImportStopsOnFailedPlanWhileRunLags(t *testing.T) {
	backend, reads := importWireBackend(t, "planning", "errored")
	c, err := tfe.NewClient(&tfe.Config{Address: backend.URL, Token: "test-token", HTTPClient: backend.Client()})
	require.NoError(t, err)
	result, err := ReadVerifyImportPlan(context.Background(), c, VerifyImportInput{OrganizationName: "org", WorkspaceName: "target", RunID: "run-example"})
	require.NoError(t, err)
	require.Equal(t, "failed", result.Status)
	require.Equal(t, []string{"plan_failed"}, result.Diagnostics)
	require.Equal(t, "errored", result.PlanStatus)
	require.Zero(t, *reads)
}
