// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package instructions

import _ "embed"

// Text is the server instructions shown to MCP clients. It is used by both the
// stdio and streamable HTTP servers.
//
//go:embed instructions.md
var Text string
