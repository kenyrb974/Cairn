"""The dialogue with Cairn: one JSON message per line, read on the standard
input, written on the standard output. Copy it as it is.

Every message is described in docs/EXTENSION-SDK.md of Cairn."""

import json
import os
import sys

_out, sys.stdout = sys.stdout, sys.stderr  # a stray print() must not break the dialogue
_session = {}
_last = 0
_texts = {}
_told = {}  # what is missing, said once


class Error(Exception):
    """An error answered by Cairn, or to answer to it."""

    def __init__(self, code, message):
        super().__init__(message)
        self.code = code


def config(key):
    """A setting, "" when it was left empty."""
    return _session.get("config", {}).get(key, "")


def log(text):
    """Writes in the journal of the extension. Never a secret."""
    print(text, file=sys.stderr, flush=True)


def call(method, params):
    """Asks Cairn something. What Cairn asks meanwhile is handled first."""
    global _last
    _last += 1
    mine = _last
    _write({"id": mine, "method": method, "params": params, "token": _session["token"]})
    while True:
        message = _read()
        if "method" in message:
            _handle(message)
        elif message.get("id") == mine:
            if "error" in message:
                raise Error(message["error"]["code"], message["error"]["message"])
            return message["result"]


def inventory(kind):
    """Every object of a kind: servers, nodes, backups, customers, services,
    domains, tunnels."""
    items = []
    while True:
        got = call("inventory.list", {"kind": kind, "offset": len(items)})
        items += got["items"]
        if not got["items"] or len(items) >= got["total"]:
            return items


def get(key, default=None):
    """A value stored by set."""
    try:
        return call("storage.get", {"key": key})["value"]
    except Error as e:
        if e.code == -32003:
            return default
        raise


def set(key, value):
    """Stores a value: 64 KiB each, 10 MiB in all."""
    call("storage.set", {"key": key, "value": value})


def texts(lang):
    """What translates into a language: tr("%d servers", 3). lang/en.json next
    to this file leads from a text of the program to its English. A text
    without a translation stays as written, and the journal says so once."""
    if lang not in _texts:
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "lang", os.path.basename(lang) + ".json")
        try:
            with open(path, encoding="utf-8") as f:
                _texts[lang] = json.load(f)
        except FileNotFoundError:
            _texts[lang] = None  # the language the program is written in
    known = _texts[lang]

    def tr(text, *args):
        if known is not None and not known.get(text):
            _tell(lang, text, "no translation")
        elif known is not None:
            try:
                return known[text] % args if args else known[text]
            except (TypeError, ValueError):
                _tell(lang, text, "the translation does not take the same values")
        return text % args if args else text

    return tr


def _tell(lang, text, what):
    if (lang, text) not in _told and len(_told) < 200:
        _told[lang, text] = True
        log("%s.json: %s: %r" % (lang, what, text))


def run(methods):
    """Answers Cairn until it says to stop. methods: what to call for "page",
    "widget", "event", "task"..., with the params of the message."""
    _session["methods"] = methods
    while True:
        _handle(_read())


def _write(message):
    _out.write(json.dumps({"jsonrpc": "2.0", **message}) + "\n")
    _out.flush()


def _read():
    line = sys.stdin.readline()
    if not line:
        sys.exit(0)  # Cairn closed the conversation
    return json.loads(line)


def _answer(method, params):
    if method == "initialize":
        _session.update(params)
        return {"api_version": "v1"}
    do = _session["methods"].get(method)
    if do:
        result = do(params)
        return {} if result is None else result
    if method == "health":
        return {"ok": True}
    if method == "shutdown":
        return {}
    raise Error(-32601, "unknown method: " + method)


def _handle(message):
    try:
        _write({"id": message["id"], "result": _answer(message["method"], message.get("params") or {})})
    except Error as e:
        _write({"id": message["id"], "error": {"code": e.code, "message": str(e)}})
    except Exception as e:
        log("%s: %r" % (message["method"], e))
        _write({"id": message["id"], "error": {"code": -32603, "message": repr(e)}})
