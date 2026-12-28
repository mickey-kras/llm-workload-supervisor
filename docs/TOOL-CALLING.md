# Check a tool call through the execution proxy

See [serving options](OPERATIONS.md#vllm-kv-cache-and-batching-options) before this test.

## CPU test

Run this test from the repository root with Go 1.27.5.

```sh
go test -race -count=1 -run '^TestNativeTool' ./internal/proxy
```

The test uses a local HTTP server and the SQLite store. It sends three requests for each response format. The first asks for a text answer. The second asks for one tool call. The third returns the result with the same call ID.

Each request must have one registration and one completion. A JSON response needs a finish reason for each choice. A stream needs the `[DONE]` marker. An argument fragment, a disconnect or the end of the input cannot prove completion. The test checks that a restart keeps unfinished work and refuses a duplicate request.

## Ubuntu GPU test

**Status** — No hardware result yet for this test. The CPU test does not check a model, a driver or GPU release. The [test with a real model](GATEWAY.md#test-with-a-real-model) has results for the three tested models behind the gateway and the proxy, without the supervisor.

1. Use an isolated Ubuntu host and a private test state. Exclude other clients during the test. Record the Git commit, Ubuntu release, GPU, driver and exact vLLM build. Pin the wheel digest and model revision before the run.
2. Configure a workload with a [tested model](OPERATIONS.md#vllm-kv-cache-and-batching-options), for example [Qwen3.8-27B NVFP4](https://huggingface.co/nvidia/Qwen3.8-27B-NVFP4). Use a context limit of 32768 tokens or more. Select automatic tool choice. Complete the [model checks](MODEL-CHECKS.md) and record the template digest.
3. The test uses the workload `coding` and the model name `local-coder`. For a different deployment, set `LWS_WORKLOAD` to the workload ID and `LWS_MODEL` to the exact served model name. Use the same two values in each command below. Run the test one time for each model.
4. Set `MODE` and `PROXY` to the absolute paths of the matching binaries. Set `STATE` to the test database and `UPSTREAM` to the loopback endpoint in the binding. Add the runtime flags of the deployment to each mode command.
5. Start the [trusted proxy](INTEGRATION.md#configure-the-execution-proxy) as the same desktop account. Use this mode only for the local test. Keep the model server and the proxy on loopback.

```sh
"$PROXY" -state "$STATE" -listen 127.0.0.1:9180 -upstream "$UPSTREAM" \
  -workload "${LWS_WORKLOAD:-coding}" -execute-route POST:/v1/chat/completions
```

In a second terminal, check for zero unfinished requests before the run. Use the same variables as above. Stop on a failure. Do not retry a turn with an unknown outcome.

```sh
set -eu
pending() {
  sqlite3 -readonly "$STATE" 'SELECT count(*) FROM registered_work WHERE completed_at IS NULL'
}
test "$(pending)" = 0
"$MODE" -state "$STATE" -target "${LWS_WORKLOAD:-coding}" switch >/dev/null
LWS_STATUS=$("$MODE" -state "$STATE" status)
export LWS_STATUS
LWS_QUALIFY_GPU=1 LWS_PROXY_PORT=9180 \
  go test -v -count=1 -timeout=20m -run '^TestQualifyToolGPU$' ./internal/proxy
unset LWS_STATUS
test "$(pending)" = 0
"$MODE" -state "$STATE" -target idle switch >/dev/null
nvidia-smi --query-compute-apps=pid,used_memory --format=csv
```

The test uses the current fence. It sends six requests with different IDs and an output limit of 4096 tokens. It checks both JSON and event streams. The only tool is a constant lookup. The test executes no command from the model.

| Check | Pass condition |
| --- | --- |
| Text | The answer is `ready`. The reasoning of the model is not part of the answer |
| Tool | One `lookup_color` call with only `item` equal to `sky` and a nonempty ID |
| Result | The client returns `blue` with that ID. The final answer is `blue` |
| Timing | Record the six elapsed times and status codes. Each turn must finish within 180 seconds |
| Drain | Zero unfinished rows after the proxy commits completion |
| Release | The switch to Idle succeeds, the workload cgroup is empty and the model process no longer holds GPU memory |

Completion can commit after the last response byte. If the count is positive, check the count again before you switch. If it stays positive, stop and [inspect the work](OPERATIONS.md#resolve-orphaned-work). Keep only the version data, limits, digests, times and results. Exclude request bodies, tool output, credentials and lease data.
