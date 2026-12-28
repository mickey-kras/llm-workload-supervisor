# Deploy and use

- [Install and manage desktop workloads](#local-gnome-desktop-installation)
- [Switch, recover or change ownership](#use-and-recover-workloads)
- [Make a backup, restore or roll back](#make-a-backup-restore-and-roll-back-state)
- [Operator protocol](#local-operator-protocol), [requester ingress](#optional-requester-ingress), [idle policy](#demand-activation-and-inactivity-idle-plan)

## Local GNOME desktop installation

The Debian package includes CLI, proxy, one-shot operator, GNOME extension and Gtk4 and Libadwaita setup. It requires GJS, Gtk4, Libadwaita and systemd. GNOME Shell 50 is the initial target.

CI builds for Linux amd64 and arm64 do not qualify distributions or hosts. Before production controls, qualify real Shell 50 rendering, keyboard and accessibility, session restart, logout and login, NVIDIA, dependencies and package installation. Also qualify cross-version managed upgrade, complete rollback and fence rotation. Headless widget and protocol tests do not qualify the host: see [#146](https://github.com/mickey-kras/llm-workload-supervisor/issues/146) and [#148](https://github.com/mickey-kras/llm-workload-supervisor/issues/148).

### Install and configure

Install a verified release `.deb` with the distribution package manager. Open **LLM Workload Setup** as the desktop account. Installation only adds files: maintainer scripts never inspect sessions, open user databases, stop workloads or enable arbitrary users' services.

Applications and environments must already exist. Setup never installs or updates them. Setup downloads a model only when you select `Download`. Other installation controls remain future work. ComfyUI workflows choose their models.

The vLLM model card has a `Where to get a model` button. It opens a section, and the section opens by itself when the installation lists no model. The section downloads a model from Hugging Face in the safetensors format. It also shows an `hf download` command to copy.

To download a model in setup, enter its name from the model page in the form `ORG/MODEL`, and select `Download`. Setup needs your models folder first. See `Choose your models folder…` below. The model goes into its own folder in the models folder. The section shows the size on disk during the download.

`Stop download` stops the download. The files so far stay in the folder, and `Download` continues with them. Setup also stops the download when you close setup or remove the application from setup. After the download, setup lists the model and chooses it for a vLLM that Supervisor starts.

Setup downloads only into a new folder, or into a folder where it started the same model before. Setup records each of these folders in a file in `~/.config/llm-workload-supervisor/model-downloads`. It refuses a folder that exists for another reason, such as a model of the same name from another organization. Move or rename that folder first.

Setup runs `llm-setup model-download` as the desktop account. This action runs the `hf` command of Hugging Face with the model name and the folder. It looks for `hf` beside the vLLM executable first, then in `~/.local/bin`, `/usr/local/bin` and `/usr/bin`. When there is no `hf` command, the action says how to install it. It reads the version of the `hf` command first, because the form of the options changed in release 1.0.

A download leaves Python files, pickle files and other weight formats on the server, such as `.bin`, `.pt`, `.gguf` and `.onnx` files. The model checks refuse code and pickle files, and vLLM reads none of the other formats. A repository that has more folders can still fail the file check. The check names the folder to move.

The `hf` command uses the token and the cache of your account, and it contacts Hugging Face. No other setup action contacts a remote host. A download runs no code of the model. A downloaded model is not a checked model: the model check runs before the first start.

When you already chose a model, the command to copy puts the new model into its own folder beside it.

Discovery reads the GPU memory with `nvidia-smi --query-gpu=memory.total`. When it has the memory, the section also gives the largest model size. This size is about 75% of the memory of the largest GPU. The rest is for the context.

After the download, select `Check again`: setup lists the new folder beside the models that you chose.

To list your models on a first setup, select `Choose another model…`, then `Choose your models folder…`. Choose the folder that holds one folder for each model. Setup lists each model folder in it for a vLLM that Supervisor starts. A model folder is a folder with a regular `config.json` file. Setup reads folder entries and file types only, and changes nothing in the folder. Setup does not follow a link.

Setup stores the folder in `~/.config/llm-workload-supervisor/model-library.json`, and the next discovery lists its models again. Setup scans no folder that you did not choose. To choose another folder, use the button again. To make setup forget the folder, delete the file.

Setup rejects unsupported Shell versions or sessions. A new system-wide extension can need logout and login for discovery. Then enable **LLM Workload Supervisor** in GNOME Extensions. Setup enables future-login reconciliation without `--now`: a oneshot, not a UI daemon.

The OS home of the effective account fixes `~/.config/llm-workload-supervisor/operator.json`. Ambient HOME and XDG overrides cannot choose runtime configuration. SQLite holds the accepted catalog and opaque revision. Setup owns `catalog.json` for setup and backup only. Ordinary controls ignore mirror edits.

Setup exposes `discover`, `probe`, `correct-gpu`, `prepare`, `fingerprint`, `render-owned`, `drafts`, `save-drafts`, `verify-bindings`, `validate`, `apply`, `reconcile`, `idle-policy-tick`, `remove-integration`, `model-status`, `model-check`, `sandbox-check`, `model-library`, `model-download`. Request and response commands use strict versioned stdin and stdout JSON. The desktop supplies requests and shows concrete previews.

### Manage workloads in setup

Open **Manage workloads** from LLM Workload Control or the packaged application list. LLM Workload Control is the **Workloads** tile in GNOME Quick Settings.

1. Select application cards. Select **Continue**. Setup shows ComfyUI and vLLM once each and selects an unambiguous recognized installation.
2. Choose one model per application, except ComfyUI. Discovery refresh reads metadata without startup. To leave an application for later, select `Set up <application> later` on its card. Select **Continue**.
3. Review the summary, finish active jobs, switch to Idle, confirm **Finish setup**. This permits Supervisor starts and stops. Switching away closes ComfyUI.
4. On the done page, setup runs the model checks of each LLM workload that cannot start without a check. It checks one model at a time. While a check runs, setup shows the file that it reads, its number and the share of the model read. Setup then shows the result of each. The `Stop checks` button stops the run, and setup then stores nothing for that workload.

When the review matches the active setup, setup does not apply the configuration again. If the model of a workload must pass a check before the workload can start, the main button has the label `Check models`. This button only runs those checks.

Setup shows a spinner and names each background step while it runs. Examples are the first discovery, the installation checks after **Continue**, the configuration check and the vLLM sandbox check. While `Check again` or another installation check runs, a spinner replaces the status icon of the installation card and shows beside the Configuration details title.

For a new managed vLLM launch, setup lists the model folders beside the models that you configured before. When you choose a model folder, setup also lists the model folders beside it. A model folder is a folder that contains a `config.json` file. Setup reads the folder names, the file types and the `config.json` files. It does not follow links, open the weights or load a model. The model checks still run before a launch.

Setup also compares the architecture that the `config.json` file names with the architectures that the selected vLLM lists. It reads the model registry file of the vLLM package as text, and does not run vLLM. When vLLM does not list the architecture, the model list marks the model, and a warning shows when you choose it. The warning tells you to update vLLM or to choose another model. When vLLM removed the architecture, the warning names the vLLM version that removed it.

The warning does not stop you from choosing the model. vLLM can load some models through a plugin or through its Transformers backend. Setup gives no warning when it cannot read the registry or the `config.json` file.

Discovery and preview never start applications, load models or change services. Automatic and manual configuration share validation. Activation rejects stale configuration or previews, edited integration files, live workloads, unfinished transitions, unsafe ownership or state relocation and blocked installations.

New or edited adopted services receive read-only launch and cgroup preflight and complete activation and GPU-release checks. `render-owned` previews. `apply` creates managed files. The controller rechecks model identity before admission.

| Control or condition | Behavior |
| --- | --- |
| **Save selections for later** | Saves choices without selectable workloads. `Set up later` closes without applying. Save first to keep new choices |
| Gear, **Back** | The gear opens service, endpoint, launch and resource settings at the view's beginning. **Back** returns to the originating screen and gear and keeps selections and edits. Detail pages have no `Cancel` button. To undo an edit, change the field back |
| Candidate | Shows the short name of the service or address and its status. **Advanced settings** shows the full identity, one part on each line, as wrapped selectable text. **Change installation…** lists each installation with its full identity. `Use installation` checks and reviews. Only **Finish setup** activates |
| Missing or unsupported installation | Offers location or address fallback and missing-evidence guidance. Custom wrappers or ambiguity need supported launches or validated Advanced configuration. Healthy endpoints do not prove ownership |
| Inspection failure | Separate guidance for stopped services, missing paths or models and unreachable addresses. **View details** opens Configuration details, which shows the reported problems. Use **Copy details** to copy them or `Check again` to repeat inspection |
| Multiple blockers | Independent checks report together. Dependent checks need reinspection after evidence repair |
| **Edit application** | Reopens the same flow. Retains workload identity and unrelated settings. Supports rename and edit |
| **Remove from supervisor** | Configuration only. Rejects active or referenced workloads. Finish work and switch Idle. Preserves applications, models, workflows and external configuration |
| Stale draft | Reopen Manage workloads before retrying |
| Interrupted activation | Resumes its recorded configuration. Editing stays disabled until completion |

For installed vLLM without a supported service, choose **Change installation…**, then **Choose installed executable…**. In **Advanced settings**, choose **Review changes** and an existing model directory. **Continue** validates both and previews a managed launch. Canceling a chooser retains its previous selection.

Advanced settings separates common fields, **Resource checks** and **Launch details**. Resource checks also has the [resource limits](RESOURCE-LIMITS.md#desktop) of a managed launch. **Setup settings** has the **Host protection** page. Launch details separates managed options from external adoption.

Recognized external services and drop-ins keep launch options. ComfyUI retains its service configuration. Optional gears keep managed-launch and explicit-binding workflows. An external vLLM service pins its model: each different model needs its own service.

Supported external `ExecStart`, `Environment`, `WorkingDirectory` path tokens can begin with `%h`. Resolution requires one effective-UID entry in trusted root-owned local `/etc/passwd` matching loaded systemd configuration. Setup rejects missing or NSS-only records, ambient HOME fallback and other expansions. Expanded paths undergo literal-path ownership, permission and symlink checks. See [configured workloads](INTEGRATION.md#configured-workloads).

### Application discovery

`llm-setup discover` returns saved state and ComfyUI and vLLM `applications` candidates. It checks two default loopback ports and recognizable user-service metadata. Loaded metadata plus unchanged supported launch files define service endpoint and identity. Endpoint observations do not prove ownership. Existing profiles remain unchanged. Errors differ from empty inventories.

Discovery also returns the advisory `escapeRoutes` list. `[]` means that the scan found nothing, and `null` means that no scan ran. See [escape route report](RESOURCE-LIMITS.md#escape-route-report).

```sh
printf '%s' '{"app":"vllm","endpoint":"http://127.0.0.1:8000"}' | llm-setup probe
printf '%s' '{"app":"vllm","reference":"/models/model","referenceKind":"model-directory"}' | llm-setup probe
```

`app`: `comfyui` or `vllm`. Select exactly one `endpoint` or `reference`. `referenceKind`: `application`, `application-directory`, `configuration`, `model-directory`.

| Input or observation | Contract |
| --- | --- |
| Endpoint | Loopback HTTP(S) origin. No credentials, path, query or fragment |
| Reference | Absolute clean path. Configuration, model, directory or ComfyUI references need regular files or directories without symlinks |
| vLLM application alias | Target and every link hop must pass executable trust checks |
| vLLM application-directory | Known filenames directly in selected directory and `bin`. No recursion, content inspection or execution |
| ComfyUI | `/system_stats` version. No model picker |
| vLLM | `/version`, `/v1/models`. Groups same-root aliases. Model references from simple launches. With an API key, models are `unknown` |
| Optional API absent | `unsupported` or unknown loaded state |
| Verified stopped unit / failed connection | `not-running` / `unreachable`. Never successful empty inventories. Retains saved references |

Served identities prove neither disk inventory nor distinct physical models. Selecting files proves no compatibility. Candidates keep `lifecycleControl: "unverified"`. `recognized`/`configurationStatus` mean preparation, not GPU qualification. `prepare` rereads the installation and returns a profile. `verify-bindings`, review and confirmed `apply` still gate activation.

Stopped ordinary services without ControlGroup support restricted placement on systemd 252, 255 and 259 with authoritative active-manager and app.slice metadata. Escaped names, templates, custom slices and unknown versions need explicit qualified evidence. Runtime rechecks placement and launch identity. Systemd upgrades can need setup refresh.

Discovery uses fixed GET routes, without redirects or ambient proxies, 1 MiB responses, 3-second probes and a 15-second total. It never starts applications, loads or unloads models, downloads files, scans drives or writes configuration.

External adoption checks effective units, ordered contributing-file hashes and pre-start commands. Allowed commands: system `true`/`false` with optional `--`, or `test` with one `-e`, `-f`, `-d`, `-r`, `-w`, `-x` or `-s` predicate and absolute clean path. Originals and vLLM `--max-model-len`/`--served-model-name` remain. The bounded [KV cache and batching options](#vllm-kv-cache-and-batching-options) also remain. Unsupported syntax, wrappers and escaped launches get guidance. Managed launches use a separate restricted format.

Every vLLM launch also needs the [hardened settings](INTEGRATION.md#hardened-vllm-launch). For a managed launch, the model folder must contain the `chat_template.jinja` of the model. The [model checks](MODEL-CHECKS.md#chat-template) pin its SHA-256.

### Model files in a managed vLLM launch

The generated user service mounts the model directory read-only. This includes the weights, tokenizer, configuration and chat template. Systemd gives the service a private writable directory for cache and temporary files. A unit from this release serves a [model view](MODEL-CHECKS.md#model-view) instead: the service sees only the checked files, read-only, and cannot reach the model directory. Files that no loader reads, such as a quantizer report, stay in the folder and do not block the launch.

A unit with a model view also makes the home directory read-only, so the private directory is the only place that the service can write. The launch option to [keep caches between runs](MODEL-CHECKS.md#keep-caches-between-runs) adds a cache directory of the unit.

The unit uses private mount propagation so later host mounts cannot replace parts of the read-only model tree. Stop the unit before unmounting host storage that it uses. The running unit retains its mounts until it stops.

Before upgrading an active installation, use the currently activated release and its matching runtime flags to switch to Idle. Use `llm-mode -target idle switch` for Supervisor ownership or `llm-mode -target idle user-switch` for User ownership. Cold-stop any service left sleeping with `systemctl --user stop UNIT` before setup. A newer binary cannot use state marked for a previous release.

If the active release has an earlier managed unit, the same Idle switch checks its binding and stops it. For a latched Supervisor state, run `llm-mode recover` to drain work and cold-stop the earlier unit, even when its boot policy is `retain`. If recovery retains another workload, switch to Idle before running setup. For latched User ownership, stop the affected services and check Idle with `llm-mode -target idle recover-user`.

An older managed unit cannot start until you run the setup again. Use a separate process to update model files, then repeat the model checks before serving. Adopted services keep their existing filesystem policy.

The program `llm-sandbox-launch` makes this sandbox. The service starts it, and it becomes vLLM when the sandbox is ready. The service then has no capabilities, cannot get new privileges and cannot make a user namespace. All filesystems are read-only except its private directories and the system mounts below `/dev`, `/proc` and `/sys`. If the sandbox fails, the start fails with status `226/NAMESPACE`.

The launcher needs a user namespace. Ubuntu 23.10 and later restrict unprivileged user namespaces. The packaged AppArmor profile gives the permission to the launcher only.

Setup checks the sandbox before it lets you finish a managed vLLM workload. The check starts the launcher in a temporary unit, and changes nothing. If the host refuses the namespace, setup shows **Allow the vLLM sandbox**. That button runs `/usr/libexec/llm-workload-supervisor/allow-sandbox` through `pkexec`, so you must give the administrator password.

The helper installs and loads the profile. The next start uses it, and you do not have to log out. Then setup checks again. Installing the package does not load the profile. To do the same step in a terminal, run:

```sh
sudo /usr/libexec/llm-workload-supervisor/allow-sandbox
```

The release archive has the profile at `packaging/apparmor/llm-workload-supervisor-sandbox-launch`. Hosts without the restriction need no profile. To remove the profile, run `sudo apparmor_parser --remove /etc/apparmor.d/llm-workload-supervisor-sandbox-launch`, then delete the file.

Release 0.1.25 and earlier used a profile for the systemd user manager. Each program of the login session got that profile. It stops the access of strict snap applications to the session bus, and it lets each program make user namespaces.

If the kernel has this earlier profile, setup shows **Update the permission**. The helper then removes the earlier profile and loads the new one. A managed unit from an earlier release cannot start after this step. Finish setup to replace these units.

The supervisor checks the loaded service properties. The host kernel enforces write access. Keep the weights, tokenizer and metadata inside the model directory. A link to a file on a writable filesystem can leave that file outside the read-only mount. Run the model checks before serving.

### vLLM KV cache and batching options

vLLM manages the KV cache. The supervisor accepts only a small set of KV cache and batching options. It refuses all other options. We verified the options against vLLM 0.14.1, the minimum serving version.

A managed launch can have a `serving` object in its owned launch. Without the object, setup adds no serving options to the command. With the object, the unit gets all of the defaults below explicitly. Thus a vLLM update cannot change them silently. A catalog with a `serving` object requires catalog version 6 or later. A drafts file with one is drafts version 3.

| Option | Rendered value | Setting in `serving` |
| --- | --- | --- |
| `--gpu-memory-utilization` | `0.90` | `gpuMemoryPercent`: 50 to 95 |
| `--kv-cache-dtype` | `auto` | `kvCacheDType`: `auto`, or `fp8` for a tested model |
| `--enable-chunked-prefill` | Always | None |
| `--enable-prefix-caching` | Always, except for diagnosis | `disablePrefixCaching: true` renders `--no-enable-prefix-caching` |
| `--prefix-caching-hash-algo` | `sha256`, with prefix caching | None. SHA-256 prevents hash collisions between prefixes |
| `--max-num-seqs` | Not set, or `64` for a hybrid model | `maxNumSeqs`: 1 to 64 |
| `--max-num-batched-tokens` | Not set | `maxNumBatchedTokens`: 256 to 65536. This is the chunked prefill budget |
| `--tokenizer-mode` | Not set | `tokenizerMode`: `hf` only |
| `--enable-auto-tool-choice` and `--tool-call-parser` | Off | `toolCallParser`: the tested parser of the model |
| `--reasoning-parser` | The parser of the model, if we tested one | `reasoningParser`. Setup sets it. Rendered last |
| `--enable-sleep-mode` and `--uds` | Off | `sleepMode: true`. Needs catalog version 10 |

Some models write their reasoning before the answer. Without a reasoning parser, vLLM puts that reasoning in the answer. Setup reads the model architecture and selects a parser that is part of vLLM. The parser moves the reasoning to a different field of the response.

Setup uses `muse_glimmer` for Muse Glimmer, `qwen3` for Qwen3.8 and `qwen4` for Qwen4 MoE. A different model gets no reasoning parser. The supervisor refuses parser plugins, because a plugin is Python code.

### Sleep mode

Sleep mode is off by default. With `sleepMode: true`, the model does not stop when you switch to another model. vLLM moves its weights to host memory and frees the GPU. A switch back to the model then takes about one second.

- The sleeping model keeps its full size in host memory. The tested models kept 17 to 24 GB. It also keeps about 1.5 GB of GPU memory.
- At most one model sleeps. A switch to Idle, a training job, setup and recovery stop each unit.
- The supervisor confirms each sleep. If it cannot confirm the sleep, it stops the unit.
- If the next model does not fit with the sleeper, the supervisor stops the sleeper and tries again.
- The vLLM server listens only on a Unix socket in a private directory. Clients use the supervisor proxy.

A workload from an earlier release keeps its launch. To add the parser, open the settings of the workload, select **Use installation** and finish setup.

**Automatic tool choice** is optional. In Launch details, enable the serving options and select **Enable automatic tool choice**. The label shows the parser of the selected model. To edit a draft, add `"toolCallParser"` with the parser of the model to the version 1 `serving` object. Keep the other options. Review the flags before you apply.

Each model architecture has one tested tool call parser. It operates together with the reasoning parser of the same architecture. The supervisor refuses all other combinations, unless you select an [untested parser pair](#untested-parser-pair).

| Model | Architecture in `config.json` | Tool call parser | Reasoning parser |
| --- | --- | --- | --- |
| Qwen3.8 | `Qwen3_5ForConditionalGeneration` | `qwen3_coder` | `qwen3` |
| Qwen4 MoE | `Qwen4MoeForConditionalGeneration` | `qwen4` | `qwen4` |
| Muse Glimmer | `MuseGlimmerForConditionalGeneration` | `muse_glimmer` | `muse_glimmer` |

Without its reasoning parser, Qwen3.8 puts its reasoning in the answer, also when it calls a tool. Thus the tool call parser of a model needs the reasoning parser of that model.

Use an NVFP4 checkpoint, for example the [Qwen3.8-27B NVFP4 checkpoint](https://huggingface.co/nvidia/Qwen3.8-27B-NVFP4), with the checked safetensors files and the approved chat template. The supervisor checks the model architecture and quantization. The NVFP4 version floor is vLLM 0.27.0. This floor alone does not prove that a build supports the model.

Check the model and [built-in parser](https://docs.vllm.ai/en/latest/features/tool_calling/) on the installed build. For an adopted unit, set the two tool flags and the reasoning parser exactly once. A plugin path is invalid.

#### The fp8 KV cache

The `fp8` dtype stores the KV cache in 8-bit floats. The same GPU memory then holds more context. We measured it on one host on 2026-12-28.

| Item | Value |
| --- | --- |
| Host | Ubuntu 26.04, NVIDIA RTX 5090 with 32 GB, driver 595.112.07 |
| Options | Context 32768, GPU memory use 0.90, 64 sequences |
| Tests | The [real model test](GATEWAY.md#test-with-a-real-model) and the OpenCode test, three times each |

| Model | vLLM | Dtype | Start | KV cache tokens | Tokens per second at 1, 8 and 32 requests | Tests |
| --- | --- | --- | --- | --- | --- | --- |
| Qwen3.8-27B NVFP4 | 0.36.0rc1.dev87 | `auto` | 95 s | 76904 | 60, 451, 819 | 6 of 6 |
| Qwen3.8-27B NVFP4 | 0.36.0rc1.dev87 | `fp8` | No start | | | |
| Qwen4-35B-A3B NVFP4 | 0.36.0rc1.dev87 | `auto` | 125 s | 86388 | 164, 952, 1561 | 5 of 6 |
| Qwen4-35B-A3B NVFP4 | 0.36.0rc1.dev87 | `fp8` | 124 s | 132201 | 166, 967, 1564 | 6 of 6 |
| Muse Glimmer 1.5 30B NVFP4 | 0.36.0rc1.dev481 | `auto` | 91 s | 447897 | 62, 495, 1836 | 6 of 6 |
| Muse Glimmer 1.5 30B NVFP4 | 0.36.0rc1.dev481 | `fp8` | No start | | | |

For Qwen4 MoE, `fp8` holds 53% more KV cache tokens. The throughput and the start time did not change. Thus the supervisor accepts `fp8` for the architecture `Qwen4MoeForConditionalGeneration`.

Qwen3.8 and Muse Glimmer did not start with `fp8`. FlashInfer compiles a kernel for their `fp8` path at start, and it found no `nvcc` compiler. The sandbox of a managed unit is read-only, so this step cannot run there. The supervisor refuses `fp8` for these models and for all other models.

The one failed test for Qwen4 with `auto` was an OpenCode read turn. The same turn passed in two more runs.

#### Untested parser pair

A model without a row in the table above has no tested parser. For a managed launch, you can name a built-in vLLM parser pair in the draft. Add these fields to the version 1 `serving` object:

| Field | Value |
| --- | --- |
| `untestedParsers` | `true` |
| `toolCallParser` | The name of a built-in tool call parser of vLLM, for example `hermes` |
| `reasoningParser` | Optional. The name of a built-in reasoning parser of vLLM |

The supervisor then does not derive a parser from the model, and it does not check the model architecture or the quantization. Setup refuses the selection if the help of the installed vLLM does not list the tool call parser. The vLLM help lists no reasoning parsers, so vLLM checks that name when it starts.

A name has lowercase letters, digits, `_` and `-`. Thus a path or a plugin module is always invalid. An adopted unit cannot use an untested pair.

Setup shows the workload as untested in Launch details and in the review. To remove the selection, clear the checkbox. A wrong pair can fail without an error: the model can put its reasoning in the answer. Thus [test the pair with a real model](GATEWAY.md#test-with-a-real-model) before you use it.

To disable tools, clear the checkbox or remove the field and apply again. For an adopted unit, remove the two tool flags and record the new launch fingerprint. A tool call is a request. Only the client can approve and run it.

vLLM picks a tokenizer mode for some model architectures. For Qwen4, vLLM picks `qwen4`. This mode needs Python code from the checkpoint and refuses a Jinja chat template. Thus the chat endpoint answers 400.

With `tokenizerMode: "hf"`, vLLM uses the tokenizer files and the pinned chat template that the model checks accept. Setup refuses every other mode, because we tested only `hf` with the pinned chat template. The help check proves that the installed vLLM lists `hf` as a choice.

A model can also have a plain tokenizer in a `tokenizer-compat` folder. With `tokenizerCompat: true` in the managed launch, the service gets those files at the top level of its model view. It does not see the Python files of the model. Refer to [Compatible tokenizer](MODEL-CHECKS.md#compatible-tokenizer). The option is off by default.

When the option is on and the launch has no `tokenizerMode`, setup sets `tokenizerMode: "hf"`, and the review shows it. Setup refuses the option for a model directory without a usable `tokenizer-compat` folder.

`--max-model-len` (`maxModelLen`) stays the main control of the KV cache size. The supervisor accepts the `fp8` KV cache only for a model architecture that passed a run with it. See [the fp8 KV cache](#the-fp8-kv-cache). The supervisor does not support CPU offload of the KV cache, disaggregated prefill or `--calculate-kv-scales`.

Before preview and apply, setup runs `vllm serve --help=all` with the executable of the managed launch. A plain `--help` shows only the option groups. Setup reads at most 1 MiB of output and stops the command after 2 minutes. Setup refuses the launch if the help does not show an option or a rendered value. It never passes an unknown option to vLLM.

An adopted launch can use the same options, with the same values and bounds. The qualification refuses a value out of bounds, an unknown option, a repeated option, and `--enable-prefix-caching` together with `--no-enable-prefix-caching`. The qualification accepts only the forms `--option value` and `0.NN`, such as `--gpu-memory-utilization 0.85`.
Adopted launches are grammar-bounded but not help-checked: by design, no pinned executable exists for an adopted launch, so setup cannot run `serve --help=all` for it.

#### Setup controls

In setup, the Launch details page of a managed vLLM launch has a "KV cache and batching" group. A new managed draft carries the pinned defaults, so the unit renders them explicitly from the first apply. An earlier draft without the object keeps its earlier bytes until the operator enables the group. Disabling the group restores the earlier bytes again.

GPU memory use is 0.50 to 0.95, shown as the exact rendered value (default 0.90). Maximum concurrent sequences is 1 to 64. The chunked prefill budget is 256 to 65536 tokens. An empty field keeps the vLLM default.

The KV cache dtype is `auto` or `fp8`. Setup refuses `fp8` for a model without a passed run. The diagnosis-only switch disables prefix caching (`--no-enable-prefix-caching`) and never combines with the prefix caching flags.

A check box sets the `hf` tokenizer mode (`--tokenizer-mode hf`). Keep it off, unless vLLM picks a mode that refuses the pinned chat template.

The models page has a check box with the label `Use the compatible tokenizer (no custom code)`. It shows for a model folder that has a `tokenizer-compat` folder, and it is off by default. Turn it on for a model such as Qwen4, because the tokenizer of that model runs Python code. The launch then uses `--tokenizer-mode hf`. Run the model checks again after you change this choice, because a stored result applies to one choice only.

A hybrid model has state layers, such as Mamba or linear attention layers. Qwen3.8 and Qwen4 are examples. vLLM keeps one state block for each running sequence. Its default of 256 sequences can need more blocks than fit on the GPU, and the engine then fails at start. Setup reads `config.json` of the model. For a hybrid model with an empty field, setup renders 64 sequences, and the review shows the limit. A value that you set stays.

#### Capacity admission

At start, vLLM reserves `gpu-memory-utilization × total VRAM`, independent of the model size. Thus admission uses that reservation for a launch that sets `--gpu-memory-utilization`: every launch with a `serving` object, and each adopted launch with the option. The supervisor reads `memory.free` and `memory.total` from `nvidia-smi`. The requirement is the larger of `requiredMiB` and the reservation, rounded up to whole MiB. The supervisor adds the capacity headroom to it.

For an adopted launch, the supervisor reads the option from the fingerprinted launch file. A changed file fails admission.

### Upgrade and interrupted activation

Before package replacement, use active controls to finish or stop admitted jobs, reach stable healthy Idle with closed admission, stop proxies and prevent external restart. Installation and setup do not do this operator decision.

New entrypoints reject the previous activated release before opening or migrating state. Activate through setup. Changed releases need valid full semantic versions and a stable target with strictly higher major, minor or patch version. `0.1.7-SNAPSHOT-<hash>` can activate `0.1.8`, not `0.1.7` or another snapshot. Hashes prove no order. Exact-release reapplication, including snapshots, remains supported.

Activation holds controller and exclusive-proxy gates and verifies GPU release for existing and proposed mappings before snapshotting. Private `backups/activation-*` contains integrity-checked previous binaries and checksums, profile, accepted catalog, deployment marker, state and exact accepted owned-unit bytes. `owned-units.json` records SHA-256 hashes. `owned-units/` holds bytes. Keep this complete rollback tuple.

After each committed activation, setup keeps the three newest `activation-*` tuples and deletes older ones. To keep an older tuple, copy it outside `backups/` first.

The snapshot also keeps the API key file of each managed vLLM workload in `owned-keys/`, with mode `0600`. A key file that did not exist is not in the snapshot. After rollback, run setup again to create it.

Stored [model check](MODEL-CHECKS.md#results) results have format version 3. A result of another version reads as `not_scanned` until the checker checks the model again. After an upgrade, run the checks of each LLM workload again. An earlier release reads version 3 results as stale. After a rollback, run the checks again.

Checker revision 2 leaves out files that no loader reads, so a result of revision 1 reads as `not_scanned` with `checker-changed`. A managed unit gets its model view when you run the setup again. Until then, a model folder with a left-out file refuses the launch.

Setup shows the stored model check status of each workload. See [Status display](MODEL-CHECKS.md#status-display). To read the status, run `llm-setup model-status` as the desktop account with the request `{"version":1}` on standard input. The action changes nothing. It writes one JSON object to standard output: `{"version":1,"models":[...]}`. The `models` list has one entry for each accepted workload.

To calculate the file digests of workloads again, give their IDs in the `"recheck"` array, for example `{"version":1,"recheck":["chat"]}`. Setup reads the files again only when the stored result applies to the workload. The entry then has `"rechecked":true`. The request is at most 8 KiB and names at most 32 workloads.

A request with a recheck stops after 30 minutes. Other requests stop after 5 minutes. The desktop writes each failed action to the user journal. To find these errors, run `journalctl --user -g 'llm-setup model-status failed'`.

To run the model checks of a workload, use `Run checks` on its Model scan card, or run `llm-setup model-check` as the desktop account. See [Running checks](MODEL-CHECKS.md#running-checks). The action changes only the stored check result of that workload. It reads only the local model files and makes no network requests. The action needs an activated setup outside maintenance. A run stops after 60 minutes.

Each finished run replaces the stored result, also with findings or an error. To find failed runs, run `journalctl --user -g 'llm-setup model-check failed'`.

Setup rejects stale previews before maintenance. Reopening resumes the exact pending request. Post-commit failures proceed forward, never undo a committed catalog. Never delete maintenance or migration metadata to bypass failure.

### Restore and rollback

Use the [full restore procedure](#make-a-backup-restore-and-roll-back-state), keeping components stopped. Restore state, profile, ownership metadata and compatible binaries from one verified matching backup. Install the matching backend and extension packages. `manifest.json` records release and executable SHA-256. Check the saved mode-`0600` binaries before making recovery copies executable (`0700`).

| Backup | Destination beneath `~/.config/llm-workload-supervisor/` |
| --- | --- |
| `operator.json`, `catalog.json`, `ownership.json` | Same names |
| `manifest.json` | `activated-binaries/manifest.json` |
| `llm-mode`, `llm-workload-proxy`, `llm-operator`, `llm-setup` | Same names under `activated-binaries/` |
| `owned-keys/` files | Same names under `vllm/`, service-owned, mode `0600` |

Check the plain private `owned-units/` files against `owned-units.json` and saved catalog launch fingerprints. Restore saved filenames to `~/.config/systemd/user/`, service-owned, mode `0600`. You can recreate absent destinations.

Replace the existing trusted regular units only if their fingerprints match the failed deployment's accepted catalog. Preserve and investigate foreign, modified, symlinked or untrusted files. Remove the failed-activation units only when that catalog proves current bytes and the restored catalog no longer references them. Never delete other units or drop-ins.

Run `systemctl --user daemon-reload` before reconciliation or runtime restart. Check each restored unit's expected file and absence of unexpected drop-ins. Older backups without owned-unit snapshots need separately verified original bytes, or forward repair.

While stopped, preserve the failed deployment's `transaction.json`, `activation.json`, `owned-units-journal.json` for investigation, then remove them from private configuration. If you cannot check the exact backup and binary pair, repair forward.

### Remove and reinstall

Before package removal, run `llm-setup remove-integration`: it stops the recorded idle timer, then removes only recorded timer and reconciliation enablement links. It never stops workloads or deletes modified or unowned integration files. Disable the extension through GNOME Extensions.

Package removal deletes package-owned binaries, extension, launcher and units. Private profiles and workload units, models, state, audit and backups remain. Reinstall the matching release or activate a newer release through setup.

### Continuous integration coverage

See [development](MAINTENANCE.md#development) for package and setup CI. Automated checks do not replace the [host acceptance requirements](#local-gnome-desktop-installation).

#### Installed applications that need correction

Detection checks known executables in standard directories, at most 32 clean absolute PATH directories, saved selections, `~/.local/bin` and `/opt/vllm` (including `bin`). vLLM also checks `~/AI/vllm` and `~/AI/vllm-supervisor`, including `bin`/`.venv/bin`. It also checks the executable of each managed launch in the accepted catalog. It never runs programs or recursively scans home. Elsewhere, select an executable or folder. Folder checks cover only known filenames directly and in `bin`. Unreachable defaults do not mean absent applications.

For blockers, open application settings and **View details**. Executables, interpreters, scripts and search directories and data paths must exist, belong to you or root and lack world-write permission. Group write requires your membership. This single-admin policy does not isolate your group members. Checks include symlink targets and all traversed ancestors.

Correct or select trusted paths, then `Check again`. Setup never copies programs, changes ownership or permissions, removes arguments or rewrites external units to qualify them.

GPU correction uses the shared trusted NVIDIA inventory. With one supported GPU, **Configure GPU** previews and **Apply GPU configuration** confirms a drop-in. No per-application selection. Numeric CUDA ordinals need not match NVIDIA indices. Multiple GPUs need supervisor-wide configuration, not multi-GPU scheduling.

Automatic correction requires a stopped unmanaged user service with its fragment directly in `~/.config/systemd/user`. It rejects managed services or pending activation. After rechecking service, launch files and GPU inventory against the preview fingerprint, it creates `UNIT.d/zz-llm-workload-supervisor.conf`, reloads and reinspects. It replaces no file, edits no original unit and starts nothing. Post-write reload or validation errors report the saved override: repair and recheck.

Manual fallback: **Copy reviewed override** copies only the proposal. Ask the service administrator to review, install and reload it. A restart-policy blocker can propose `Restart=no`, disabling automatic crash recovery. Correct remaining launch, model and trust blockers. `Check again` refreshes installation and main card in place. Fresh qualification unlocks `Use installation`.

**Copy diagnostic report** gives a bounded cross-installation report of application, entry kind, installed and qualified states and blocker categories. On the settings page of one application, it covers that application only. The report leaves out a default address that does not answer when the same application has an installation. The report excludes paths, service identities, models, GPU UUIDs, endpoints and raw errors. Local **Copy details**/**Copy reviewed override** contain concrete local data: review before sharing.

<a id="operate-and-recover-workloads"></a>

## Use and recover workloads

Use pinned binaries and complete [deployment flags](DEPLOYMENT.md#deploy-the-supervisor). Replace the placeholders. Put flags before the single command. Never start runtimes independently.

After setup, `llm-mode` gets the [runtime flags](DEPLOYMENT.md#controller-configuration) from the activated profile. Then `[runtime flags]` in the examples is not necessary.

### Check the deployment

Run `doctor` first when a control fails or when you do not know the state:

```sh
/PINNED/RELEASE/llm-mode [runtime flags] doctor
```

`doctor` runs the existing checks in sequence. It checks the operator profile, the deployment marker against the activated release and the accepted catalog. Then it runs `verify-host` on the accepted catalog, and `status`.

Each check prints `ok` or `FAIL`. A `next` line gives the operator step. `doctor` stops at the first failed check and exits nonzero. It changes state only as `status` does.

### Switch workloads

```sh
/PINNED/RELEASE/llm-mode [runtime flags] -target text switch
/PINNED/RELEASE/llm-mode [runtime flags] -target media switch
/PINNED/RELEASE/llm-mode [runtime flags] -target idle switch
```

After reconciliation, Supervisor-only `switch` verifies before admitting `text`/`media`. `idle` keeps admission closed.

### Boot and explicit recovery

Define user-systemd startup in the deployment repository:

1. Disable independent runtime activation, including timers, sockets and update jobs. Keep units for controller use.
2. Run pinned reconciliation with complete flags after durable-state and user-systemd prerequisites.
3. Make successful reconciliation mandatory before proxies or workload automation. `After=` alone is insufficient: use required dependencies, propagate nonzero exit, never ignore failure with `-`.
4. Keep failures latched and admission unavailable. Never automatically loop `recover`, `recover-user`, `resolve-work` or `restore-state`. Inspect the state and runtime evidence first.

Reconciliation never resumes jobs or takes User ownership. Inspect User state and check with `recover-user`. Return control explicitly before Supervisor automation. Do not repeatedly reconcile User state. Actual units, identities, targets and automation are deployment-specific.

```sh
/PINNED/RELEASE/llm-mode [runtime flags] status
/PINNED/RELEASE/llm-mode [runtime flags] reconcile
/PINNED/RELEASE/llm-mode [runtime flags] recover
```

| Command | Evidence and outcome |
| --- | --- |
| `status` | Persisted ownership and admission and observed active workload. Not full readiness or release proof. Can latch Supervisor observation failures. Check the exit code and JSON |
| Idle `reconcile` | Success means stable, healthy and closed. Select text or media through the controller. A running unit with resource limits and boot policy `retain` must pass its checks. On a definite failure, reconcile does not keep the unit. It stops the unit, as it stops each unit that it does not keep, and exits nonzero with the cause. The state keeps the workload that reconcile kept, with error health and closed admission. A failure that proves nothing latches the error state and does not stop the unit. Reconcile and setup refuse that state. Run `llm-mode recover`. Then fix the cause that the error names. If you cannot fix it, run `llm-mode -target idle switch`. Then remove the limits through setup |
| `recover` | Repair Supervisor failure first. Closes admission, rotates fence, waits up to `-drain-timeout` before stopping media. Old registrations keep completion authority. Failure or cancellation leaves closed admission, error health and unknown runtime. A running unit with resource limits and boot policy `retain` must pass its checks, as in reconcile. When the checks pass, `recover` keeps the unit. On a definite failure, `recover` stops the unit and does not latch the error state again. It exits nonzero with the cause. A failure that proves nothing latches the error state and does not stop the unit. The state is stable and healthy for the workload that `recover` keeps. When that workload is Idle, admission stays closed. Otherwise, admission opens for that workload. Fix the cause that the error names. If you cannot fix it, remove the limits through setup. Setup removes the limits only from Idle, so switch to Idle first when `recover` keeps another workload |

Resolve orphaned work before destructive recovery. For suppressed probe and command-output details, inspect `systemctl --user status UNIT` and `journalctl --user -u UNIT`. The supervisor does not copy suppressed output to journals.

### Interrupted legacy discovery

If temporary Ollama discovery remains unfinished, the supervisor blocks recovery, activation and catalog changes. The supervisor refuses new sessions. Cleanup needs the current schema: otherwise use a compatible release before upgrading.

1. Pause external control, timers and other activation paths. As the desktop account, run:

   ```sh
   /usr/bin/llm-setup temporary-status
   ```

2. Read unit, invocation, session ID and token. Stop the proxy. Substitute the returned values:

   ```sh
   printf '%s\n' '{"id":"SESSION_ID","token":"SESSION_TOKEN","externalControlPaused":true}' | /usr/bin/llm-setup temporary-cleanup
   ```

Cleanup validates session, launch files and invocation before stopping. Completion requires inactive service and empty cgroup. Changed invocation or failed checks keep the gate closed: inspect, repair, retry. Never delete the session record.

### Ownership and unfinished work

```sh
/PINNED/RELEASE/llm-mode [runtime flags] -target text take-control
/PINNED/RELEASE/llm-mode [runtime flags] -target media user-switch
/PINNED/RELEASE/llm-mode [runtime flags] -target idle return-control
/PINNED/RELEASE/llm-mode [runtime flags] -target idle recover-user
```

CLI ownership commands need a target and complete runtime flags.

| Command | Contract |
| --- | --- |
| `take-control` | Supervisor → User. Closes admission, rotates fence, drains registrations and verifies target before ownership commit |
| `user-switch` | User-owned selection of text, media or idle |
| `return-control` | Explicitly selects Supervisor workload |
| `switch` | Rejects User ownership |

`user-switch`/`return-control` authorize terminating all User work, including queued media and same-target transfers. Both runtimes stop before target startup. Stable healthy User execution bypasses leases only for the selected workload. Admission stays closed. Switching, idle or error blocks execution.

User forwarding holds a shared cross-process handoff lock. A User switch or return closes admission, stops runtimes and checks release. It then acquires the exclusive lock before restarting anything. It waits up to `-drain-timeout` for handlers. Stalled handlers fail closed. Cancel requests or stop proxies before recovery.

Every proxy sharing state must support this handoff locking.

Every transfer, User switch and recovery rotates the fence and durably records source and target ownership and outcome.

#### Recover after a failed transfer or switch

Inspect the committed owner and runtime evidence. Failure retains the last owner, and rollback never restarts User work. Repair the cause. Supervisor owner: `recover` with complete flags. User owner: select the workload to preserve:

   ```sh
   /PINNED/RELEASE/llm-mode [runtime flags] -target media recover-user
   ```

Use text or idle when appropriate. `recover-user` verifies without starting or stopping runtimes, preserves User ownership and closed admission. Idle verifies configured release policy. Repair or explicitly stop runtimes after failure, then retry. Resume only the verified owner's path. Never repeatedly reconcile User state.

### Resolve orphaned work

For investigated work without completion authority, such as lost registration tokens, this procedure stops all running work.

1. Stop every state-file proxy and wait for shutdown. Do not use older proxies without lifetime locks.
2. Record an incident reason:

   ```sh
   /PINNED/RELEASE/llm-mode [runtime flags] -resolve-reason 'operator incident reference' resolve-work
   ```

3. Confirm success. First, all proxies must release their lifetime locks. The command closes admission, rotates the fence, stops both runtimes and checks empty cgroups. It then atomically abandons unfinished work and records an audit event. Stop or verification failure leaves unfinished work and closed admission.
4. Run `recover`, restart proxies, select the workload.

### Restore state

Before any proxy starts on restored state, follow [backup restoration](#restore-a-backup), including `restore-state`. Ordinary restart preserves its fence.

<a id="retain-or-archive-audit-history"></a>

### Keep or archive audit history

Guided setup prunes audit history automatically. Each login reconcile (`llm-setup reconcile`) removes eligible records older than 90 days, in batches of 256, until none remain. It uses the same protection rules as `prune-audit`. A pruning failure makes the reconcile service fail. To keep older history, archive consistent [SQLite backups](#back-up-before-an-upgrade) within 90 days.

To prune with a different cutoff, run batches manually:

```sh
/PINNED/RELEASE/llm-mode -state /PRIVATE/DURABLE/STATE/state.db \
  -audit-before CUTOFF_RFC3339 -audit-batch 256 prune-audit
```

Replace the cutoff and path placeholders. Repeat until `prunedAuditRecords=0`. Default batches remove at most 256 parents (configurable maximum 1024), plus events and snapshots. Keep in-progress or current-fence transitions and those referencing unfinished work. Prune restoration and work-resolution history only when neither unfinished work nor live transitions remain. Always keep each kind's latest record.

Use normal recovery for protected evidence. Never manually delete it or rotate fences solely to prune. Unchanged workloads keep current-fence history until a normal switch, ownership change or recovery rotates the fence. Schedule archives and storage checks. Archive more or add storage if unresolved evidence grows.

Pruning holds the controller lock, not proxy shutdown, and preserves unfinished evidence in one SQLite transaction. Ctrl-C cancels lock waits. Deletion reuses pages without shrinking files. For physical reclamation: stop proxies and controllers, make a backup, then use SQLite `VACUUM` with enough temporary space. Never copy or replace live databases or discard WAL.

<a id="back-up-restore-and-roll-back-state"></a>

## Make a backup, restore, and roll back state

Restore changes lease identity. Ordinary restart does not. Keep all affected components stopped throughout replacement and recovery.

<a id="back-up-before-an-upgrade"></a>

### Make a backup before an upgrade

Record the pinned binary version and checksum and complete runtime and proxy configuration. Stop the controller automation, block new execution, finish or stop jobs, then stop every proxy and runtime sharing state. Prevent maintenance restarts.

Keep previous binaries and configuration before new processes open state. The state database needs no manual backup for an upgrade. The first new process that opens it takes a [pre-migration snapshot](#pre-migration-snapshots) before it changes the schema.

Make a manual SQLite backup only to keep state longer than the snapshot retention, or to archive audit history. Use SQLite backup or a verified consistent snapshot, including all audit and migration metadata. Never copy only a live WAL database's `.db`. Protect backup and state directories with service-private permissions. Check the integrity.

Before upgrading, [select an explicit media policy](DEPLOYMENT.md#select-an-explicit-media-policy). `restore-state` and `prune-audit` need no media stop policy.

After upgrading Supervisor state, reconcile with new pinned binary and matching flags before proxies. For User state, inspect and `recover-user`. Reconcile rejects it. `return-control` requires explicit intent. Validate the deployment before work. Follow [ownership recovery](#ownership-and-unfinished-work).

<a id="pre-migration-snapshots"></a>

### Pre-migration snapshots

A process that opens a state database with an older schema takes a snapshot before it applies a migration. A new database or a current database gets no snapshot. The snapshot is a consistent SQLite copy that includes the WAL contents. The process checks the snapshot integrity and schema version before it migrates. If the snapshot fails, the process does not migrate and stops with an error.

The snapshot is in the private directory of the database, with mode `0600`. The name shows the old schema version and the UTC time, for example `state.db.pre-v18-20261110T073005Z.bak`. Each new snapshot deletes older snapshots of the same database, so only the three newest stay. Three snapshots let you roll back after a second quick upgrade, and they limit disk use. To keep an older snapshot, copy it to a different directory.

A snapshot contains only the state database. It does not contain binaries, configuration, owned-unit bytes or the API key files of vLLM workloads.

To roll back the database with a snapshot:

1. Stop every proxy, controller automation and runtime sharing state, as in [Restore a backup](#restore-a-backup) step 1.
2. Move `state.db` and its `state.db-wal` and `state.db-shm` files to a different private directory. Keep them for investigation.
3. As the service identity, copy the snapshot to `state.db` with mode `0600`. Do not copy WAL or SHM files.
4. Install the previous binaries and configuration. They must support the schema version in the snapshot name.
5. Continue with [Restore a backup](#restore-a-backup) from step 3. Use the previous binary for `restore-state`.

If a newer binary opens the restored state, it migrates the state again and takes a new snapshot.

### Restore a backup

A backup's incarnation can predate live state. `restore-state` must rotate it before any proxy starts, after every backup installation, never ordinary restart.

A state database backup holds no API key files of vLLM workloads. Setup activation backups keep them, see [restore and rollback](#restore-and-rollback). If a key file is missing after a restore, run setup again. It creates a missing key file for each managed vLLM workload.

1. Stop every proxy, controller automation and runtime sharing state. Finish or stop admitted jobs and prevent restart. Controller and proxy lifetime locks serialize commands, not earlier file replacement or external runtime stopping.
2. Install a consistent backup at the configured private service-owned state path. Never copy live `.db` alone or leave another database's WAL or SHM files alongside it.
3. Prepare restored state:

   ```sh
   /PINNED/RELEASE/llm-mode -state /PRIVATE/DURABLE/STATE/state.db restore-state
   ```

The initialized supervisor database cannot be an empty placeholder. No runtime flags or backup copying occur. Success prints closed state and a new incarnation. Atomic changes: Supervisor ownership, unknown active workload, closed admission, abandoned restored active work, invalidated transitions and an audit record. Failed work and transition history remains. On failure keep everything stopped and repair before retrying.

If `restore-state` reports unfinished training, recover all of it as the service identity:

   ```sh
   /PINNED/RELEASE/llm-mode [runtime flags] -all-restored training-recover
   ```

The command requires stopped proxies. It reads the unfinished training IDs of the state and recovers each ID in sequence. For each ID, it prints one JSON line with the ID, the query category and the state. Last, it prints the count in `recoveredTraining`. Output never contains payloads or tokens.

Use restored accepted-catalog runtime configuration and trainer bindings. Runtime commands reject `-catalog`.

| Query category | Recovery |
| --- | --- |
| `reserved job` | Blocks restore. Before retrying, complete recovery and check recursive cgroup and GPU release |
| `preparing claim` | Reserves no GPU, does not block restore. Recovery records `interrupted` without stopping a trainer |

The query excludes finished jobs and interrupted claims.

The command stops at the first failed recovery, and the error names the ID. Keep components stopped. Repair runtime and configuration failures, then run the command again.

A failed query, or no reserved job despite the error: keep stopped, investigate path and schema. Never guess IDs, edit state or bypass the guard. Recovery preserves persisted terminal outcomes, otherwise records `interrupted`. It never resumes or relaunches training. Backups prove no completion. After recovery, retry `restore-state`.

4. Keep proxies stopped. Run pinned `reconcile` with full matching flags and the same `-state`. Continue only after stable, healthy success. Failure: inspect the runtime before explicit `recover`. Start any needed workload through the controller.
5. Start the proxies. Clients get the new fence. Proxies reject backup fences.

`restore-state` holds the exclusive proxy lifetime lock before database opening through completion. Proxies hold shared locks until handlers finish. This proves proxy shutdown only: operators must stop runtimes before replacement, including execution outside proxies.

### Roll back a release

No automatic downgrade. Check the exact binary and database schema and behavioral compatibility before older binaries open state. The guard rejects newer schemas. Matching schema numbers prove no fencing, handoff or completion compatibility. Never edit migration metadata.

Older binaries reject database schema v19. To roll back past this release, restore a verified database backup from before v19, such as a `state.db.pre-v18-*.bak` [pre-migration snapshot](#pre-migration-snapshots).

A managed launch with read-only model files requires catalog v7. Remove the managed launch before a downgrade to a binary that lacks v7 support.

Older binaries also reject catalog v5 and v6. Before you stop components and install an older binary, remove all resource limits and [vLLM serving options](#vllm-kv-cache-and-batching-options). Setup then writes the lowest version the catalog needs. Run `llm-setup discover` and read `request.catalog.version`: 4 with trainers, 2 with owned launches, 1 otherwise. Version 5 means limits remain. Version 6 means serving options remain.

To remove the limits in the setup application, open the settings of each limited workload. Select **Advanced settings**, then **Resource checks**. Clear **Limit the resources of this workload**. Then apply. Alternatively, restore a backup from before the limits.

Saved selections with limits make `drafts.json` version 2. Saved selections with serving options make it version 3. An older setup reads only version 1. An older setup opens and shows that the saved setup drafts are unusable. It cannot continue.

To use it again, move `drafts.json` aside or delete it. Setup then starts without the saved selections. A moved file keeps them for a later setup.

Before you install the older binary, clear the limits of each saved selection. Then save the selections again.

Make sure that the top-level version is `1`. With `jq`, run `jq .version ~/.config/llm-workload-supervisor/drafts.json`. Without `jq`, run `grep -oE '"version": *[0-9]+' ~/.config/llm-workload-supervisor/drafts.json | head -1`. The first match is the top-level version. A missing file is also safe.

Stop and block components as above, and preserve the failed database for investigation. Select verified binaries, configuration and managed owned-unit bytes and hashes. Select a matching pre-upgrade backup or pre-migration snapshot for the database. Follow [desktop restoration](#restore-and-rollback), protecting foreign or modified units and refreshing the user manager. Complete every restore step, including `restore-state`, with a binary qualified for that backup and protocol. Never mix proxies that lack required handoff or lifetime locks with newer controllers.

Reconcile, check closed-state recovery and refresh client fences before execution. Rollback loses post-backup work and audit updates. If the previous release cannot do this safely, keep admission closed and repair forward.

## Local operator protocol

`/usr/bin/llm-operator` accepts no arguments and never listens on a socket. It handles one on-demand request per process under the local account's authority, without changing automation grants. Setup is separate.

Effective-UID OS lookup ignores HOME and XDG. Anchored no-follow descriptors read `~/.config/llm-workload-supervisor/operator.json`. Its directory chain and home must not be group- or world-writable. Ancestors can be root-owned. The regular profile must be account-owned. Only setup writes it.

Version 1 fields: `statePath`, `activatedRelease`, `systemctlPath`, `nvidiaSMIPath`, `gpuIndex`, optional `capacityHeadroomMiB`, `statusTimeoutSeconds`, `operationTimeoutSeconds`. Paths are absolute and clean. Only accepted SQLite supplies the live catalog. After acquiring the controller gate, the process checks activation before opening or migrating state.

### Request and response

Send one compact JSON document, newline, then close stdin: maximum 16 KiB and two seconds. Reject unknown, duplicate, case-aliased or trailing fields or documents. Request IDs use 1–64 ASCII letters, digits, hyphen, underscore and period bytes for correlation, never leases.

```json
{"protocolVersion":1,"requestId":"r1","action":"status"}
```

```json
{"protocolVersion":1,"requestId":"r2","action":"user-switch","target":"speech","expected":{"incarnation":"opaque","version":"42","owner":"user","configurationRevision":"opaque"}}
```

Responses contain `protocolVersion`, `requestId`, `code`. Successful status and transitions add `status`:

| Field | Content |
| --- | --- |
| State | `owner`, `desiredWorkload`, `activeWorkload`, `phase`, `health`, `admission` |
| `observedAt` | UTC RFC3339 |
| `expected` | `incarnation`, `version`, `owner`, `configurationRevision` |
| `workloads` | Bounded `{id,label}` list including Idle. Catalog lowercase IDs and bounded display labels. Never selectable Unknown |
| `capabilities` | Boolean `takeControl`, `userSwitch`, `returnControl` |

Versions are canonical nonzero unsigned 64-bit decimal strings, never JavaScript Number. Mutations copy fresh successful status's complete `expected`. The transition transaction revalidates all four fields before effects. Requests never replay.

`user-switch`/`activate-workload` accept targets. Activation excludes `idle`. Operator `take-control` drains and verifies without lifecycle changes, even on failure. It transfers ownership from Supervisor to User. It preserves the current workload. `return-control` requires User ownership, stops work, then commits Supervisor Idle.

Backend and client reject unknown request and response fields. Evolve peers together. Incompatible shapes need protocol-version changes. New actions can have separate shapes. Older backends return `invalid_request`.

Status and mutations share the nonblocking controller gate: `busy` queues nothing. Error codes: `invalid_request`, `unsupported_version`, `incompatible_configuration`, `stale_state`, `wrong_owner`, `busy`, `recovery_required`, `timeout`, `unavailable`, `deferred`, `gpu_in_use`, `gpu_check_failed`, `not_permitted`, `model_check_required`. Errors omit status except deferred activation.

`model_check_required` refuses a start before any change: the stored model check result of the target does not allow its launch, or there is no result. The current workload keeps running. LLM Workload Control then offers the `Check model` action. It runs `llm-setup model-check` for that workload. A refusal in the start step, after the unload, keeps the usual transition failure.

`gpu_in_use` and `gpu_check_failed` add `gpuCheck`. See [other programs on the GPU](#other-programs-on-the-gpu). Invalid envelopes can have empty correlation IDs. Errors expose neither profile paths nor runtime output.

### Other programs on the GPU

Before each start, the supervisor lists the compute processes on the target GPU with `nvidia-smi --query-compute-apps=pid,process_name,used_memory`. The target GPU is the GPU UUID of the workload, or the profile `gpuIndex`. A trainer start runs the same check. The release checks after a stop and after a trainer exit use the same query.

The check reads `/proc/PID/cgroup` of each process. It ignores a process in the cgroup of a catalog unit or below it. So a running supervised workload never blocks a switch, and the check never stops it.

The other processes are light desktop use when each has a known memory use and their total is at most 1024 MiB. Light desktop use does not block a start. [Capacity admission](#capacity-admission) then decides if the model fits. Heavier use blocks the start, and so does a process with an unknown memory use.

| Example on the target GPU | Result |
| --- | --- |
| Four desktop programs that use 211 MiB in total | The start continues |
| One program that uses 6000 MiB | The supervisor refuses the start |
| One program with an unknown memory use | The supervisor refuses the start |

The release checks use the same rule. Light desktop use does not fail a release check. A process in a supervised cgroup always fails it.

The setup window does not use the GPU, so it can stay open during a start. GTK draws it with the `cairo` renderer. To use a different renderer, set `GSK_RENDERER` before you open setup. A renderer that uses the target GPU can block a start.

The supervisor reports external programs and asks. It never stops them as part of a start. The check cannot read a process in another PID namespace. Its user is then unknown, and the same memory rule applies to it.

A failed query, a query that runs longer than 15 seconds, output that the check cannot parse or a missing `nvidia-smi` path blocks the start too. A failed check never reads as a free GPU.

The controller runs the check before any change. `user-switch`, `activate-workload`, `llm-mode switch` and a trainer start then fail, and the current workload keeps running. The runtime runs the check again just before the start, after the unload. A failure there keeps the usual transition failure and latches the state, as a capacity failure does.

Over the operator protocol, a refusal before any change has one of these codes:

| Code | `gpuCheck` |
| --- | --- |
| `gpu_in_use` | `processes`: 1 to 32 `{pid,name,user,usedMiB,closable}` entries. `user` is empty when unknown. `usedMiB` is `null` when the driver does not report it |
| `gpu_check_failed` | `failure`: why the check did not complete, for example `the nvidia-smi process query timed out` |

`closable` is true only when the real, effective and saved user IDs of the process are the desktop account, and that account is not root. To ask such a process to exit, send:

```json
{"protocolVersion":1,"requestId":"r3","action":"close-gpu-process","target":"speech","pid":4242}
```

`close-gpu-process` has no `expected`: it changes no supervisor state. The operator lists the processes again and refuses a PID that is not `closable` with `not_permitted`. It pins the process with a pidfd and lists it again, so a reused PID never gets the signal. It sends SIGTERM, never SIGKILL, waits up to 5 seconds for the exit and checks the GPU again.

A free GPU answers `ok` with status. Then send the start again. A process that still runs, or another process, answers `gpu_in_use`. A process that ended before Close is not an error: the answer is the check again. The `llm-mode` CLI writes the processes or the failure to standard error and has no Close.

### Limit checks

Escape routes do not block a unit with limits. `llm-setup discover` reports them as warnings. See [escape route report](RESOURCE-LIMITS.md#escape-route-report).

To add limits to a unit, do these steps:

1. An adopted unit gets no limits. First convert it to a managed unit in its own preview and apply.
2. Set `limits` on the owned unit.
3. Set `hostCap` with `memoryHighMiB` and `memoryMaxMiB`.
4. Optional: set `profile.limitReserve`. See [stored reserve](RESOURCE-LIMITS.md#stored-reserve).
5. Run the preview, and read `hostCap` in the preview.
6. When `commands` is empty and the status is `absent`, `different` or `unknown`, read `problems` and fix each cause.
7. When the commands include `systemctl restart user@UID.service`, switch to Idle with `llm-mode -target idle switch`. From a user-owned state, use `llm-mode -target idle user-switch`.
8. Give the `commands` to an administrator. The commands use `sudo`.
9. Run the preview again, and confirm that the status is `present`. Then apply.

The apply runs the setup checks before it writes the unit. A failed check refuses the apply and changes nothing. See [setup of unit limits](RESOURCE-LIMITS.md#setup-of-unit-limits).

Over the operator protocol, a refusal of a unit with limits is only the `incompatible_configuration` code. The `llm-mode` CLI also writes the cause and the next steps to standard error, for example after `llm-mode -target vision switch`. Most causes name their fix, often with "or remove the limits through setup".

Setup removes limits only from a healthy, stable Idle with closed admission. So when a workload other than Idle runs, the next steps switch to Idle. A supervisor-owned state uses `llm-mode -target idle switch`. A user-owned state uses `llm-mode -target idle user-switch`. After recovery, this step applies only if a workload other than Idle runs then.

The state needs recovery when it has error health or a phase that is not stable, or when the supervisor cannot read it. Then the steps start with `llm-mode recover`. When the user owns that state, the steps use `recover-user` instead of `recover`. `switch` and `recover` need supervisor ownership, and setup does not need it.

A latched user-owned state can run a unit with limits. `recover-user` runs the limit checks of that unit, and they can refuse it. So the steps first stop that unit outside llm-mode, for example with `systemctl --user stop UNIT`. The steps do the same for an unknown workload. Then they run `llm-mode -target idle recover-user`.

The steps use the default `llm-mode` flags. If you ran the failed command with other flags, such as `-state`, give the same flags to each step.

A switch or activation fails with `incompatible_configuration` before any change when a check before the unload finds a definite mismatch. A command, read or timeout failure in these checks also changes nothing, but keeps its usual code. The slice memory check runs at start, after the unload. Failures after the unload keep their usual codes.

Status never starts or stops a workload. For a supervisor-owned, stable, healthy state with open admission, a failed health check latches the error state and closes the admission. A limit failure is such a failure. Other states get no health check from status.

Status reports a failed limit check as a failed health check. Its error does not name the limit cause. Status does not stop the running unit. The unit keeps running behind the closed admission.

The policy tick then runs the [limit stop](RESOURCE-LIMITS.md#limit-stop). A definite failure stops the unit at once, or after the drain timeout when admitted work is pending. A failure that proves nothing stops the unit after the drain and readiness timeouts. Reconcile refuses the latched state.

Run `recover` one time. For a unit with boot policy `retain`, `recover` runs the checks again. When they pass, `recover` keeps the unit. On a definite failure, `recover` stops the unit and exits nonzero with the cause. It does not latch the error state again.

For a unit with another boot policy, `recover` stops the unit, as it stops each unit that it does not keep. It then exits zero and gives no cause.

When `recover` keeps another workload, admission is open for that workload. Setup removes the limits only from Idle, so run `llm-mode -target idle switch` first. Then remove the limits through setup. See [runtime checks](RESOURCE-LIMITS.md#runtime-checks).

After a limit stop, the state is Idle or unknown, and the error state stays. A nonzero exit of the idle policy service shows the stop. Each tick exits nonzero until `recover` ends the latch.

Read the service journal for the cause and the limit outcome. Run `resolve-work` for work that the stop cut off. Fix the cause. Then run `recover`.

### Operator settings

`get-settings` needs no `expected` or runtime observation. Success returns durable `settings`, never fresh `status`:

```json
{"protocolVersion":1,"requestId":"r3","action":"get-settings"}
```

```json
{"protocolVersion":1,"requestId":"r3","code":"ok","settings":{"policy":{"timeoutMinutes":0},"settingsRevision":"opaque"}}
```

```json
{"protocolVersion":1,"requestId":"r4","action":"set-idle-policy","expected":{"incarnation":"opaque","version":"42","owner":"supervisor","configurationRevision":"opaque"},"settings":{"timeoutMinutes":60,"settingsRevision":"opaque"}}
```

`policy.timeoutMinutes`: 0 (Off) or 5–1440 minutes. `settingsRevision` is an opaque token rotated on every committed write.

`set-idle-policy` combines fresh status's complete `expected` with settings revision from fresh **get-settings**, never status. Its writer transaction revalidates both revisions plus incarnation, version and owner, rotates settings revision and restarts the idle clock. It never interrupts unstable state or transitions. Success returns only updated settings.

Enablement commits like Off, and the [policy tick](#inactivity-policy-tick) applies it. Stale settings → `stale_state`, running transition → `busy`, invalid timeout → `invalid_request`. Both actions use status lifetimes. Older peers' strict `invalid_request` means idle policy unavailable. Older peers also return `unavailable` for enablement.

### Demand activation

`activate-workload` takes fresh complete `expected`, a configured non-idle target and no settings. Writer-transaction requirements:

- `owner=supervisor`, `phase=stable`, `health=healthy`, no unfinished admitted work.
- From Idle: `admission=closed`, `active/desired=idle`.
- As a switch: another workload with `admission=open` and equal active and desired workloads. A trainer never qualifies.

```json
{"protocolVersion":1,"requestId":"r5","action":"activate-workload","expected":{"incarnation":"opaque","version":"42","owner":"supervisor","configurationRevision":"opaque"},"target":"text"}
```

```json
{"protocolVersion":1,"requestId":"r5","code":"ok","status":{"owner":"supervisor","...":"..."},"leaseFence":{"incarnation":"opaque","epoch":"7"}}
```

Success rotates and returns `leaseFence` for exactly one execution generation after readiness and admission verification. Lifetime is mutation-class. Activation preserves mutual exclusion and never interrupts or preempts active work.

A switch closes admission in the same transaction that checks for open work. Any open work defers the switch. The switch then uses the unload and release checks of a usual switch.

| Condition | Response |
| --- | --- |
| Running transition | `busy` |
| User ownership | `wrong_owner` |
| Recovery latch | `recovery_required` |
| Stale precondition | `stale_state` |
| Readable precondition, startup blocked by a trainer, the active target or unfinished work | `deferred` with observed status and committed fence. No latch |

After lost responses, fetch fresh status and retry its `expected`. Old preconditions return `stale_state`. A fresh deferred retry recovers the committed generation.

Active work waits with orchestration through busy or deferred responses. Orchestration keeps queued jobs and payloads until activation. Adapters use the fresh fence. Stale registrations fail. Only [requester ingress](#requests-and-cancellation) activates a workload for a request. There is no remote control facade.

### Inactivity policy tick

Every 60 seconds, user `llm-workload-supervisor-idle.timer` runs oneshot `llm-setup idle-policy-tick` through `llm-workload-supervisor-idle.service`. The service requires `ConditionPathExists=%h/.config/llm-workload-supervisor/operator.json`. Guided setup enables timer and reconciliation links. Remove-integration removes both.

The tick reads the persisted profile's runtime and state path and committed settings and state. Unreadable profiles fail without fallback paths. The tick waits a maximum of 10 seconds for a different supervisor command, such as a status request. If that command continues, the tick writes a line to the journal, exits zero and does nothing. The next tick tries again. When the tick has access, it runs the [limit stop](RESOURCE-LIMITS.md#limit-stop) and the [idle transition](#idle-transition).

`llm-mode -state <path> idle-policy-tick` runs the same tick, the limit stop and the idle transition included. On a latched state, it can stop a unit. Give it the `-nvidia-smi` and `-systemctl` paths of the profile.

Also give it the `-gpu-index` and `-capacity-headroom-mib` values of the profile. The release check reads them. To match `llm-setup`, give it `-drain-timeout 2m -verify-timeout 1m -action-timeout 1m -cleanup-timeout 1m`. Without `-nvidia-smi`, the release check after a stop always fails.

A limit stop error ends the tick before the idle transition. An idle transition that does not apply ends the tick with exit 0. The tick keeps no state of its own and never arms a deadline.

### Lifetimes and limits

| Operation | Limit |
| --- | --- |
| Backend status | Default 30 seconds, maximum 60 seconds |
| Backend mutation execution | Default 15 minutes, maximum 30 minutes |
| Failure cleanup | Up to two extra minutes |
| Durable finalization | Up to ten extra seconds |
| Response writing | Separate two-second timeout and 64 KiB size cap |
| Client status and settings | Recommended timeout: 75 seconds |
| Client mutations | Recommended timeout: 33 minutes |

Measure the observation age from monotonic dispatch. Before admission, detach the process session and ignore SIGHUP and SIGPIPE. Detachment failure returns `unavailable`. Context is independent of stdin and stdout. Execution and finalization precede response writing. Closed readers or disabled clients cannot cancel admitted transitions, and failed output never triggers retries.

Lost response means uncertain outcome: fetch fresh status before deciding. SIGKILL, shutdown and logout policies can interrupt and need explicit recovery. Subprocess tests cover detachment, SIGHUP and closed pipes, not real Shell restart and logout.

<a id="gnome-shell-extension-client"></a>

### Client for the GNOME Shell extension

`clients/gnome/llm-workload-supervisor@local` ships native Shell 50 SystemIndicator and QuickMenuToggle controls. Each bounded JSON request invokes only `/usr/bin/llm-operator`. No proxy, gateway, Job Broker, listener or persistent UI service. OS-account authority applies. Confirmation proves intent, not human presence.

| UI or state | Contract |
| --- | --- |
| Toggle | Committed OFF=Supervisor, ON=User. Never optimistic |
| Take Control | Confirms preservation of verified current workload |
| Stop and Return | Confirms stopping work and Supervisor Idle |
| User selection | Immediate. Active workload is a no-op. Menus use configured labels |
| GPU in use | A refused start shows the target, then each process with name, PID, user and GPU memory, and **Retry**. A failed check shows its failure, never a free GPU |
| Model check needed | A start that the model check refuses shows the target and the `Check model` action. The check shows the file that it reads and the `Stop check` action. After a check that allows the launch, **Retry** starts the workload. A result that blocks the launch has no Retry: **Manage workloads** shows its details. The lock screen does not offer the `Check model` action |
| Close it | Only for a `closable` process. Confirms, then requests SIGTERM and shows the check again |
| Auto-idle after inactivity | One global [idle policy](#operator-settings), not a setting per workload. Off by default. Switching it on sets 60 minutes |
| Idle timeout | Shows only with the policy on. Offers 15, 30, 60, 120 or 240 minutes. No free-text entry |
| Idle policy reads | Opening the menu or **Refresh** reads status, then `get-settings`. A write sends fresh `expected` and `settingsRevision` |
| Idle policy errors | A refused write shows its error. The next status reads the settings again, then you can retry. An operator without settings disables the control |
| Details | Owner, requested and active workloads, phase, health, admission, freshness |
| Pending, stale, error or recovery | Disable mutations. No extension recovery control |
| Calls | One outstanding. Status backs off 5–60 seconds, never overlaps mutation |
| Freshness | Expires 30 seconds after monotonic dispatch |
| Version checks | Decimal strings. Reject retired enable generations, stale decisions, lower same-incarnation versions |
| Disconnect or deadline | Fresh status required. Uncertain outcome, never mutation replay |
| Disable | Cancel reads and remove UI resources without killing backend |

Client deadlines exceed maximum backend operation, cleanup, finalization and input and output budgets. Backend preservation of admitted operations across Shell restart is independent.

Run `npm test --prefix clients/gnome` for contract, model and mock lifecycle tests. `gjs -m clients/gnome/tests/transport.gjs.js` needs GJS and tests bounded streams. Neither qualifies Shell. In a real GNOME 50 session, check:

- Keyboard and visual access to the toggle, menu and Details.
- Cancel and confirm both ownership dialogs.
- Third-workload selection, active no-op and repeated pending clicks.
- Auto-idle on, a different timeout and off. Check each policy with `llm-mode show-settings`.
- A start refused by another program on the GPU: **Close it** for a process of the desktop account, no Close for other accounts, and **Retry**.
- A start refused by its model check: the `Check model` action, its progress and the `Stop check` action. After a check that allows the launch, **Retry**.
- Stale and faulted observations.
- Disable/re-enable and Shell restart during admitted work.

Confirm backend survival and later fresh status. Packaging neither enables the extension nor qualifies distributions.

The project has no browser automation, dashboard or browser client. No transport grants browser callers local-operator authority.

## Optional requester ingress

Opt-in requester authentication authorizes exact workflows before demand and activation. A request wakes its workload and waits for it. Packaged enablement requires deployment proof against direct runtime bypass. Credentials and loopback alone prove no isolation.

### Configuration

Add `-requester-policy-file /absolute/private/requesters.json` to the existing proxy adapter invocation. Keep separate execution and completion credentials. Use the account's accepted operator state path. No new daemon, timer or remote listener.

The once-loaded policy uses credential-file private ownership, permission and no-symlink checks, maximum 1 MiB. Restart after changes.

```json
{
  "requesters": [{
    "id": "automation",
    "credential": "<64 lowercase hex characters from 32 random bytes>",
    "workflows": [{
      "id": "approved-job",
      "method": "POST",
      "path": "/prompt",
      "bodySHA256": "<64 lowercase hex characters: SHA-256 of the exact request body>"
    }]
  }]
}
```

Workflows name configured execution routes on the proxy workload. Requester credentials differ from each other and both adapter credentials. IDs: 1–64 ASCII letters, digits, dots, underscores and hyphens. Limits: 128 requesters, 128 workflows each, 16 MiB bodies.

Authorization covers immutable exact bytes. Changed inputs or whitespace need approved digests, not just workflow names. Requester mode excludes read-only and passthrough routes. Shared execution credentials cannot bypass policy. Only completion credentials reach terminal endpoints.

Requesters never receive completion tokens. Runtimes receive neither requester credentials nor workflow headers.

### Requests and cancellation

Send approved bodies to execution routes with:

- `X-Workload-Requester-Credential`: requester credential.
- `X-Workload-Workflow`: approved workflow ID.
- `X-Request-ID`: unique demand ID, or configured request-ID header.

Gateway supplies current fence. Before demand, reject unauthorized or mismatched bodies, duplicate identity headers, queries, encoded bodies and trailers. Store no bodies or credentials. Durable evidence contains requester and workflow IDs and body digest.

A request is a wake signal for the proxy workload. The proxy queues the demand first. Then it asks the [typed operator](#demand-activation) to start the workload from Idle or to switch to it. The proxy reads the state again each second. It waits until the workload is stable with open admission. Then it reserves the demand and admits it with the current fence.

The supervisor defers a switch until the admitted work of the current workload finishes. The proxy then waits and tries again, thus a switch never interrupts work. A switch never stops a trainer. A request during a running transition, for example an idle stop, waits for its end. Concurrent requests start one activation. The other requests see the running transition and wait.

`-demand-wait-timeout` limits the wait. The default is 5 minutes, which covers a cold load of a large model. A timeout or a closed client connection returns HTTP 409 `demand_timeout` and cancels the demand, so it does not block the idle policy. Callers keep payloads and retry with a new request ID. No replay worker.

A refused activation returns HTTP 409 `demand_rejected` immediately. Examples are `gpu_in_use`, `wrong_owner`, `recovery_required` and `incompatible_configuration`. User ownership or a health change during the wait also returns `demand_rejected`. The proxy cancels the demand.

Only requester ingress wakes a workload. Standard execution with caller fence headers never activates a workload. Each waiting request holds one `-max-inflight` slot.

Cancel queued demand with **DELETE to the same execution path**, same credential, workflow and request ID and approved body. Success 204. Cancellation does not stop reserved or admitted work. Cancel deferred requests before deleting credentials or workflow policy.

Reserved or admitted duplicates return `demand_conflict`, never replay. Crash, disconnect or ambiguous dispatch remains unresolved. Operator recovery must quiesce proxies, prove stopped runtimes and rotate fences. No timer expires unfinished demand. Restore atomically retires reservations and claims with the old lease.

The proxy cancels the demand of each request that it rejects before dispatch. A retry needs a new request ID.

Completed-work retention also removes old canceled or terminal demand. Maximum queued+reserved=4096. Retained=65536. Capacity rejects new work.

### Durable evidence

SQLite transactions cover queue, reservation and registration. Admission consumes claims atomically with native or ComfyUI registration. Queued or reserved demand blocks the idle transition in the same transaction. Admitted work needs trusted terminal evidence or verified recovery. Native streaming and ComfyUI reconciliation contracts remain.

The idle check sees only work that the supervisor admits. A job that bypasses the proxy is not activity, and the idle transition can stop its workload.

## Demand activation and inactivity idle plan

[#144](https://github.com/mickey-kras/llm-workload-supervisor/issues/144) implements durable policy and settings, demand activation, a 60-second timer and the idle transition. Policy defaults Off.

### Placement

One backend loop beside the transition controller uses durable evidence and existing typed operations. The loop never runs in clients or GNOME Shell. It adds no lifecycle engine, authority or runtime-specific logic. Disabling the UI or locking the session does not affect behavior.

### Before enablement

Send all GPU work through the supervisor proxy, because the idle check cannot see other work. Production isolation for requester ingress remains unqualified.

<a id="activation-ingress"></a>

### Activation

Use [typed activation](#demand-activation) for preconditions, readiness checks, fences and deferred work.

### Idle transition

With the policy on, the [policy tick](#inactivity-policy-tick) stops the active workload to Idle after the timeout. The deadline is the last activity plus the timeout. The stop uses the same release checks as a switch to Idle. The journal names the transition `inactivity-policy`.

The tick acts only on a healthy, stable, supervisor-owned workload with open admission. It never stops a trainer. One writer transaction checks these conditions again and starts the stop. In that transaction, these conditions also stop the transition:

- A running transition.
- Admitted work that did not finish.
- Queued or reserved demand.
- A deadline that did not elapse.

When an admission or demand commits first, the tick cancels the stop and exits 0. A request after the start meets closed admission. Activation starts the workload again.

### Idle inputs

The idle transition reads only the durable state database. Unresolved admissions count as open work and block Idle. Use `ResolveUnfinishedWork` only for verified operator recovery, never policy cleanup. Timer source: `packaging/llm-workload-supervisor-idle.timer`.

<a id="ownership-transfer-while-pending-idle-is-armed"></a>

### Ownership transfer with an armed idle deadline

User ownership exits policy, and the tick never idles User work. A return to the supervisor commits a non-idle workload, which records activity. The deadline starts again from that commit.

### Activity definition

Activity: admissions and verified terminal completion. Exclude UI and health polling, keyboard and session input, GPU use and VRAM. Loaded-but-unused means inactive. A disconnect without terminal evidence means unresolved work.

### Settings

The [settings protocol](#operator-settings) persists timeout minutes or Off with revision checks. The stored default is Off. The desktop switch selects 60 minutes when you turn the policy on. Restart derives deadlines from durable last activity, never process-local timers.

<a id="status-surface-work-item"></a>

### Status interface

`control.State` holds policy and deadline read fields. The tick never arms the deadline field, so it stays empty. `get-settings` returns committed settings, ordinary `status` does not. Desktop presentation remains follow-up. No savings estimate or live countdown.

### Boundaries

Never reclaim User ownership or automatically recover latches. Latches block policy. No firmware, clock, power-limit or suspend changes. Host identities, routes, measurements and installations remain private deployment configuration.

### Acceptance

Test exact-timeout requests, cold and busy activation, mixed workloads, streaming and async completion, and long jobs.

Also test disconnects, ambiguous completion, adapter outages, restarts past the deadline, ownership transfers, rejected requests and latches.

Record the host loaded-unused and idle power and activation latency privately before savings claims or enabled defaults.
