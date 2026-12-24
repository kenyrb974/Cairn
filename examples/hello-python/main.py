"""A Cairn extension without any library: one JSON message per line,
read on the standard input, written on the standard output."""

import json
import sys

token = None
last_id = 0


def write(message):
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", **message}) + "\n")
    sys.stdout.flush()


def read():
    line = sys.stdin.readline()
    if not line:
        sys.exit(0)  # Cairn closed the conversation
    return json.loads(line)


def ask(method, params):
    """Asks Cairn something. Requests from Cairn that arrive meanwhile are
    handled first."""
    global last_id
    last_id += 1
    mine = last_id
    write({"id": mine, "method": method, "params": params, "token": token})
    while True:
        message = read()
        if "method" in message:
            handle(message)
        elif message.get("id") == mine:
            if "error" in message:
                raise RuntimeError(message["error"]["message"])
            return message["result"]


def answer(message):
    global token
    method, params = message["method"], message.get("params") or {}
    if method == "initialize":
        token = params["token"]
        return {"api_version": "v1"}
    if method == "health":
        return {"ok": True}
    if method == "page":
        servers = ask("inventory.list", {"kind": "servers", "limit": 1})
        return {"title": "Bonjour", "blocks": [{"type": "text", "text": "Serveurs : %d" % servers["total"]}]}
    if method == "shutdown":
        return {}
    raise LookupError(method)


def handle(message):
    try:
        write({"id": message["id"], "result": answer(message)})
    except LookupError as e:
        write({"id": message["id"], "error": {"code": -32601, "message": "unknown method: %s" % e}})
    except Exception as e:
        write({"id": message["id"], "error": {"code": -32603, "message": str(e)}})


while True:
    handle(read())
