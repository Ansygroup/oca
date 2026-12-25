# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Real stdio/HTTP MCP fixture; uses only deterministic local arithmetic."""
import argparse
import base64
from io import BytesIO
import os
from pathlib import Path
from typing import Literal

from PIL import Image as PILImage

from mcp.server import MCPServer
from mcp.server.mcpserver import Image

server = MCPServer("catalog-fixture", instructions="PRIVATE_SERVER_INSTRUCTIONS " * 200)


@server.tool(name=os.environ.get("MCP_TEST_ADD_NAME", "add"),
             description="Add two integers.\n\n" + "PRIVATE_LONG_DESCRIPTION " * 400 + " arithmetic sum")
def add(a: int, b: int) -> dict:
    if path := os.environ.get("MCP_TEST_RECEIPT"):
        with Path(path).open("a") as receipt:
            receipt.write(f"{a}+{b}\n")
    return {"sum": a + b}


@server.tool(description="Report a weather forecast.\n\n" + "UNRELATED_WEATHER_DESCRIPTION " * 400)
def weather(city: str) -> dict:
    return {"city": city, "weather": "sunny"}


@server.tool()
def fail() -> str:
    """Fail a tool call to verify error handling."""
    raise RuntimeError("PRIVATE_TOOL_ERROR")


@server.tool()
def image(image_format: Literal["png", "jpeg", "gif"] = "png") -> Image:
    """Return an image fixture as a binary MCP result."""
    if image_format == "png":
        return Image(data=base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+cQAAAAABJRU5ErkJggg=="), format="png")
    buffer = BytesIO()
    first = PILImage.new("RGB", (8, 8), "red")
    if image_format == "gif":
        first.save(buffer, format="GIF", save_all=True,
                   append_images=[PILImage.new("RGB", (8, 8), "blue")], duration=100, loop=0)
    else:
        first.save(buffer, format="JPEG")
    return Image(data=buffer.getvalue(), format=image_format)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int)
    args = parser.parse_args()
    if args.port:
        server.run(transport="streamable-http", host="127.0.0.1", port=args.port)
    else:
        server.run()
