"""Lightweight MCP command registration; the server loads only when executed."""


def add_commands(commands):
    mcp = commands.add_parser(
        "mcp", help="serve matrix tools to a local agent over MCP (stdio JSON-RPC)"
    )
    mcp.set_defaults(command="mcp")
