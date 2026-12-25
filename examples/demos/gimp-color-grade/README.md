# Copy a photo's colour grade

The agent is shown one photo before and after editing, and has to give a second photo the same look.

## What it shows

- Judging a visual style from an example instead of from written instructions.
- Working out which adjustments produce it (in our run: contrast, saturation and colour balance) and applying them in GIMP.
- Checking its own result by eye against the example and adjusting.

This is the quickest demo here. Our recorded run finished in about 30 model requests. A test run through the CLI steps below, with Claude Opus 5.5 on both routes, finished in about 4 minutes and 15 model requests.

## Files

| File | Purpose |
| --- | --- |
| [`prompt.txt`](prompt.txt) | The request, exactly as we gave it |
| [`fetch-inputs.sh`](fetch-inputs.sh) | Downloads the three photos (13 MB) into `inputs/` |
| [`setup.sh`](setup.sh) | Installs GIMP and Darktable, puts the photos in `~/Pictures` and opens the photo to edit in GIMP |

The photos belong to the OSWorld-V2 benchmark (task 061) and are not part of this repository. `fetch-inputs.sh` downloads them from the gated Hugging Face dataset [`xlangai/osworld_v2_assets_gated`](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated) under that dataset's terms.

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
cd examples/demos/gimp-color-grade
./fetch-inputs.sh
./setup.sh <vm-name>
noca task start demo --task-id gimp-1 --approve-tools --query "$(cat prompt.txt)"
```

Expect about 5 minutes. The run does not tell you when it finishes or pauses, so [follow it and answer anything it is waiting for](../README.md#follow-the-run).

## What you should see

The agent compares the example pair, edits `IMG_7318_original.jpg` and saves `IMG_7318_edited.jpg` in `~/Pictures`. Copy the result to your machine and look at it next to the example:

```bash
multipass transfer <vm-name>:/home/ubuntu/Pictures/IMG_7318_edited.jpg .
multipass transfer <vm-name>:/home/ubuntu/Pictures/IMG_7328_edited.jpg .
```

A good result has the same overall mood as `IMG_7328_edited.jpg`: similar warmth, contrast and saturation, on the other photo's content.

## Limits

- "The same style" is a judgement call. Two good runs can produce visibly different edits.
- The agent may do the edit from the terminal instead of clicking through GIMP's menus. In our CLI test run it measured the example pair and applied the same change with a Python script, without touching GIMP. The request allows that.
- GIMP opens with a dialog asking whether to convert the photo's colour profile. The agent has to deal with it first.
- The agent's own comparison is the only check. Look at the result yourself.
