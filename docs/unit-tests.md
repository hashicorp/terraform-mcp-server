# Unit tests

[Back to the contribution guide](../CONTRIBUTING.md)

Unit tests must be fast, repeatable, and independent of live Terraform
services. Put them next to the behavior they cover.

## What to test

For an MCP tool, cover:

- Tool name, description, and annotations
- Required inputs and schema constraints
- Output schema and empty-result shape
- Blank, invalid, and conflicting inputs
- Response mapping and pure helper behavior
- The regression demonstrated by a bug fix

Registration tests belong in `pkg/mcp-official/tools/tools_test.go` or the
nearest toolset test. Shared client, credential, session, and middleware
behavior belongs in the package that owns it, not in an individual tool test.

## Keep unit tests local

Unit tests must not require credentials or make external network calls. Use:

- `httptest.Server` for HTTP backend behavior
- MCP in-memory transports for server registration and calls
- `t.TempDir` and `t.Setenv` for isolated filesystem or environment behavior

Do not weaken an assertion or skip a test only to make a change pass.

CI runs the tests with `make test-offline`, which sends every outbound HTTP
call to a proxy on a closed local port. A test that tries to reach the
internet fails with an error like:

```text
proxyconnect tcp: dial tcp 127.0.0.1:9: connect: connection refused
```

Point that test at an `httptest.Server` instead. Run `make test-offline`
locally to check before you push. It also clears `TFE_TOKEN`, but tests can
still find a token in `~/.terraform.d/credentials.tfrc.json` from
`terraform login`, so a test that builds a TFE client should always set
`TFE_ADDRESS` to a fake server.

This only catches HTTP clients that use the proxy settings from the
environment, which includes `go-tfe`, `go-retryablehttp` and Go's default
client.

## Run tests

Run the changed package while developing:

```shell
go test ./path/to/changed/package
```

Run the non-live application packages before review:

```shell
go test ./cmd/... ./pkg/... ./version/...
```

Run the CI unit-test target:

```shell
make test-offline
```

> [!CAUTION]
> `make test` runs `go test -v ./...`. If HCPT credentials are exported, tests
> under `test/terraform/` may contact a real service. Unset those credentials
> unless you intend to run live tests against an isolated test organization.

For concurrency changes, also run the race detector on the affected package:

```shell
go test -race ./path/to/changed/package
```

Docker-backed public Registry and transport tests are documented in
[`e2e/README.md`](../e2e/README.md).
