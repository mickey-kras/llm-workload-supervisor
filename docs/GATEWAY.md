# A private gateway for Chat Completions

The [qualification fixture](../examples/opencode) connects a client to one model. The broker and gateway run in the same test process. They have separate functions. Neither ships with the supervisor.

| Part | Responsibility |
| --- | --- |
| Client | Supply one bearer credential. Approve tools in an isolated workspace |
| Gateway | Check the client and the exact model ID. Check a complete answer before it reaches the client |
| Broker | Request a lease from the local operator. With permission, start the workload from Idle |
| Execution proxy | Check the lease, register each turn and record completion |
| Supervisor | Own GPU transitions, recovery and release |

Use the existing [requester ingress](OPERATIONS.md#optional-requester-ingress) for a workflow with fixed bytes. A conversation changes its request with each turn. Keep this fixture on its own adapter route.

## Test without a GPU

```sh
go test -race -count=1 ./examples/opencode ./internal/proxy ./cmd/llm-workload-proxy
```

The tests use an operator fixture, SQLite and a local model fixture. They check the HTTP and tool contracts. They cannot prove network isolation on your host.

<a id="test-with-a-real-model"></a>

## Test with a real model

This test puts a real vLLM server behind the same gateway, adapter, proxy and SQLite store. It needs a GPU. It needs no supervisor deployment, thus it does not check GPU transitions or release.

1. Make sure that no other work uses the GPU. Start a vLLM server on `127.0.0.1` with the [tool call parser and the reasoning parser](OPERATIONS.md#vllm-kv-cache-and-batching-options) of the model.
2. Set `LWS_MODEL` to the served model name and `LWS_MODEL_URL` to the origin of the server, for example `http://127.0.0.1:8000`.
3. If the server requires a key, set `LWS_MODEL_KEY_FILE` to a private file that contains only the key.

```sh
export LWS_MODEL LWS_MODEL_URL LWS_MODEL_KEY_FILE
go test -count=1 -v -run '^TestGatewayModel$' ./examples/opencode
```

The test sends a plain turn, one tool call and its result. It runs no tool. The gateway must approve each answer of the model. With `LWS_OPENCODE_BIN` set, `TestOpenCodeCLI` uses the same server in place of the scripted model. See [Repeat the tests](OPENCODE.md#repeat-the-tests). Stop the server after the test.

### Results

**Status** — Passed on 2026-12-27 on one Ubuntu host. The results do not include the supervisor, GPU transitions or a second host.

| Item | Value |
| --- | --- |
| Operating system | Ubuntu 26.04 |
| GPU and driver | One RTX 5090 with 32 GB, driver `595.112.07` |
| Client | OpenCode `v2.6.7` |
| Model files | NVFP4 checkpoint and the chat template of the model |
| Server options | Context limit of 32768 tokens and the two parsers of the model |

| Model | vLLM build | Load | Gateway turns | OpenCode read | OpenCode edit |
| --- | --- | --- | --- | --- | --- |
| Qwen3.8-27B | `0.36.0rc1.dev87+gb85b9a354` | 93 s | 5 of 5, 0.3 s to 0.9 s for each turn | 5 of 5, 3 s | 5 of 5, 7 s |
| Qwen4-35B-A3B | `0.36.0rc1.dev87+gb85b9a354` | 120 s | 5 of 5, 0.1 s to 0.2 s for each turn | 12 of 13, 1 s to 2 s | 5 of 5, 4 s |
| Muse Glimmer 1.5 30B | `0.36.0rc1.dev481+g5abeebdb5` | 89 s | 5 of 5, 0.6 s to 4.5 s for each turn | 5 of 5, 3 s to 4 s | 11 of 13, 9 s to 10 s |

Qwen4 needs `--tokenizer-mode hf`. The three failed runs did not repeat in eight more runs of the same exercise. OpenCode sets no temperature, and the gateway refuses a tool call that is not exact. Thus a different answer from the model fails the run and changes no file.

Muse Glimmer can write a short note beside a tool call. The answer is the text after the last tool.

After each run, the server stopped and the GPU memory in use returned to the value before the run.

## Run on Ubuntu

1. Complete the [tool test](TOOL-CALLING.md). Stop the trusted proxy. Keep the workload, the served model name and the same private state. Keep `LWS_WORKLOAD` and `LWS_MODEL` if you set them for the tool test. The gateway then accepts only that model and starts only that workload.
2. Configure the [local operator](OPERATIONS.md#local-operator-protocol) for this release. Run the broker under the operator account. A separate broker host needs a trusted local process on the GPU host to call the operator. Never expose operator stdin or the database over the network.
3. Prepare three different [private keys](INTEGRATION.md#trusted-adapter-ingress). Each file must hold 64 random lowercase hex digits. Give the agent only a private copy of the client key. Keep the execution and completion keys on the GPU host.
4. Set the variables below to absolute paths. Use the bound loopback endpoint for `UPSTREAM`. Run the proxy as the service account.

```sh
"$PROXY" -state "$STATE" -listen 127.0.0.1:9180 -upstream "$UPSTREAM" \
  -workload "${LWS_WORKLOAD:-coding}" -execute-route POST:/v1/chat/completions \
  -require-supervisor-lease -ingress-mode adapter \
  -execution-credential-file "$LWS_EXECUTION_FILE" \
  -completion-credential-file "$COMPLETION_FILE"
```

In another terminal, start the temporary broker and gateway from the repository root. Set `LWS_CLIENT_FILE` and `LWS_EXECUTION_FILE` to the client and execution key paths. Use Ctrl+C to stop the test server.

```sh
export LWS_CLIENT_FILE LWS_EXECUTION_FILE
LWS_SERVE_GATEWAY=1 go test -count=1 -timeout=0 -v -run '^TestServeGateway$' ./examples/opencode
```

The server listens on `127.0.0.1:8787`. Only `POST /v1/chat/completions` is available. Model discovery and management have no public route. Remove the active client key file to revoke new requests. Restart with a new key to grant access again.

By default, select the workload before the test. Set `LWS_ALLOW_COLD_START=1` on the test server to let the broker start the workload from Idle. The broker reads status for every request. It sends the complete observed precondition with `activate-workload`. For an active target, only a matching, healthy, open generation can supply the committed fence in a deferred response.

With `-require-supervisor-lease`, the proxy blocks execution if ownership changes to User after that check. Without the option, the original User path stays available. The broker cannot switch from media or training. It does not retry after a stale fence, timeout, cancellation or failed recovery.

## Response and network checks

The gateway requests one JSON response, up to 4 MiB. It checks the model, finish reason, tool name and arguments. It builds a new answer or a complete event stream with a final `[DONE]` marker. A refusal sends no model bytes.

By default, the live server allows only text answers and a read of `fixture.txt`. Only a separate key for the edit test can select the three approved operations. The gateway accepts one key at a time. Add a separate content policy before use with private data.

Keep the [agent boundary](../SECURITY.md#agents-and-tool-executors). Run the client on a separate host or in an isolated network namespace with a different UID. Use an authenticated, encrypted channel for the gateway port only. A private network such as Tailscale is optional. Do not forward the execution proxy or runtime port.

Before the host test, check these conditions as the agent.

- Only the gateway endpoint is reachable. A direct connection to the runtime and to the execution proxy must fail before HTTP. A 401 response means the port is reachable.
- The agent cannot open the state, key files, systemd units or operator profile on the GPU host.
- Network policy blocks all other destinations. Inspect the connection records for the test interval. Do not collect bodies, headers or tool output.

Loopback and an API key alone cannot isolate local users. Some vLLM routes need no key. Record the isolation result separately from the CPU tests.
