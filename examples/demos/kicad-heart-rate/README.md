# Fix a heart-rate monitor circuit board

A KiCad project for a heart-rate monitor has lost its main chip, the AD8232 analog front end. The agent has to put it back: add the part to the schematic, wire it to the existing nets, place it on the board, route the copper and archive the finished project.

https://github.com/user-attachments/assets/2b87ab4d-2849-4391-a2aa-ca0aa6e4cf0b

## What it shows

- Working in a professional desktop application with dense, precise controls.
- Following a written engineering brief with 20 pin-to-net assignments.
- Keeping two views consistent: the schematic and the circuit board.
- Mixing the application's windows with terminal checks of the saved files. In our run the agent used both.

## Files

| File | Purpose |
| --- | --- |
| [`prompt.txt`](prompt.txt) | The request. It is the one we used, with the Desktop path changed from `/home/user` to `/home/ubuntu`. |
| [`fetch-inputs.sh`](fetch-inputs.sh) | Downloads the KiCad project (2.4 MB) and the design brief into `inputs/` |
| [`setup.sh`](setup.sh) | Installs KiCad 10, puts the project and brief on the VM's Desktop and opens the project |

The input files belong to the OSWorld-V2 benchmark (task 107) and are not part of this repository. `fetch-inputs.sh` downloads them from the gated Hugging Face dataset [`xlangai/osworld_v2_assets_gated`](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated) under that dataset's terms.

## Before you run

1. Do the one-time steps in [Before you start](../README.md#before-you-start).
2. Get access to the input files. Request access on the [dataset page](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated), then install the Hugging Face CLI and log in:

   ```bash
   pip install -U huggingface_hub
   hf auth login
   ```

## Run it

**Save your work first.** Setup closes KiCad and removes `~/Desktop/heart_rate_project` and `~/Desktop/heart_rate_project_completed.zip` on the VM before restoring the seed project. Copy your work elsewhere or use a fresh VM.

From the repository root:

```bash
cd examples/demos/kicad-heart-rate
./fetch-inputs.sh
./setup.sh <vm-name>
noca task start demo --task-id kicad-1 --approve-tools --query "$(cat prompt.txt)"
```

Expect two to three hours. The run does not tell you when it finishes or pauses, so [follow it and answer anything it is waiting for](../README.md#follow-the-run).

Setup checks `kicad-cli version` and installs KiCad 10 from the project's package archive if needed. This can be a large download. If version 10 is still unavailable, setup stops before resetting the project.

## What you should see

The agent reads the brief, opens the "AD8232" sheet, adds U2 and wires its pins, updates the board from the schematic, places U2 in the empty area of the board and routes its connections. It finishes by saving and by creating `heart_rate_project_completed.zip` on the Desktop with KiCad's Archive Project command.

To look at the result, open the project on the VM's desktop: U2 should be present on the AD8232 sheet and on the board, with tracks to the surrounding parts. Our run took about 2.6 hours and about 290 model requests.

## Limits

- This is a long run. It needs a model that handles small on-screen targets well.
- In our run the agent asked one question part-way through and was told to continue on its own judgement. If yours asks, answer it as described in [When a run is waiting for you](../README.md#when-a-run-is-waiting-for-you).
- The recorded run used KiCad 10 on an x86-64 machine. On an Apple silicon Mac the VM is ARM: we checked that `setup.sh` installs KiCad 10 and opens the project there, but have not done a full agent run on it.
- On a new VM, KiCad starts with its first-run setup dialog. The agent has to click through it before it reaches the project.
- The agent's own final check is the only verification. It can report success with design-rule problems still on the board, so inspect the board yourself before trusting it.
