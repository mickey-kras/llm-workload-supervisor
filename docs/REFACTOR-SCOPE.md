# Runtime refactor scope

This branch is a preparation step. It does not complete the daemon migration.

| Target | Current implementation | Remaining work |
| --- | --- | --- |
| One state writer | Existing locked SQLite clients | One daemon, a Unix socket API, and a stateless CLI |
| One state machine per GPU | Optional UUID for runtime probes and owned launches | Device-keyed state, leases, transitions, and migration |
| Workload drivers | Cold start and stop on the existing runtime | Separate service and transient-job drivers |
| Admission proxy | Existing request accounting and fences | Move state writes and lifecycle requests to the daemon |

The packages keep the experimental training executables for existing installations.
An accepted trainer binding pins the executable path and SHA-256 digest for recovery and launch checks.
Retire the executables after the generic finite-job replacement provides a migration for these bindings.
See [issue 451](https://github.com/mickey-kras/llm-workload-supervisor/issues/451).

Existing template validation, resource limits, and setup cleanup stay supported.
Their replacements must preserve the accepted configuration and desktop actions.
Removing their implementations alone would break those contracts.

## Idle hibernation

The supervisor releases a vLLM workload with a cold stop.
A stop releases the unit, its cgroup and its GPU memory.
The next start uses the normal release, external-process, capacity and limit checks.

vLLM sleep mode is an optional setting of a supervisor-managed vLLM launch. It is off by default.
vLLM sleep mode needs `VLLM_SERVER_DEV_MODE=1` for its HTTP endpoints.
The [vLLM security guidance](https://docs.vllm.ai/en/latest/usage/security/) describes these unauthenticated development endpoints.

Thus a launch with sleep mode gives vLLM a Unix socket in a private directory and no TCP listener.
Only the service UID can open that socket, and the supervisor and the proxy check the peer UID.

With sleep mode, a switch to another model moves the weights of the active model to host memory.
The supervisor confirms the sleep with the vLLM status and with the GPU memory of the unit.
A sleep that the supervisor cannot confirm becomes a cold stop.
At most one model sleeps. A switch to Idle, a trainer, setup and recovery stop each unit.

See [issue 629](https://github.com/mickey-kras/llm-workload-supervisor/issues/629).
