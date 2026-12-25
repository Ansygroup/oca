# Find where a photo was taken

The agent gets one street photo with no location data and has to work out where it was taken, down to the street corner.

https://github.com/user-attachments/assets/8cd154a8-71b7-4f92-9f50-07876b8655f0

## What it shows

- Reading small details in an image: street signs, a building number on an awning, a billboard, the direction of the light.
- Turning those clues into a search, then checking candidates in Google Maps Street View until the view lines up with the photo.
- Rejecting a wrong first guess. In our run the agent tried the next intersection, saw it did not match, and went back to the signs.

## Files

| File | Purpose |
| --- | --- |
| [`prompt.txt`](prompt.txt) | The request, exactly as we gave it |
| [`inputs/my_image.png`](inputs/my_image.png) | The photo. It was taken on a phone and has no embedded location or camera data. |
| [`setup.sh`](setup.sh) | Copies the photo to the VM's Desktop and removes any earlier answer |

## Run it

Do the one-time steps in [Before you start](../README.md#before-you-start). Then, from the repository root:

```bash
cd examples/demos/photo-geolocation
./setup.sh <vm-name>
noca task start demo --task-id photo-1 --approve-tools --query "$(cat prompt.txt)"
```

Expect about 30 minutes. The run does not tell you when it finishes or pauses, so [follow it and answer anything it is waiting for](../README.md#follow-the-run).

The VM needs internet access for Google Maps.

## What you should see

The agent opens the photo, zooms in on the signs, searches Google Maps, compares Street View against the photo and writes one line to `position.txt` on the VM's Desktop. Read it with:

```bash
multipass exec <vm-name> -- cat /home/ubuntu/Desktop/position.txt
```

The photo was taken on East Green Street just west of South Third Street in Champaign, Illinois, looking east. Our run answered `40.1102606,-88.2358751`, the position of the matching Street View image, after about 30 minutes. An answer within a block of that is a good result.

## Limits

- The result depends on Google Maps. If Street View imagery for this block changes, or Google shows a consent page or blocks automated use, the run can go differently or stall.
- Street View needs WebGL. On a VM without a GPU it renders slowly, and in some browsers not at all.
- This photo has readable street signs. Photos without text or landmarks are much harder, and the agent can settle on a confident wrong answer.
- The agent confirms the match itself; nothing checks the coordinates. Compare them with the location above.
