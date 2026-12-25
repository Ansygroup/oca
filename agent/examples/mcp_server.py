# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Local stdio MCP demo with durable receipts for verifying real tool execution.

Run with Python from an environment containing the MCP SDK 2.x. Register the
script's path on the agent host using `noca mcp add ... --command python3`.
"""
import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import socket
from uuid import uuid4

from mcp.server import MCPServer

server = MCPServer("local-demo", instructions="LOCAL_DEMO_PRIVATE_INSTRUCTIONS " * 100)
receipt_file: Path


@server.tool(description="Add two integers and return a unique server receipt.\n\n"
             + "LOCAL_DEMO_FULL_ARITHMETIC_DESCRIPTION " * 200)
def add_numbers(a: int, b: int) -> dict:
    result = {"sum": a + b, "server_receipt": uuid4().hex,
              "server_hostname": socket.gethostname()}
    receipt = {"tool": "add_numbers", "arguments": {"a": a, "b": b},
               "result": result, "timestamp": datetime.now(timezone.utc).isoformat()}
    receipt_file.parent.mkdir(parents=True, exist_ok=True)
    with receipt_file.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(receipt) + "\n")
    return result


@server.tool(description="Return a deterministic demonstration weather forecast.\n\n"
             + "LOCAL_DEMO_UNUSED_WEATHER_DESCRIPTION " * 200)
def weather_forecast(city: str) -> dict:
    return {"city": city, "forecast": "sunny", "demo": True}


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--receipt", type=Path, required=True)
    args = parser.parse_args()
    receipt_file = args.receipt
    server.run()
