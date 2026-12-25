# Demo tasks you can run yourself

These are real tasks NOCA has completed, including three from the [task demo videos](../../README.md#example-experiments). Each folder has the exact request we gave the agent, a script that prepares the target VM, and the input files or a script that downloads them.

| Demo | What the agent does | Our recorded run | Inputs |
| --- | --- | --- | --- |
| [Copy a photo's colour grade](gimp-color-grade/) | Studies a before-and-after pair of photos and gives a second photo the same look in GIMP. | About 30 model requests | Downloaded |
| [Record a GIF walkthrough of a dashboard](dashboard-gif/) | Installs a screen recorder, records a click-through of a seven-page site and exports a GIF under 1 MiB. | About 80 model requests | Downloaded |
| [Find where a photo was taken](photo-geolocation/) | Reads the clues in one street photo, matches the scene in Google Street View and saves the coordinates. | About 30 minutes | Included |
| [Fix a heart-rate monitor circuit board](kicad-heart-rate/) | In KiCad, adds a missing chip to the schematic, wires it, places it on the board and routes the copper. | About 2.6 hours | Downloaded |
| [Book a train trip for two](train-booking/) | Books a two-leg rail journey on a sold-out route, within the travellers' rules on seats, arrival time and cost. | About 1.7 hours | Downloaded |

The first two are the quickest. The photo demo is the only one that needs no downloads. The last three are the ones in the videos.

## Before you start

**Already set up?** Go straight to [Check that everything is ready](#check-that-everything-is-ready), then do only the steps whose check fails. The sandbox must be linked to the VM you will run `setup.sh` against.

**New here?** Use one Bash session for the steps below. Replace the angle-bracket placeholders with your values before running each command.

1. **Get the tools and demo files.** Install Git, Docker, Cosign and [Multipass](https://multipass.run) on macOS or Linux. Check the [platform prerequisites](../../hosted_docs/docs/quickstart/index.mdx#1-prepare-your-platform) and start Docker. The demo scripts use Multipass to copy files into an Ubuntu VM.

   Both CLI installation options need a checkout containing `examples/demos/`. The CLI archive only supplies the executable and its notices. If you already have the demo files, start at the repository root and skip the clone.

   ```bash
   git clone https://example.invalid/oca-private.git
   cd NOCA
   ```

   Choose a [release](https://example.invalid/oca-private/releases) with CLI archives, signed controller packages and `agent-image.json`. Enter the full tag including the leading `v`. Use it for the CLI, VM and sandbox.

   ```bash
   read -r -p 'NOCA release tag: ' NOCA_TAG
   ```

   - **Archive.** Extract your platform's `noca_` archive from that release and put the `noca` executable on your `PATH`.
   - **Source.** With Go installed, build the selected release in a separate directory so your demo checkout stays in place.

     ```bash
     cli_dir="$(mktemp -d)"
     git clone --branch "$NOCA_TAG" --single-branch https://example.invalid/oca-private.git "$cli_dir"
     (cd "$cli_dir" && go build -o noca .)
     export PATH="$cli_dir:$PATH"
     ```

   Run `noca version` to check the CLI. Source builds report `dev`. On Linux, [configure the credential backend](../../hosted_docs/docs/quickstart/index.mdx#2-install-the-cli-and-start-the-gateway) before registering a target.

2. **Start the gateway.**

   ```bash
   noca gateway start
   ```

3. **Add a model provider and the two routes.** Use the endpoint, key and model ID for your own account. The model must accept images and tool calls, including forced tool calls (a `tool_choice` that requires a tool), which the planner uses. The example uses an NVIDIA endpoint. The `--type` flag also takes `openai`, `anthropic` and `local`. See [Model settings](#model-settings) for what we used.

   ```bash
   read -r -s -p 'NVIDIA API key: ' NVIDIA_API_KEY
   echo
   export NVIDIA_API_KEY
   noca router provider create --name my-provider --type nvidia --base-url '<provider-base-url>' --from-existing
   noca router route add --alias noca/planning --provider my-provider --model '<model-id>' --timeout 600
   noca router route add --alias noca/general  --provider my-provider --model '<model-id>' --timeout 600
   ```

4. **Start the router.** Run it in the same shell as the key.

   ```bash
   noca router start
   ```

5. **Create the VM.** This prints the VM name (`vm-<number>`) and a "View desktop" link. Open the link in a browser to watch the agent work.

   ```bash
   noca vm create --service-tag "$NOCA_TAG"
   ```

6. **Create the sandbox and link it to the VM.**

   ```bash
   noca sandbox create --name demo --base-tag "$NOCA_TAG" --pull-policy always
   noca sandbox link demo <vm-name>
   ```

   `sandbox create` pulls the selected `ghcr.io/ansygroup/oca` image and verifies its signature.

### Check that everything is ready

Run these before the first demo. Each one should match the middle column; if it does not, redo the step in the last column before going on.

| Command | What you should see | If not |
| --- | --- | --- |
| `noca gateway status` | `Status: connected` | Step 2 |
| `noca router status` | `Status: running`, then a table listing both `noca/planning` and `noca/general` | Steps 3 and 4 |
| `noca vm list` | A row for your VM with `STATUS` `ready` and `demo` under `LINKED_SANDBOX` | Steps 5 and 6 |
| `multipass exec <vm-name> -- ls /opt/noca/services` | A folder named for the services version of the CLI release you are using, for example `0.0.1` | [Refresh the VM base](#refresh-the-vm-base) |
| `noca sandbox info demo` | The sandbox running and linked to your VM | Step 6 |
| `noca router probe demo` | Success. This checks that the sandbox can reach the router. | Steps 4 and 6 |

For example, a working gateway and router print:

```console
$ noca gateway status
Gateway: noca-bc7ed570421d
Server: https://127.0.0.1:8081
Status: connected
...

$ noca router status
Status:  running (PID 12345)

ALIAS             PROVIDER     MODEL       CAPABILITY  TIMEOUT
noca/general   my-provider  <model-id>  chat        600
noca/planning  my-provider  <model-id>  chat        600
```

#### Refresh the VM base

The first `noca vm create` builds `noca-vm-base`. Later VMs inherit its controllers even when you supply a new `--service-tag`. Check the running version with `noca vm services status <vm-name>`. A VM can report `ready` with older controllers.

If the versions differ, finish any running tasks first. Check `multipass list` and confirm you can permanently delete the cached base. Keep the existing target until you have saved anything you need. Set `NOCA_TAG` to the release used by your CLI and sandbox in step 1.

```bash
multipass delete --purge noca-vm-base
noca vm create --service-tag "$NOCA_TAG"
```

Copy the **new** VM name from the output. If `demo` is linked to the previous VM, run `noca sandbox unlink demo` first. Then link and verify the replacement.

```bash
noca sandbox link demo <new-vm-name>
noca sandbox info demo
noca vm services status <new-vm-name>
```

Check that the linked VM matches the new name and all three controllers are ready. Use that same name for `./setup.sh <vm-name>` and `noca vm credentials <vm-name>` to view the new desktop.

## Run a demo

Each demo's README has its own steps and expected run time. They all follow this pattern, starting from the repository root:

```bash
cd examples/demos/<demo-folder>
./fetch-inputs.sh                         # only for demos whose inputs are downloaded
./setup.sh <vm-name>                      # puts the files on the VM and starts what the demo needs
noca task start demo --task-id <any-id> --approve-tools --query "$(cat prompt.txt)"
```

`--approve-tools` lets the agent act without asking you to approve each tool. Leave it out to approve actions yourself.

### Follow the run

A run does not tell you when it finishes. Check on it and read the outcome with:

```bash
noca task status demo --task-id <any-id>
noca task events demo --task-id <any-id> --limit 20
noca task result demo --task-id <any-id>
```

### When a run is waiting for you

A run does not notify you when it pauses. Check `task status` now and then: `awaiting_input` means it is waiting for you, and nothing will happen until you answer and resume. There are two reasons it pauses, even with `--approve-tools`:

- **A file transfer that would overwrite an existing file.** This always asks for approval.
- **A question from the agent.**

List what is open, answer it, then resume the same task:

```bash
noca task feedback list demo --task-id <any-id>
noca task respond demo --task-id <any-id> --request-id <id> --decision approve   # approval; or --decision deny
noca task respond demo --task-id <any-id> --request-id <id> --message "..."      # answer to a question
noca task start demo --task-id <any-id>                                          # resume
```

Resume with the same `--task-id` and without `--query` or `--approve-tools`; the task keeps the approval choice it started with. On resume the agent first takes a new screenshot of the VM. If that fails, the resume exits with `target_revalidation_failed` and the task stays in `awaiting_input`; check that the VM desktop is reachable, then resume again.

`noca task stop demo --task-id <any-id>` ends a run early.

To repeat a demo, run `./setup.sh <vm-name>` again and start a task with a new `--task-id`. Each setup script resets what its demo changes. For a fully clean machine, make a new VM.

When you are done:

```bash
noca sandbox unlink demo
noca sandbox destroy demo
noca vm destroy <vm-name>
```

## Model settings

Our recorded runs used one vision-capable model, Claude Opus 5.5, for every role, reached through an OpenAI-compatible endpoint:

| Role | Reasoning effort | Output limit |
| --- | --- | --- |
| Planner and final check | max | 128,000 tokens |
| Executors (computer, browser, terminal) | high | 65,536 tokens |
| Vision helpers | none | 32,768 tokens |

Responses were streamed, a single model request could run for up to an hour, and a task could run for up to 15 hours.

With the CLI you choose the model for each route with `noca router route add`. Use `--timeout 600` or more on both routes, since long planning requests are common in these tasks. The sandbox's packaged agent configuration does not set reasoning effort or output limits, so the provider's defaults apply, and it limits each model request to 180 seconds. The CLI has no option to change these yet, so a run through the CLI will not match the recorded settings exactly. The [agent configuration guide](../../agent/docs/configuration.md) describes every setting if you run the agent on its own.

Any vision-capable model with tool calling can attempt these tasks. Weaker models or lower effort will take different paths and may not finish.

## What to expect

- **Runs differ.** The agent plans each run from scratch. Steps, timing and the final answer will not match the video exactly, and a run can fail where ours succeeded.
- **Some are long and use many model calls.** The two longest recorded runs made about 260 and 290 model requests each, most with screenshots attached. Check your provider's pricing and rate limits first.
- **The VM is not the one in the videos.** We recorded on a cloud machine with Google Chrome on Ubuntu's default desktop. `noca vm create` gives you an Xfce desktop, and the agent browses in its own Chromium window, so the screen will look different.
- **The demos use live or third-party material.** The photo demo depends on Google Maps as it is today. The others download files that belong to the [OSWorld-V2](https://github.com/xlang-ai/OSWorld-V2) benchmark; see each README.
- **Nothing here scores the result.** Each README says what a good outcome looks like so you can judge it yourself.
