# OpenCode with a local model

Use [OpenCode v2.6.7](https://github.com/anomalyco/opencode/releases/tag/v2.6.7) as a separate client. The supervisor does not install OpenCode. Start with the [read-only profile](../examples/opencode/read-only.json) and a disposable Git repository.

## Client settings

| Setting | Value |
| --- | --- |
| Provider | `supervised` with `@opencode/ai/providers/openai-compatible` |
| Base URL | `http://127.0.0.1:8787/v1` on the client. On a separate host, forward only the [gateway](GATEWAY.md) over an authenticated private channel |
| Credential | `{env:LWS_GATEWAY_TOKEN}` for the read-only client. The live test reads the client copy from `LWS_CLIENT_FILE` |
| Model | Select `supervised/coder`. The request uses the exact model ID `local-coder`. In a live test, `LWS_MODEL` replaces this ID with the served model name of the deployment |
| Limits | 32768 tokens of context, 4096 tokens of output. Use the same limits on the server |
| Capabilities | Text input, text output and function calls. No model discovery |
| Timeouts | 300000 ms for headers, 60000 ms between chunks, 600000 ms total. The gateway allows 240 seconds per turn |

The title, summary and compaction agents use the same provider. The profiles disable background compaction, warming and local discovery plugins. They deny other providers, MCP servers, skills and web search. The test uses an empty home and disables project configuration, updates and model downloads.

Keep the [network and identity checks](GATEWAY.md#response-and-network-checks) in place. The test rejects unexpected HTTP requests that use its outbound proxy. This check cannot detect all network traffic.

## Repeat the tests

Run the CPU tests from the repository root with Go 1.27.5. They check both profiles, operator decisions, tool arguments, registration and completion. They need no OpenCode binary, cloud account or GPU.

```sh
go test -race -count=1 ./examples/opencode
```

For the client tests, use a separate Linux account with Git and the verified OpenCode binary. The Linux x64 release archive `opencode-linux-x64.tar.gz` has SHA-256 `528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217`. Set `LWS_OPENCODE_BIN` to the absolute path of the executable.

```sh
export LWS_OPENCODE_BIN
go test -count=1 -v -run '^TestOpenCodeCLI$/^read$' ./examples/opencode
```

The test creates a fresh repository, client key and model fixture. The real client must read `fixture.txt` once, return the tool result and answer with the exact random value. All files must stay unchanged.

Run this second command only to approve the [edit fixture](../examples/opencode/editable.json) in a separate temporary repository.

```sh
go test -count=1 -v -run '^TestOpenCodeCLI$/^edit$' ./examples/opencode
```

The test first checks that the Go test fails. The client must read `answer.go`, change only `return 41` to `return 42` and run `go test ./...`. The harness checks the complete file contents and repeats the test. Both runs use a scripted model behind the real proxy and SQLite store.

To use a real model in place of the scripted model, set `LWS_MODEL` and `LWS_MODEL_URL` as in [Test with a real model](GATEWAY.md#test-with-a-real-model). The gateway approves only the exact tool calls of the two exercises. Thus a different call from the model fails the test and runs nothing.

Shell tools can inherit client environment variables. The scripted edit test uses only a temporary synthetic key in a private configuration file outside the repository. It checks that the command receives no key in its environment. Do not give a shell tool a live credential. A separate tool identity and a credential broker are necessary for general use.

## Check a separate client against Ubuntu

**Status** — The CPU and scripted client tests do not qualify a GPU host. Record this result separately.

1. Complete the [GPU test](TOOL-CALLING.md) and start the [gateway fixture](GATEWAY.md#run-on-ubuntu). Use a separate, unprivileged client. Confirm that the client cannot reach the raw runtime or the proxy.
2. Forward the gateway to the client loopback address above. Give the client only its own private key file. Set `LWS_CLIENT_FILE` to its absolute path.
3. Use the read-only test below. Check that the gateway sends two requests to the same model. Check the answer, the two completions and the absence of connections to other destinations.

```sh
export LWS_OPENCODE_BIN LWS_CLIENT_FILE
LWS_OPENCODE_LIVE=1 go test -count=1 -v -run '^TestOpenCodeLive$' ./examples/opencode
```

### Approve the disposable edit test

Use this separate step only after the read test passes. Prepare a new key for this test alone. On both hosts, set `LWS_EDIT_FIXTURE_FILE` to the private copy of this key. Keep the original `LWS_CLIENT_FILE` so each peer can check that the keys differ.

Restart the test gateway with `LWS_EDIT_FIXTURE_FILE` in its environment. This replaces read access with permission to read `answer.go`, make the exact one-line edit and run only `go test ./...`. The client uses the temporary key in a private file outside the disposable repository.

```sh
export LWS_EDIT_FIXTURE_FILE
LWS_OPENCODE_LIVE=1 go test -count=1 -v -run '^TestOpenCodeLiveEdit$' ./examples/opencode
```

Stop the test gateway and remove both copies of the temporary key. Clear `LWS_EDIT_FIXTURE_FILE` before you start the read-only gateway again. Check the four completions, the exact diff and the passing test.

### Host checklist

Record each case below. Keep only versions, elapsed time, counts, status and the decision. Exclude prompts, tool arguments, file contents and keys.

| Case | Required result |
| --- | --- |
| Cold start | Idle refuses a start by default. With explicit permission, the broker starts only the configured workload |
| Busy or recovery | A media job, trainer, User ownership or failed recovery leaves the current workload unchanged |
| Offline | Stop the test gateway before a request. Stop the client at its deadline. No other provider receives the request |
| Invalid key | A different test key gets 401 before activation |
| Tool denial | A request outside the approved path cannot read or change a file |
| Cancellation | Stop the client during a turn. Check the registration before further work. An interrupted activation must finish under operator control |
| Rejected answer | An invalid tool call yields 422. The client receives no partial result |

## Diagnose a failure

- **Client** — Check the exact binary version, provider ID, profile and client channel. A denied tool can be an error event even when the process exits successfully.
- **Gateway** — Check the client key for 401, the model and history for 400, and the response policy for 422. A 404 can show an unsupported discovery route.
- **Admission** — For 409, check the owner, active workload, operator status and recovery state. Do not force a switch or reuse a fence.
- **Runtime** — For 502 or a timeout, check the proxy, model readiness, pinned template and parser. An upstream refusal can leave unfinished work. Inspect the [recovery procedure](OPERATIONS.md#resolve-orphaned-work) before another try.

The gateway sends `X-Should-Retry: false` on errors. A lost connection can still cause a client retry. Stop the client on an uncertain outcome. Do not repeat the operation automatically.
