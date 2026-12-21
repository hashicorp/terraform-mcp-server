# <img src="public/images/Terraform-LogoMark_onDark.svg" width="30" align="left" style="margin-right: 12px;"/> Terraform MCP Server

The Terraform MCP Server is a [Model Context Protocol (MCP)](https://modelcontextprotocol.io/introduction)
server that integrates seamlessly with [Terraform Registry](https://developer.hashicorp.com/terraform/registry/api-docs) and [HCP Terraform](https://developer.hashicorp.com/terraform/cloud-docs/api-docs) APIs, enabling advanced
automation and interaction capabilities for Infrastructure as Code (IaC) development.

## Table of Contents

<table width="100%">
<tr>
<th width="33%" align="left">Get started</th>
<th width="34%" align="left">Client integrations</th>
<th width="33%" align="left">Build and run</th>
</tr>
<tr>
<td width="33%" valign="top">
<a href="#features">Features</a><br>
<a href="#prerequisites">Prerequisites</a><br>
<a href="#command-line-options">Command Line Options</a><br>
<a href="#instructions">Instructions</a>
</td>
<td width="34%" valign="top">
<a href="#installation">Installation</a><br>
<a href="#usage-with-visual-studio-code">Visual Studio Code</a><br>
<a href="#usage-with-cursor">Cursor</a><br>
<a href="#usage-with-claude-desktop--amazon-q-developer--kiro-cli">Claude Desktop, Amazon Q Developer, and Kiro CLI</a><br>
<a href="#usage-with-claude-code">Claude Code</a><br>
<a href="#usage-with-codex-cli">Codex CLI</a><br>
<a href="#usage-with-gemini-extensions">Gemini extensions</a><br>
<a href="#usage-with-bob-ide--shell">Bob IDE and Shell</a><br>
<a href="#usage-with-opencode">OpenCode</a>
</td>
<td width="33%" valign="top">
<a href="#download-a-binary">Download a binary</a><br>
<a href="#install-from-source">Install from source</a><br>
<a href="#building-the-docker-image-locally">Building the Docker Image locally</a><br>
<a href="#transport-support">Transport Support</a><br>
<a href="#1-stdio-transport-default">Stdio Transport</a><br>
<a href="#2-streamablehttp-transport">StreamableHTTP Transport</a>
</td>
</tr>
</table>

<table width="100%">
<tr>
<th width="33%" align="left">Server capabilities</th>
<th width="34%" align="left">Deployment and security</th>
<th width="33%" align="left">Help and contributing</th>
</tr>
<tr>
<td width="33%" valign="top">
<a href="#available-tools">Available Tools</a><br>
<a href="#available-resources">Available Resources</a><br>
<a href="#available-metrics">Available Metrics</a><br>
<a href="#tool-filtering">Tool Filtering</a><br>
<a href="#search-toolset">Search Toolset</a>
</td>
<td width="34%" valign="top">
<a href="#session-modes">Session Modes</a><br>
<a href="#token-passthrough-for-centralized-deployments">Token Passthrough for Centralized Deployments</a><br>
<a href="#client-ip-forwarding">Client IP Forwarding</a><br>
<a href="#trust-model">Trust model</a><br>
<a href="#trusted-hops">Trusted hops</a><br>
<a href="#limitations">Limitations</a><br>
<a href="#migrating-from-earlier-versions">Migrating from earlier versions</a><br>
<a href="#supported-headers">Supported Headers</a><br>
<a href="#security-considerations">Security Considerations</a><br>
<a href="#centralized-deployment-example">Centralized Deployment Example</a>
</td>
<td width="33%" valign="top">
<a href="#troubleshooting">Troubleshooting</a><br>
<a href="#corporate-proxy--tls-inspection-zscaler-etc">Corporate Proxy and TLS Inspection</a><br>
<a href="#development">Development</a><br>
<a href="#contributing">Contributing</a><br>
<a href="#license">License</a><br>
<a href="#security">Security</a><br>
<a href="#support">Support</a>
</td>
</tr>
</table>

## Features

- **Dual Transport Support**: Both Stdio and StreamableHTTP transports with configurable endpoints
- **Terraform Registry Integration**: Direct integration with public Terraform Registry APIs for providers, modules, and policies
- **HCP Terraform & Terraform Enterprise Support**: Full workspace management, organization/project listing, and private registry access
- **Workspace Operations**: Create, update, delete workspaces with support for variables, tags, and run management
- **OTel metrics for monitoring tool usage**: Integration with open telemetry meters to track tool-call volume, latency and failures in Streamable HTTP mode. Also exposes default http server metrics when this feature is enabled


> **Security Note:** Depending on the query, the MCP server may expose certain Terraform data to the MCP client and LLM. Do not use the MCP server with untrusted MCP clients or LLMs.

> **Legal Note:** Your use of a third party MCP Client/LLM is subject solely to the terms of use for such MCP/LLM, and IBM is not responsible for the performance of such third party tools. IBM expressly disclaims any and all warranties and liability for third party MCP Clients/LLMs, and may not be able to provide support to resolve issues which are caused by the third party tools.

> **Caution:**  The outputs and recommendations provided by the MCP server are generated dynamically and may vary based on the query, model, and the connected MCP client. Users should thoroughly review all outputs/recommendations to ensure they align with their organization’s security best practices, cost-efficiency goals, and compliance requirements before implementation.

## Prerequisites

1. Ensure [Docker](https://www.docker.com/) is installed and running to use the server in a containerized environment.
1. Install an AI assistant that supports the Model Context Protocol (MCP).

## Command Line Options

**Environment Variables:**

| Variable | Description | Default |
|----------|-------------|---------|
| `TFE_ADDRESS` | Sets the Terraform Enterprise/HCP Terraform address for API calls. Must include the protocol (e.g., `https://app.terraform.io`). In streamable-http mode this is the only way to set the address; it cannot be supplied by clients via header or query parameter. | Optional |
| `TFE_TOKEN` | Terraform Enterprise API token | `""` (empty) |
| `TF_MCP_QUERY_WORKSPACE` | Proposed source workspace used by Search/query tools unless the user supplies an explicit workspace override. The agent confirms the resolved source before the query workflow. Independent of the import destination. | Unset; falls back to `TF_WORKSPACE` |
| `TF_MCP_IMPORT_WORKSPACE` | Proposed import destination used by import tools unless the user supplies an explicit target override. The agent must always present and confirm the target before calling an import tool. Separate from the query workspace. | Unset; falls back to `TF_WORKSPACE` |
| `TF_WORKSPACE` | Fallback source-workspace default when `TF_MCP_QUERY_WORKSPACE` is unset and fallback import-target default when `TF_MCP_IMPORT_WORKSPACE` is unset. Neither use replaces agent confirmation. | Unset |
| `TF_CLOUD_ORGANIZATION` | Proposed Search source organization used when no explicit organization override is supplied. The agent confirms the resolved source before the query workflow. | Unset |
| `TF_MCP_SHARED_SECRET` | Shared secret sent as the `X-Tf-Mcp-Secret` header on requests to HCP Terraform / TFE, used to identify requests originating from a hosted MCP deployment. Should only be used over TLS. | `""` (empty) |
| `TFE_SKIP_TLS_VERIFY` | Skip HCP Terraform or Terraform Enterprise TLS verification | `false` |
| `LOG_LEVEL` | Logging level: `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic` (overrides `--log-level` flag) | `info` |
| `LOG_FORMAT` | Logging format: `text` or `json` (overrides `--log-format` flag)| `text` |
| `TRANSPORT_MODE` | Set to `streamable-http` to enable HTTP transport (legacy `http` value still supported) | `stdio` |
| `TRANSPORT_HOST` | Host to bind the HTTP server | `127.0.0.1` |
| `TRANSPORT_PORT` | HTTP server port | `8080` |
| `MCP_ENDPOINT` | HTTP server endpoint path | `/mcp` |
| `MCP_REDIRECT_ROOT_URL` | URL to redirect requests to `/` to | `""` |
| `MCP_KEEP_ALIVE` | Keep-alive interval for SSE connections (e.g., 30s, 1m). 0 to disable | `0` |
| `MCP_SESSION_MODE` | Session mode: `stateful` or `stateless` | `stateful` |
| `MCP_ALLOWED_ORIGINS` | Comma-separated list of allowed origins for CORS | `""` (empty) |
| `MCP_CORS_MODE` | CORS mode: `strict`, `development`, or `disabled` | `strict` |
| `MCP_TLS_CERT_FILE` | Path to TLS cert file, required for non-localhost deployment (e.g. `/path/to/cert.pem`) | `""` (empty) |
| `MCP_TLS_KEY_FILE` |  Path to TLS key file, required for non-localhost deployment (e.g. `/path/to/key.pem`)| `""` (empty) |
| `MCP_RATE_LIMIT_GLOBAL` | Global rate limit (format: `rps:burst`) | `10:20` |
| `MCP_RATE_LIMIT_SESSION` | Per-session rate limit (format: `rps:burst`). In stateless mode it applies per client instead, keyed on the token when `MCP_REQUIRE_TOKEN` or `MCP_ORGANIZATION_ALLOWLIST` checked it, otherwise the client IP (the /64 for IPv6). Behind a load balancer, set `MCP_REMOTE_IP_METHOD` so clients don't all share the load balancer's IP | `5:10` |
| `MCP_TOOL_CALL_TIMEOUT` | How long a single tool call can run before it's canceled, as a Go duration like `90s` or `2m`. `0` turns it off. | `2m` |
| `MCP_TFE_BREAKER_THRESHOLD` | How many `502`s, `503`s, `504`s or network errors in a row from HCP Terraform / TFE open the circuit breaker. While it's open, calls fail right away instead of waiting on the API, and the token check returns a `503` with `Retry-After`. A read that keeps getting `503`s opens it right away. `0` turns it off | `5` |
| `MCP_TFE_BREAKER_COOLDOWN` | How long the circuit breaker stays open before it lets one call through to check if the API is back, as a Go duration like `30s`. A longer `Retry-After` from the API wins | `30s` |
| `MCP_ORGANIZATION_ALLOWLIST` | CSV list of HCP Terraform organization names allowed to access the HTTP server | `""` (empty) |
| `MCP_FORWARD_CLIENT_IP` | Forward the client IP to HCP Terraform / TFE via `X-Forwarded-For`. Set to `true` to enable | `false` |
| `MCP_REMOTE_IP_METHOD` | How the client IP is sourced for security event logs, the per-client rate limit in stateless mode and, when forwarding is enabled, for `X-Forwarded-For`: `RemoteAddr` (direct connection only), `X-Real-IP`, or `X-Forwarded-For` | `RemoteAddr` |
| `MCP_XFF_TRUSTED_HOPS` | Number of trusted proxy hops counted from the right of the `X-Forwarded-For` chain. Only used when `MCP_REMOTE_IP_METHOD=X-Forwarded-For` | `0` |
| `MCP_PPROF_ADDR` | Address to serve Go pprof profiling endpoints on, like `127.0.0.1:6060`. Off when unset. See [Profiling](#profiling) | `""` (empty) |
| `ENABLE_TF_OPERATIONS` | Enable tools that require explicit approval | `false` |
| `TF_X_OFFICIAL_SDK_ENABLED` | Set to `false` to fall back to the legacy mark3labs server. Temporary, it will be removed in a future release. | unset (official go-sdk server) |
| `OTEL_METRICS_ENABLED` | Enable tools and server metrics using otel | `false` |
| `OTEL_METRICS_SERVICE_VERSION` | Version of the terraform-mcp-server sending metrics, which is used to set metric attributes. It also helps track metrics across different deployments | `latest` |
| `OTEL_METRICS_SERVICE_NAME` | Identifies the source of the metrics (e.g., "terraform-mcp-server") | `terraform-mcp-server` |
| `OTEL_METRICS_EXPORT_INTERVAL` | Controls the frequency of metric flushes | `2` |
| `OTEL_METRICS_ENDPOINT` | URL of your OTel Collector or backend | `localhost:4318` |
| `OTEL_INSTANCE_ID` | Identifies this server instance in exported metrics (`service.instance.id`), so replicas do not export identical series. The Helm chart sets it from the pod UID. | hostname (the pod name in Kubernetes) |
| `INSTANA_ENABLED` | Enable Instana instrumentation (metrics and HTTP request tracing) for the streamable-http server. Requires an Instana agent that is reachable by the server. | `false` |
| `INSTANA_SERVICE_NAME` | If Instana instrumentation is enabled, the service name to use for the MCP server | `terraform-mcp-server` |
| `MCP_POSTHOG_PROJECT_TOKEN` | PostHog project token (`phc_...`). When set, the server sends [MCP analytics](#mcp-analytics) to that project | `""` (off) |
| `MCP_POSTHOG_HOST` | PostHog host, such as `https://eu.i.posthog.com` | PostHog's US host |
| `MCP_POSTHOG_ENVIRONMENT` | Sent as the `environment` property on each event, such as `staging` or `prod`, to tell deployments apart | `""` (not sent) |

```bash
# Stdio mode
terraform-mcp-server stdio [--log-file /path/to/log] [--log-level info] [--log-format text] [--toolsets <toolsets>] [--tools <tools>]

# StreamableHTTP mode
terraform-mcp-server streamable-http [--transport-port 8080] [--transport-host 127.0.0.1] [--mcp-endpoint /mcp] [--organization-allowlist <orgs-csv>] [--log-file /path/to/log] [--log-level info] [--log-format text] [--toolsets <toolsets>] [--tools <tools>]
```

## Instructions

Default instructions for the MCP server is located in `cmd/terraform-mcp-server/instructions.md`, if those do not seem appropriate for your organization's Terraform practices or if the MCP server is producing inaccurate responses, please replace them with your own instructions and rebuild the container or binary. An example of such instruction is located in `instructions/example-mcp-instructions.md`

`AGENTS.md` essentially behaves as READMEs for coding agents: a dedicated, predictable place to provide the context and instructions to help AI coding agents work on your project. One `AGENTS.md` file works with different coding agents. An example of such instruction is located in `instructions/example-AGENTS.md`, in order to use it commit a file name `AGENTS.md` to the directory where your Terraform configurations reside.

## Installation

### Usage with Visual Studio Code

Add the following JSON block to your User Settings (JSON) file in VS Code. You can do this by pressing `Ctrl + Shift + P` and typing `Preferences: Open User Settings (JSON)`.

More about using MCP server tools in VS Code's [agent mode documentation](https://code.visualstudio.com/docs/copilot/chat/mcp-servers).

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "mcp": {
    "servers": {
      "terraform": {
        "command": "docker",
        "args": [
          "run",
          "-i",
          "--rm",
          "-e", "TFE_TOKEN=${input:tfe_token}",
          "-e", "TFE_ADDRESS=${input:tfe_address}",
          "hashicorp/terraform-mcp-server:1.5.0"
        ]
      }
    },
    "inputs": [
      {
        "type": "promptString",
        "id": "tfe_token",
        "description": "Terraform API Token",
        "password": true
      },
      {
        "type": "promptString",
        "id": "tfe_address",
        "description": "Terraform Address",
        "password": false
      }
    ]
  }
}
```
</td>
<td>

```json
{
  "mcp": {
    "servers": {
      "terraform": {
        "type": "http",
        "url": "https://mcp.terraform.io/mcp",
        "headers": {
          "Authorization": "Bearer <<TFE_TOKEN>>"
        }
      }
    }
  }
}
```

</td>
</tr>
</table>

Optionally, you can add a similar example (i.e. without the mcp key) to a file called `.vscode/mcp.json` in your workspace. This will allow you to share the configuration with others.

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "servers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e", "TFE_TOKEN=${input:tfe_token}",
        "-e", "TFE_ADDRESS=${input:tfe_address}",
        "hashicorp/terraform-mcp-server:1.5.0"
      ]
    }
  },
  "inputs": [
    {
      "type": "promptString",
      "id": "tfe_token",
      "description": "Terraform API Token",
      "password": true
    },
    {
      "type": "promptString",
      "id": "tfe_address",
      "description": "Terraform Address",
      "password": false
    }
  ]
}
```

</td>
<td>

```json
{
  "servers": {
    "terraform": {
      "type": "http",
      "url": "https://mcp.terraform.io/mcp",
      "headers": {
        "Authorization": "Bearer <<TFE_TOKEN>>"
      }
    }
  }
}
```
</td>
</tr>
</table>


[<img alt="Install in VS Code (docker)" src="https://img.shields.io/badge/VS_Code-VS_Code?style=flat-square&label=Install%20Terraform%20MCP&color=0098FF">](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%7B%22name%22%3A%22terraform%22%2C%22command%22%3A%22docker%22%2C%22args%22%3A%5B%22run%22%2C%22-i%22%2C%22--rm%22%2C%22hashicorp%2Fterraform-mcp-server%22%5D%7D)
[<img alt="Install in VS Code Insiders (docker)" src="https://img.shields.io/badge/VS_Code_Insiders-VS_Code_Insiders?style=flat-square&label=Install%20Terraform%20MCP&color=24bfa5">](https://insiders.vscode.dev/redirect?url=vscode-insiders%3Amcp%2Finstall%3F%7B%22name%22%3A%22terraform%22%2C%22command%22%3A%22docker%22%2C%22args%22%3A%5B%22run%22%2C%22-i%22%2C%22--rm%22%2C%22hashicorp%2Fterraform-mcp-server%22%5D%7D)

### Usage with Cursor

Add this to your Cursor config (`~/.cursor/mcp.json`) or via Settings → Cursor Settings → MCP:

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e", "TFE_ADDRESS=<<PASTE_TFE_ADDRESS_HERE>>",
        "-e", "TFE_TOKEN=<<PASTE_TFE_TOKEN_HERE>>",
        "hashicorp/terraform-mcp-server:1.5.0"
      ]
    }
  }
}
```

</td>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "url": "https://mcp.terraform.io/mcp",
      "headers": {
        "Authorization": "Bearer <<TFE_TOKEN>>"
      }
    }
  }
}
```
</td>
</tr>
</table>

<a href="cursor://anysphere.cursor-deeplink/mcp/install?name=terraform&config=eyJjb21tYW5kIjoiZG9ja2VyIiwiYXJncyI6WyJydW4iLCItaSIsIi0tcm0iLCJoYXNoaWNvcnAvdGVycmFmb3JtLW1jcC1zZXJ2ZXIiXX0%3D">
  <img alt="Add terraform MCP server to Cursor" src="https://cursor.com/deeplink/mcp-install-dark.png" height="32" />
</a>

### Usage with Claude Desktop / Amazon Q Developer / Kiro CLI

More about using MCP server tools in Claude Desktop [user documentation](https://modelcontextprotocol.io/quickstart/user). Read more about using MCP server in [Amazon Q Developer](https://docs.aws.amazon.com/amazonq/latest/qdeveloper-ug/qdev-mcp.html) and [Kiro CLI](https://kiro.dev/docs/mcp/).

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e", "TFE_ADDRESS=<<PASTE_TFE_ADDRESS_HERE>>",
        "-e", "TFE_TOKEN=<<PASTE_TFE_TOKEN_HERE>>",
        "hashicorp/terraform-mcp-server:1.5.0"
      ]
    }
  }
}
```

</td>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "url": "https://mcp.terraform.io/mcp",
      "headers": {
        "Authorization": "Bearer <<TFE_TOKEN>>"
      }
    }
  }
}
```
</td>
</tr>
</table>

> **NOTE:** Claude Desktop does not support configuring remote MCP servers via configuration file, use [Custom Connectors](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp) instead.

### Usage with Claude Code

More about using and adding MCP server tools in Claude Code [user documentation](https://docs.claude.com/en/docs/claude-code/mcp)

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```sh
claude mcp add terraform -s user -t stdio -- docker run -i --rm hashicorp/terraform-mcp-server
```

</td>
<td>

```sh
claude mcp add terraform -s user -t http \
  --header "Authorization: Bearer <<TFE_TOKEN>>" \
  https://mcp.terraform.io/mcp
```

</td>
</tr>
</table>

### Usage with Codex CLI

More about using and adding MCP server tools in Codex CLI [user documentation](https://learn.chatgpt.com/docs/extend/mcp?surface=app).

> **Note:** Add `TFE_ADDRESS` and `TFE_TOKEN` to the Docker commands for authenticated HCP Terraform or Terraform Enterprise tools.

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```sh
codex mcp add terraform -- docker run -i --rm hashicorp/terraform-mcp-server
```

</td>
<td>

`codex mcp add` has no flag for custom headers, so add the server to `~/.codex/config.toml`:

```toml
[mcp_servers.terraform]
url = "https://mcp.terraform.io/mcp"
http_headers = { "Authorization" = "Bearer <<TFE_TOKEN>>" }
```

</td>
</tr>
</table>

### Usage with Gemini extensions

For security, avoid hardcoding your credentials, create or update `~/.gemini/.env` (where ~ is your home or project directory) for storing HCP Terraform or Terraform Enterprise credentials

```
# ~/.gemini/.env
TFE_ADDRESS=your_tfe_address_here
TFE_TOKEN=your_tfe_token_here
```

Install the extension & run Gemini

```
gemini extensions install https://github.com/hashicorp/terraform-mcp-server
gemini
```

### Usage with Bob IDE / Shell

More about using and adding MCP servers tools in Bob IDE or Shell [Using MCP in Bob](https://bob.ibm.com/docs/ide/configuration/mcp/mcp-in-bob).

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e", "TFE_ADDRESS=<<PASTE_TFE_ADDRESS_HERE>>",
        "-e", "TFE_TOKEN=<<PASTE_TFE_TOKEN_HERE>>",
        "hashicorp/terraform-mcp-server:1.5.0"
      ],
      "disabled": false
    }
  }
}
```

</td>
<td>

```json
{
  "mcpServers": {
    "terraform": {
      "url": "https://mcp.terraform.io/mcp",
      "headers": {
        "Authorization": "Bearer <<TFE_TOKEN>>"
      },
      "disabled": false
    }
  }
}
```

</td>
</tr>
</table>

### Usage with OpenCode

More about using and adding MCP servers in OpenCode [user documentation](https://opencode.ai/v2/docs/mcp-servers). Add the server to your project `opencode.json` or the global `~/.config/opencode/opencode.json`.

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "terraform": {
        "type": "local",
        "command": [
          "docker",
          "run",
          "-i",
          "--rm",
          "-e", "TFE_ADDRESS",
          "-e", "TFE_TOKEN",
          "hashicorp/terraform-mcp-server:1.5.0"
        ],
        "environment": {
          "TFE_ADDRESS": "{env:TFE_ADDRESS}",
          "TFE_TOKEN": "{env:TFE_TOKEN}"
        }
      }
    }
  }
}
```

</td>
<td>

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "terraform": {
        "type": "remote",
        "url": "https://mcp.terraform.io/mcp",
        "oauth": false,
        "headers": {
          "Authorization": "Bearer <<TFE_TOKEN>>"
        }
      }
    }
  }
}
```

</td>
</tr>
</table>

### Kubernetes (Helm)

A Helm chart for deploying the server on Kubernetes is available under [`helm/terraform-mcp-server`](helm/terraform-mcp-server/README.md).

## Download a binary

Prebuilt binaries for Linux, macOS, Windows, FreeBSD and Solaris are published on [releases.hashicorp.com](https://releases.hashicorp.com/terraform-mcp-server/), along with signed SHA256 checksums. Release metadata is also available as JSON:

```text
https://releases.hashicorp.com/terraform-mcp-server/index.json
https://releases.hashicorp.com/terraform-mcp-server/{version}/index.json
```

`index.json` lists every version without an order, so to get the latest release and its download URLs directly, use the releases API:

```text
https://api.releases.hashicorp.com/v1/releases/terraform-mcp-server/latest
```

Release artifacts use these URL patterns:

```text
https://releases.hashicorp.com/terraform-mcp-server/{version}/terraform-mcp-server_{version}_{os}_{arch}.zip
https://releases.hashicorp.com/terraform-mcp-server/{version}/terraform-mcp-server_{version}_SHA256SUMS
https://releases.hashicorp.com/terraform-mcp-server/{version}/terraform-mcp-server_{version}_SHA256SUMS.sig
https://releases.hashicorp.com/terraform-mcp-server/{version}/terraform-mcp-server_{version}_SHA256SUMS.{key-id}.sig
```

The version does not include a `v` prefix. Use the version-specific `index.json` to find the available operating systems, architectures, and signature filenames. Verify the downloaded archive, unzip it, and either move the binary onto your `PATH` or configure your MCP client with its full path.

To verify the archive, check it against the SHA256SUMS file, then check the signature on that file with [HashiCorp's public key](https://www.hashicorp.com/security):

```bash
shasum -a 256 -c terraform-mcp-server_{version}_SHA256SUMS --ignore-missing
gpg --verify terraform-mcp-server_{version}_SHA256SUMS.sig terraform-mcp-server_{version}_SHA256SUMS
```

## Install from source

Use the latest release version:

```console
go install github.com/hashicorp/terraform-mcp-server/cmd/terraform-mcp-server@latest
```

Use the main branch:

```console
go install github.com/hashicorp/terraform-mcp-server/cmd/terraform-mcp-server@main
```

<table>
<tr><th>Local</th><th>Remote</th></tr>
<tr valign=top>
<td>

```json
{
  "mcp": {
    "servers": {
      "terraform": {
        "type": "stdio",
        "command": "/path/to/terraform-mcp-server",
        "env": {
          "TFE_TOKEN": "<<TFE_TOKEN_HERE>>"
        }
      }
    }
  }
}
```

</td>
<td>

```json
{
  "mcp": {
    "servers": {
      "terraform": {
        "type": "http",
        "url": "https://mcp.terraform.io/mcp",
        "headers": {
          "Authorization": "Bearer <<TFE_TOKEN>>"
        }
      }
    }
  }
}
```
</td>
</tr>
</table>

## Building the Docker Image locally

Before using the server, you need to build the Docker image locally:

1. Clone the repository:
```bash
git clone https://github.com/hashicorp/terraform-mcp-server.git
cd terraform-mcp-server
```

2. Build the Docker image:
```bash
make docker-build
```

3. This will create a local Docker image that you can use in the following configuration.

```bash
# Run in stdio mode
docker run -i --rm terraform-mcp-server:dev

# Run in streamable-http mode
docker run -p 8080:8080 --rm -e TRANSPORT_MODE=streamable-http -e TRANSPORT_HOST=0.0.0.0 terraform-mcp-server:dev

# Filter tools (optional)
docker run -i --rm terraform-mcp-server:dev --toolsets=registry,terraform
docker run -i --rm terraform-mcp-server:dev --tools=search_provider_docs,get_provider_details
```

> **Note:** When running in Docker, you should set `TRANSPORT_HOST=0.0.0.0` to allow connections from outside the container.

4. (Optional) Test connection in http mode

```bash
# Test the connection
curl http://localhost:8080/health
```

5. You can use it on your AI assistant as follow:

```json
{
  "mcpServers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "terraform-mcp-server:dev"
      ]
    }
  }
}
```

## Available Tools

[Check out available tools here :link:](https://developer.hashicorp.com/terraform/docs/tools/mcp-server/reference#available-tools)

### Tool errors

When a tool fails because of an HCP Terraform, TFE or public registry API response we can identify, the error text starts with a code and the result's `_meta` carries the code and HTTP status:

```json
{
  "isError": true,
  "content": [{ "type": "text", "text": "unauthorized: failed to read run run-123: unauthorized" }],
  "_meta": { "error_code": "unauthorized", "http_status": 401 }
}
```

| `error_code` | `http_status` | Meaning |
|--------------|---------------|---------|
| `unauthorized` | 401 | The token is invalid or expired |
| `not_found` | 404 | The resource doesn't exist, or the token can't see it. For registry tools, the provider, module or policy doesn't exist |
| `conflict` | 409 | The workspace is locked, not locked, or can't be safely deleted |
| `rate_limited` | 429 | The registry is rate limiting requests. Wait and retry |
| `unavailable` | 5xx | The registry is having problems, or HCP Terraform / TFE looks down and the circuit breaker is skipping calls to it (status `503`). Retry later |

Other failures, like network errors or validation errors from the API, don't get a code.

These are normal tool results, so the HTTP status is still `200`. A missing token doesn't get a code since it fails before calling the API. To reject requests without a token with an HTTP `401`, set `MCP_REQUIRE_TOKEN=true`.

## Security Events

Rejected requests are logged as a warning with the message `security event` and `component: mcp-security`, so they can be filtered on fields instead of log text:

```json
{"level":"warning","msg":"security event","component":"mcp-security","event":"invalid_token","request_id":"6f1c...","client_ip":"203.0.113.9","reason":"Terraform token is unauthorized"}
```

| `event` | When |
|---------|------|
| `missing_token` | No bearer token when `MCP_REQUIRE_TOKEN` or the organization allowlist needs one |
| `invalid_token` | HCP Terraform rejected the token, before or during a tool call |
| `organization_not_allowed` | The organization allowlist blocked the request or the tool call |
| `rate_limited` | The server's rate limit rejected the tool call |

`tool`, `organization` and `reason` are included when known. The token is never logged. `client_ip` uses the same `MCP_REMOTE_IP_METHOD` setting as client IP forwarding, so behind a proxy, set it to `X-Forwarded-For` with the right `MCP_XFF_TRUSTED_HOPS` to log the real client.

## Available Resources

[Check out available resources here :link:](https://developer.hashicorp.com/terraform/docs/tools/mcp-server/reference#available-tools)

## Available Metrics

Two kinds of metrics are collected.
First, standard HTTP server metrics are added by wrapping the HTTP mux with otelhttp.NewHandler(...). This emits:

1. http.server.request.body.size
2. http.server.response.body.size
3. http.server.request.duration

Second, the MCP server records custom tool metrics around tool execution using MCP hooks (BeforeCallTool / AfterCallTool). These emit:

1. mcp_tool_calls_total
2. mcp_tool_errors_total
3. mcp_tool_duration_seconds
4. mcp_client_type_total
5. mcp_org_tool_calls_total

The HCP Terraform / TFE circuit breaker also records, labeled with `server.address`:

1. mcp_tfe_breaker_state_changes_total, by `state` (`open`, `half_open`, `closed`) and `reason` (`failures_in_a_row`, `service_unavailable`, `check_failed`, `cooldown_over`, `check_passed`)
2. mcp_tfe_breaker_rejected_total, calls that failed right away because the breaker was open
3. mcp_tfe_breaker_open, `1` while the breaker is open or half open and `0` when it's closed

## MCP analytics

The server can send analytics about its tool calls to a [PostHog](https://posthog.com/docs/mcp-analytics) project you own. It is off unless you set `MCP_POSTHOG_PROJECT_TOKEN`, and nothing goes to HashiCorp or PostHog without it.

```bash
MCP_POSTHOG_PROJECT_TOKEN=phc_your_project_token terraform-mcp-server streamable-http
```

Each tool call is sent with:

- The tool name, duration, and whether it failed, with the error's type but not its message, since error messages can include customer values such as a workspace or organization name.
- The MCP client (for example Claude Code or VS Code) and its session. In stateless mode (`MCP_SESSION_MODE=stateless`) every request is its own session, so each call gets its own session ID and the calls of one conversation can't be grouped by session.
- A short reason for the call. The server adds a `context` argument to each tool, where the agent says why it is calling the tool. The agent is told to leave out personal details, and patterns such as email addresses and phone numbers are redacted. Names and other free text are sent as written.
- The model making the call, from the client or an added `llm_model` argument.
- The HCP Terraform organization, for calls that take a `terraform_org_name` argument: its lowercased name as `terraform_org_name`, and its ID as `terraform_org_id`. The server reads each organization's ID in the background, so tool results are never delayed: the first calls for an organization go without the ID, and a failed read is retried after 10 minutes.
- The deployment's environment as `environment`, when `MCP_POSTHOG_ENVIRONMENT` is set.
- `terraform_org_name` is supplied by the caller and is not necessarily verified. `terraform_org_id` is added only after a successful background lookup and may be absent from early events or after lookup failures.

Tool handlers never see the added arguments. Tool arguments, results and error messages, and the user's prompt, are never sent.

Analytics cover the official go-sdk server, which is the default. The previous server (`TF_X_OFFICIAL_SDK_ENABLED=false`) sends nothing.

### Tool Filtering

Control which tools are available using `--toolsets` (groups) or `--tools` (individual):

```bash
# Enable tool groups (default: registry)
terraform-mcp-server --toolsets=registry,terraform

# Enable specific tools only
terraform-mcp-server --tools=search_provider_docs,get_provider_details,list_workspaces
```

Available toolsets: `registry`, `registry-private`, `terraform`, `all`, `default`. See `pkg/toolsets/mapping.go` for individual tool names. Cannot use both flags together.

## Search Toolset

Search tools resolve a proposed source from explicit arguments first, then server-configured query defaults. Without an override, the source workspace uses `TF_MCP_QUERY_WORKSPACE`, then `TF_WORKSPACE`, and the source organization uses `TF_CLOUD_ORGANIZATION`. Import tools independently resolve a proposed target workspace from an explicit argument, then `TF_MCP_IMPORT_WORKSPACE`, then `TF_WORKSPACE`; they never use `TF_MCP_QUERY_WORKSPACE` as the target default. The target organization uses an explicit argument, then `TF_CLOUD_ORGANIZATION`, and must still match the QueryRun source organization. Overrides apply independently to each field. If either field was omitted, present and confirm the complete resolved pair before continuing. Empty and whitespace-only values are treated as unset. No `TF_MCP_ORGANIZATION` variable is used.

On a remote server, these environment variables are server-wide defaults shared by all users of that server. Explicit `terraform_org_name` and `workspace_name` arguments override the corresponding defaults for that request; they do not change the server configuration or other users' requests. `organization_name` is not accepted as a Search tool input alias.

When either scope field is omitted, the Mark3Labs route returns a normal, non-error JSON result with `status` (`input_required`), `proposed_scope`, and `missing_inputs` before tool-handler client acquisition or scoped API access. The agent presents the complete proposal, obtains confirmation or corrections, and retries with explicit `terraform_org_name` and `workspace_name`. The official SDK route requests the same complete pair through `CallToolResult.InputRequests`. Both routes require explicit scope on the continued call and make no scoped API request while requesting input.

**Source confirmation and query execution approval:** Before provider discovery for a new query, the agent confirms the resolved source organization and workspace. Before calling `execute_search_query`, the agent separately summarizes that source and the query selections (provider, resource types, and filters, if any), explains that execution starts a query run without creating or modifying infrastructure, and waits for user approval. If the source or query selections change, approval must be obtained again. This is agent-driven guidance, not a server-enforced approval parameter or status; clients calling the tool directly are not blocked by an approval check.

Pass workspace variables to the **MCP server process**, for example through the environment settings in OpenCode's JSON/JSONC configuration or an equivalent MCP-client configuration. A container or remote deployment must receive them in its own environment. The server does not read client configuration files or inherit the agent's separate shell environment. When import is requested, the agent always asks for and confirms the target organization, target workspace, and existing local configuration directory. A query default or configured import default never authorizes that target. After confirmation, pass the complete target explicitly to `prepare_import` and `verify_import_plan`. The read-only import tools do not upload configuration, create a speculative Run, apply an import, or modify infrastructure.

## Transport Support

The Terraform MCP Server supports multiple transport protocols:

### 1. Stdio Transport (Default)
Standard input/output communication using JSON-RPC messages. Ideal for local development and direct integration with MCP clients.

### 2. StreamableHTTP Transport
Modern HTTP-based transport supporting both direct HTTP requests and Server-Sent Events (SSE) streams. This is the recommended transport for remote/distributed setups.

**Features:**
- **Endpoint**: `http://{hostname}:8080/mcp`
- **Health Check**: `http://{hostname}:8080/health`
- **Environment Configuration**: Set `TRANSPORT_MODE=http` or `TRANSPORT_PORT=8080` to enable
- **Organization Allowlist**: Set `MCP_ORGANIZATION_ALLOWLIST` or `--organization-allowlist` to a CSV list of allowed HCP Terraform organization names

## Session Modes

The Terraform MCP Server supports two session modes when using the StreamableHTTP transport:

- **Stateful Mode (Default)**: Maintains session state between requests, enabling context-aware operations.
- **Stateless Mode**: Each request is processed independently without maintaining session state, which can be useful for high-availability deployments or when using load balancers.

To enable stateless mode, set the environment variable:
```bash
export MCP_SESSION_MODE=stateless
```

## Token Passthrough for Centralized Deployments

When running the MCP server centrally (StreamableHTTP mode) for multiple users, each user can pass their own Terraform token via HTTP headers for RBAC enforcement. This allows a single server instance to serve multiple users with different permissions.

When `MCP_ORGANIZATION_ALLOWLIST` or `--organization-allowlist` is configured, the allowlist must be a CSV list of HCP Terraform organization names. The server requires `Authorization: Bearer <token>` and rejects requests unless that token can access at least one organization in the CSV allowlist. The bearer token takes precedence if the request also includes a `TFE_TOKEN` header, ensuring the token validated by the allowlist is the token used for Terraform API requests. Organization name matching is case-insensitive. If the configured CSV value parses to zero organization names, the server exits with a malformed organization allowlist error.

## Client IP Forwarding

When running the MCP server centrally behind a proxy or load balancer, you can forward the originating client's IP to HCP Terraform / TFE via the `X-Forwarded-For` header. This is off by default and must be enabled with `MCP_FORWARD_CLIENT_IP=true`.

When enabled, the server sources the client IP according to `MCP_REMOTE_IP_METHOD`:

| Method | Behavior |
|--------|----------|
| `RemoteAddr` (default) | Uses only the address of the direct TCP connection. Ignores `X-Forwarded-For` and `X-Real-IP`. |
| `X-Real-IP` | Uses the `X-Real-IP` header if it is a valid IP, otherwise falls back to `RemoteAddr`. |
| `X-Forwarded-For` | Uses the `X-Forwarded-For` header, selecting the entry `MCP_XFF_TRUSTED_HOPS` positions from the right. Falls back to `RemoteAddr` if the value is missing or invalid. |

### Trust model

`X-Forwarded-For` and `X-Real-IP` are set by clients and intermediary proxies, so they can be spoofed unless a trusted proxy in front of the server overwrites them. For this reason the default is `RemoteAddr`, which trusts only the peer the server is directly connected to. Only enable `X-Real-IP` or `X-Forwarded-For` when the server sits behind a proxy you control that sets these headers. Some load balancers, including AWS Application Load Balancers, do not set `X-Real-IP`, so with those the header comes straight from the client and should not be used.

### Trusted hops

When using `X-Forwarded-For`, set `MCP_XFF_TRUSTED_HOPS` to the number of proxies you operate in front of the server. Each proxy appends the address it received the request from, not its own address, so the client IP is the entry that many positions from the right. Everything to the left of it was sent by the client and can be spoofed.

For example, behind a single load balancer such as an AWS ALB, set `MCP_XFF_TRUSTED_HOPS=1`. A header of `198.51.100.7` resolves to `198.51.100.7`, and a header of `1.2.3.4, 198.51.100.7`, where the client sent `1.2.3.4` itself, also resolves to `198.51.100.7`. With `MCP_XFF_TRUSTED_HOPS=2` and `1.2.3.4, 198.51.100.7, 10.0.0.5`, the server selects `198.51.100.7`. If the hop count is greater than the number of entries, or the selected entry is not a valid IP, the server falls back to `RemoteAddr`.

Setting the hop count too high will trust a client-supplied value; setting it too low will select an address from your own infrastructure. Set it to the exact number of proxies you run.

### Limitations

- If a request carries multiple `X-Forwarded-For` headers, the server joins them in order before selecting an entry. `X-Forwarded-For` header.
- IPv4 and IPv6 addresses are both supported. Values that are not valid IPs are rejected and the server falls back to `RemoteAddr`.

### Migrating from earlier versions

Earlier versions used the leftmost `X-Forwarded-For` value when the header was present, with no configuration. This was insecure, since the leftmost value is the most easily spoofed. The default is now `RemoteAddr`. **If you run the server behind a proxy and rely on `X-Forwarded-For` being forwarded to HCP Terraform / TFE, set `MCP_REMOTE_IP_METHOD=X-Forwarded-For` and `MCP_XFF_TRUSTED_HOPS` to the number of proxies you operate.**

### Supported Headers

| Header | Description |
|--------|-------------|
| `TFE_TOKEN` | Terraform API token |
| `Authorization: Bearer <token>` | Alternative method using standard Bearer auth |

### Example: curl

```bash
# Using TFE_TOKEN header
curl -X POST http://localhost:8080/mcp \
  -H "Content-Type: application/json" \
  -H "TFE_TOKEN: your-user-token" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize",...}'

# Using Authorization Bearer header
curl -X POST http://localhost:8080/mcp \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer your-user-token" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize",...}'
```

### Request IDs

In streamable-http mode every request gets its own correlation ID. The server sends it as the `X-Request-Id` header on its calls to HCP Terraform / TFE and the public registry, returns it to the client in the `X-Request-Id` response header, and logs it as `request_id` on tool calls. In stdio mode each tool call gets its own ID. The server always generates the ID itself, so an `X-Request-Id` sent by the client is ignored.

### Security Considerations

- **TFE_ADDRESS cannot be set by clients.** In streamable-http mode the Terraform address is sourced only from the server-side `TFE_ADDRESS` environment variable (or the default). Requests that attempt to set `TFE_ADDRESS` via HTTP header or query parameter are rejected with a 403. This prevents a client from redirecting requests, and the `Authorization` token, to a malicious server.
- **TFE_SKIP_TLS_VERIFY cannot be set by clients.** In streamable-http mode it is read only from the server-side environment variable. If a client sends it as a header or query parameter it is ignored and a warning is logged, so a client cannot turn off certificate verification on the server's calls to HCP Terraform / TFE.
- **Hosted deployment identification:** setting `TF_MCP_SHARED_SECRET` sends that value as the `X-Tf-Mcp-Secret` header on every HCP Terraform / TFE request, letting the backend identify requests from a known hosted deployment (e.g. to apply IP allowlists). It is a static secret sent in a header, so only use it over TLS and treat the value as a credential.
- **Never pass tokens in query parameters** - the server will reject such requests with a 400 error.
- Always use TLS (`MCP_TLS_CERT_FILE`/`MCP_TLS_KEY_FILE`) when deploying centrally to protect tokens in transit.
- Configure `MCP_ALLOWED_ORIGINS` to restrict which clients can connect.

### Centralized Deployment Example

```bash
# Start server centrally (no token set server-side)
docker run -p 8080:8080 \
  -e TRANSPORT_MODE=streamable-http \
  -e TRANSPORT_HOST=0.0.0.0 \
  -e TFE_ADDRESS=https://tfe.company.com \
  -e MCP_TLS_CERT_FILE=/certs/server.pem \
  -e MCP_TLS_KEY_FILE=/certs/server-key.pem \
  -e MCP_ALLOWED_ORIGINS=https://ide.company.com \
  -e MCP_ORGANIZATION_ALLOWLIST=team-alpha,team-beta \
  -v /path/to/certs:/certs \
  hashicorp/terraform-mcp-server:1.5.0
```

Users then connect with their individual tokens passed via headers, enabling per-user RBAC enforcement.

## Profiling

Set `MCP_PPROF_ADDR` to serve Go's [pprof](https://pkg.go.dev/net/http/pprof) endpoints on a separate port from the MCP server. It's off by default and works in every transport mode.

```bash
MCP_PPROF_ADDR=127.0.0.1:6060 TRANSPORT_MODE=streamable-http terraform-mcp-server
```

Then grab a profile with `go tool pprof`:

```bash
# 30 second CPU profile
go tool pprof http://127.0.0.1:6060/debug/pprof/profile?seconds=30

# memory in use right now
go tool pprof http://127.0.0.1:6060/debug/pprof/heap

# every goroutine and what it's doing
curl http://127.0.0.1:6060/debug/pprof/goroutine?debug=1
```

`http://127.0.0.1:6060/debug/pprof/` lists everything you can grab. Profiles show the server's internals, so keep it on loopback, the server logs a warning if it's bound to anything else. In Kubernetes, bind it to `127.0.0.1` and use `kubectl port-forward pod/<pod> 6060:6060` to get to it.

## Troubleshooting

### Corporate Proxy / TLS Inspection (Zscaler, etc.)

If you're behind a corporate proxy that performs TLS inspection (like Zscaler Internet Access), you may see certificate errors:
```
tls: failed to verify certificate: x509: certificate signed by unknown authority
```

**Solution: Mount your corporate CA certificate into the container:**
```bash
docker run -i --rm \
  -v /path/to/corporate-ca.pem:/etc/ssl/certs/corporate-ca.pem \
  -e SSL_CERT_FILE=/etc/ssl/certs/corporate-ca.pem \
  hashicorp/terraform-mcp-server:1.5.0
```

For MCP client configurations:
```json
{
  "mcpServers": {
    "terraform": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-v", "/path/to/corporate-ca.pem:/etc/ssl/certs/corporate-ca.pem",
        "-e", "SSL_CERT_FILE=/etc/ssl/certs/corporate-ca.pem",
        "-e", "TFE_TOKEN=<>",
        "hashicorp/terraform-mcp-server:1.5.0"
      ]
    }
  }
}
```

**Alternative: Run the binary directly**

If Docker is not permitted in your environment, you can install and run the server binary directly, which will use your system's certificate store:
```bash
go install github.com/hashicorp/terraform-mcp-server/cmd/terraform-mcp-server@latest
terraform-mcp-server stdio
```
## Development

### Prerequisites
- Go (check [go.mod](./go.mod) file for specific version)
- Docker (optional, for container builds)

### Available Make Commands

| Command | Description |
|---------|-------------|
| `make build` | Build the binary |
| `make test` | Run all tests |
| `make test-offline` | Run all tests with no internet access, like CI |
| `make test-e2e` | Run end-to-end tests |
| `make test-e2e-legacy` | Run end-to-end tests against the legacy rollback server |
| `make docker-build` | Build Docker image |
| `make run-http` | Run HTTP server locally |
| `make docker-run-http` | Run HTTP server in Docker |
| `make loadtest` | Run a load test against an existing StreamableHTTP server |
| `make test-http` | Test HTTP health endpoint |
| `make clean` | Remove build artifacts |
| `make help` | Show all available commands |

`make loadtest`  defaults to 2 workers, 2 requests per second per worker, and a 30-second duration. Override these with `LOADTEST_WORKERS`, `LOADTEST_QPS`, and `LOADTEST_DURATION`; use `LOADTEST_FLAGS` for additional flags such as `-v`. 

## Contributing

Read [`CONTRIBUTING.md`](CONTRIBUTING.md) for local setup, code standards,
testing requirements, and the pull request process.

## License

This project is licensed under the terms of the MPL-2.0 open source license. Please refer to [LICENSE](./LICENSE) file for the full terms.

## Security

For security issues, please contact security@hashicorp.com or follow our [security policy](https://www.hashicorp.com/en/trust/security/vulnerability-management).

## Support

For bug reports and feature requests, please open an issue on GitHub.

For general questions and discussions, open a GitHub Discussion.
