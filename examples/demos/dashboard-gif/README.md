# Record a GIF walkthrough of a dashboard

A small analytics dashboard is running on the VM. The agent has to find and install a screen recorder, record itself clicking through all seven pages in a full-screen browser, and export a GIF under 1 MiB.

## What it shows

- Setting up its own tools: choosing, installing and configuring a recorder the VM does not have.
- Coordinating two things at once, the recording and the clicks through the site.
- Meeting exact output rules: full-screen 1920x1080 with nothing else in frame, at least 5 seconds, under 1 MiB without shrinking the picture.

Our recorded run took about 80 model requests. In a test through the CLI steps below, with Claude Opus 5.5 on both routes, the agent had a valid `promo.gif` (1920x1080, 17.5 seconds, 778 KB) after about 25 minutes, then stalled on a terminal command during its final checks and we stopped it at 37 minutes.

## Files

| File | Purpose |
| --- | --- |
| [`prompt.txt`](prompt.txt) | The request. It is the one we used, with "Chrome" changed to "the browser". |
| [`fetch-inputs.sh`](fetch-inputs.sh) | Downloads the sample dashboard (12 KB) into `inputs/` |
| [`setup.sh`](setup.sh) | Serves the dashboard inside the VM at `http://localhost:4000` |

The dashboard belongs to the OSWorld-V2 benchmark (task 045) and is not part of this repository. `fetch-inputs.sh` downloads it from the gated Hugging Face dataset [`xlangai/osworld_v2_assets_gated`](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated) under that dataset's terms.

## Before you run

1. Do the one-time steps in [Before you start](../README.md#before-you-start).
2. Get access to the input files. Request access on the [dataset page](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated), then install the Hugging Face CLI and log in:

   ```bash
   pip install -U huggingface_hub
   hf auth login
   ```

## Run it

From the repository root:

```bash
cd examples/demos/dashboard-gif
./fetch-inputs.sh
./setup.sh <vm-name>
noca task start demo --task-id gif-1 --approve-tools --query "$(cat prompt.txt)"
```

Expect 25 to 40 minutes. The run does not tell you when it finishes or pauses, so [follow it and answer anything it is waiting for](../README.md#follow-the-run).

The VM needs internet access so the agent can install a recorder.

## What you should see

The agent installs a recorder, puts the browser in full screen, records while visiting Dashboard, Analytics, Audiences, Reports, Active, Scheduled and Preferences, then shrinks the file and saves `promo.gif` on the Desktop. Copy it to your machine and play it:

```bash
multipass transfer <vm-name>:/home/ubuntu/Desktop/promo.gif .
```

A good result shows all seven pages, only the web page (no taskbar or other windows), at 1920x1080 and under 1 MiB.

## Limits

- The agent installs software with `sudo` on the VM. Use a VM you are happy to throw away.
- Which recorder it picks, and whether that recorder works on the VM's desktop, varies. A failed install can cost a lot of steps.
- Getting under 1 MiB at full resolution usually means fewer colours and frames, so the GIF can look rough.
- A run can stall after the GIF is already saved, as our test did. Check the Desktop for `promo.gif` before assuming nothing was produced, and end the run with `noca task stop`.
- The agent's own check is the only verification. Play the GIF yourself.
