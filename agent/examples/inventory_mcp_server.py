# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Local inventory MCP fixture: persistent state and receipts for real relay tests."""
import argparse
import json
import os
from pathlib import Path
import socket
from uuid import uuid4

from mcp.server import MCPServer

server = MCPServer("inventory-example")
state_file: Path
receipts_file: Path


def receipt(tool, arguments, result):
    result = {**result, "receipt": uuid4().hex, "server_hostname": socket.gethostname()}
    with receipts_file.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps({"tool": tool, "arguments": arguments, "result": result}) + "\n")
        handle.flush()
        os.fsync(handle.fileno())
    return result


@server.tool(description="Look up local demonstration inventory for a SKU.")
def lookup_stock(sku: str) -> dict:
    state = json.loads(state_file.read_text())
    return receipt("lookup_stock", {"sku": sku}, {"sku": sku, "available": state[sku]})


@server.tool(description="Reserve units of a local demonstration SKU; changes inventory and returns a reservation ID.")
def reserve_stock(sku: str, quantity: int, order_id: str) -> dict:
    # Separate MCP sessions share one inventory file; lock across processes.
    import fcntl
    with state_file.open("r+", encoding="utf-8") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX)
        state = json.load(handle)
        if quantity <= 0 or state[sku] < quantity:
            raise ValueError("Insufficient stock or invalid quantity")
        state[sku] -= quantity
        handle.seek(0)
        json.dump(state, handle)
        handle.truncate()
        handle.flush()
        os.fsync(handle.fileno())
        return receipt("reserve_stock", {"sku": sku, "quantity": quantity, "order_id": order_id},
                       {"sku": sku, "quantity": quantity, "order_id": order_id,
                        "remaining": state[sku], "reservation_id": uuid4().hex})


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--state", type=Path, required=True)
    parser.add_argument("--receipts", type=Path, required=True)
    args = parser.parse_args()
    # Synthetic fixture credential is deliberately a host environment reference.
    if not os.environ.get("INVENTORY_DEMO_KEY"):
        raise SystemExit("Missing fixture credential")
    state_file, receipts_file = args.state, args.receipts
    server.run()
