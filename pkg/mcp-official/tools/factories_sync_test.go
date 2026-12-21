// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"testing"

	"github.com/hashicorp/terraform-mcp-server/pkg/toolsets"
)

// TestOfficialFactoriesStayInSyncWithAllTools keeps toolsets.AllTools,
// officialFactories and officialSpecialFactories in sync. RegisterTools skips
// a tool that has no factory without any error, so without this test a tool
// listed in AllTools but never registered would go unnoticed.
func TestOfficialFactoriesStayInSyncWithAllTools(t *testing.T) {
	known := make(map[string]bool, len(toolsets.AllTools))
	for _, td := range toolsets.AllTools {
		known[td.Name] = true
		_, plain := officialFactories[td.Name]
		_, special := officialSpecialFactories[td.Name]
		if !plain && !special {
			t.Errorf("toolsets.AllTools has %q but no factory registers it", td.Name)
		}
		if plain && special {
			t.Errorf("%q is in both officialFactories and officialSpecialFactories; RegisterTools would only use the special one", td.Name)
		}
	}
	for name := range officialFactories {
		if !known[name] {
			t.Errorf("officialFactories has %q but toolsets.AllTools does not know about it", name)
		}
	}
	for name := range officialSpecialFactories {
		if !known[name] {
			t.Errorf("officialSpecialFactories has %q but toolsets.AllTools does not know about it", name)
		}
	}
}
