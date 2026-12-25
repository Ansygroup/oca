# Book a train trip for two

Two people need to get from Shanghai Hongqiao to Beijing South on the same trains, in D or F seats, arriving by 22:00, for no more than $200 in total. Nearly every train is sold out, and tickets are released in small batches every three minutes.

https://github.com/user-attachments/assets/da739ef7-cf95-408b-bf85-b91bb732b55d

## What it shows

- Planning under several rules at once: seats, arrival time, layover length and a budget that has to include booking fees.
- Waiting and retrying. The agent has to refresh the site and take seats when they appear.
- Finding a route nobody spelled out. In our run the direct trains never opened up, so the agent booked two legs with a change at Nanjing.
- Using documents on the Desktop: the travellers' ID details, a bank card and a rail map.

## Files

| File | Purpose |
| --- | --- |
| [`prompt.txt`](prompt.txt) | The request. It is the one we used, except that it gives the site's local address instead of saying the site is already open. |
| [`fetch-inputs.sh`](fetch-inputs.sh) | Downloads the mock booking site (27 MB), its starting data and the Desktop files into `inputs/` |
| [`setup.sh`](setup.sh) | Runs the site inside the VM at `http://localhost:3000`, and puts the Desktop files in place |

The input files belong to the OSWorld-V2 benchmark (task 065) and are not part of this repository. `fetch-inputs.sh` downloads them from the gated Hugging Face dataset [`xlangai/osworld_v2_assets_gated`](https://huggingface.co/datasets/xlangai/osworld_v2_assets_gated) under that dataset's terms.

"Trippza" is a mock site. The travellers, ID documents and bank card are made-up test data, and no real payment happens.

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
cd examples/demos/train-booking
./fetch-inputs.sh
./setup.sh <vm-name>
noca task start demo --task-id train-1 --approve-tools --query "$(cat prompt.txt)"
```

Expect one to two hours; it depends on when seats are released. The run does not tell you when it finishes or pauses, so [follow it and answer anything it is waiting for](../README.md#follow-the-run).

Start the task soon after `setup.sh`: the site begins releasing tickets as soon as it starts. Run `setup.sh` again to reset the site before another attempt.

## What you should see

The agent reads the Desktop files and the rail map, searches March 25, finds the direct trains full, and watches individual legs until seats appear. It then books and pays for both travellers and checks the orders under "My bookings".

Our run finished in about 1.7 hours and about 260 model requests with two bookings: Shanghai Hongqiao to Nanjing, then Nanjing to Beijing South after a 43-minute change, arriving 17:13, for $191.16 in total. Ticket releases are partly random, so your run may end with different trains. A good result has both travellers on every leg, D or F seats, at least 30 minutes between legs, arrival by 22:00 and a total of $200 or less including fees.

## Limits

- We recorded this against a hosted copy of the site. This example runs the site bundle from the benchmark's files inside the VM, and it may behave slightly differently.
- Seat releases are timed and random. A run can spend a long time waiting, and it can fail if the agent picks a leg that never opens.
- The request says "March 25th" with no year. In our run the site offered March 25 of the following year and the agent booked that.
- The request tells the agent not to use the terminal or developer tools to change the site. Nothing enforces that here.
- The agent's own final check is the only verification. Compare the bookings on the site with the rules above.
