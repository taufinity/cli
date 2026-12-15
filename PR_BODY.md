# Make CLI tests deterministic

## Summary

Remove shared process state that made the CLI tests order-dependent:

- Isolate the auth API URL selection used for credential files between tests.
- Restore elevation and MCP flag globals after each test and reset them before root-command execution.
- Restore the slog default logger before the MCP log file is closed, so it never remains pointed at a closed log file.
- Treat test-binary build failures as failures instead of silently skipping them.

## Testing

`go test ./...` with a clean `HOME` and `-shuffle=on`, repeated three times.

## Source/Why

Source: shared package-level CLI configuration, credential-host selection, logging, and test-build handling.

Why: each test must own and clean up the state it uses so test order cannot change the result.
