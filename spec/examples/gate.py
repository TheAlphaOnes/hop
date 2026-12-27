#!/usr/bin/env python3
"""A gate for the hop protocol in one file: level core, with nothing but Python.

It shows how little a machine has to speak, so that hop and its SDKs can use it.
It has NO sandbox, NO rights and NO log: who may start it can do all that its user
can. Let SSH decide who that is, with a line in authorized_keys such as

    restrict,command="/usr/bin/python3 /opt/gate.py" ssh-ed25519 AAAA...

Check it, or yours:  go run ./spec/conformance -- python3 spec/examples/gate.py
"""
import base64
import json
import os
import platform
import secrets
import signal
import subprocess
import sys
import threading

PIECE = 32 * 1024  # bytes of output in one line, before base64
lock = threading.Lock()


class Problem(Exception):
    def __init__(self, code, message, **more):
        self.answer = {"code": code, "message": message, **more}


def say(**line):
    with lock:
        sys.stdout.buffer.write(json.dumps(line).encode() + b"\n")
        sys.stdout.buffer.flush()


def info(_):
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine(), platform.machine())
    say(ok={"name": platform.node() or "machine", "system": platform.system().lower(), "arch": arch,
            "mode": "full", "can": ["info", "start"]})


def start(request):
    command = request.get("command")
    if not command or not all(isinstance(a, str) for a in command):
        raise Problem("bad_request", "there is no command")
    if request.get("terminal") or request.get("agent"):
        raise Problem("unavailable", "this gate only starts commands")
    wants_input = request.get("input", False)
    try:
        program = subprocess.Popen(
            command, cwd=request.get("dir") or None, env={**os.environ, **request.get("env", {})},
            stdin=subprocess.PIPE if wants_input else subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
    except OSError as e:
        raise Problem("not_found", str(e))
    # keep is 0 whatever the client asked for: this one ends with the connection.
    say(v=1, session=request.get("id") or secrets.token_hex(8), took=0, keep=0)

    position = 0

    def output(kind, pipe):
        nonlocal position
        while piece := pipe.read1(PIECE):
            with lock:  # the position and its line belong together
                position += len(piece)
                line = {kind: base64.b64encode(piece).decode(), "pos": position}
                sys.stdout.buffer.write(json.dumps(line).encode() + b"\n")
                sys.stdout.buffer.flush()

    readers = [threading.Thread(target=output, args=a) for a in (("out", program.stdout), ("err", program.stderr))]
    for r in readers:
        r.start()
    threading.Thread(target=listen, args=(program, wants_input), daemon=True).start()
    code = program.wait()
    kill(program, signal.SIGKILL)  # what it left behind would hold its output open
    for r in readers:
        r.join()
    reason = {"reason": "exit", "code": code} if code >= 0 else {"reason": "signal", "code": 128 - code}
    say(end=reason, pos=position)


def kill(program, number):
    try:
        os.killpg(program.pid, number)
    except OSError:
        pass  # it is over


def listen(program, open_input):
    """Reads what the client says, until it is gone. Then the program ends too."""
    took = 0
    for line in sys.stdin.buffer:
        frame = json.loads(line)
        if frame.get("signal"):
            kill(program, {"interrupt": signal.SIGINT, "terminate": signal.SIGTERM}[frame["signal"]])
        if not open_input:
            continue
        try:
            if frame.get("in"):
                piece = base64.b64decode(frame["in"])[max(took - frame["at"], 0):]  # some may come twice
                program.stdin.write(piece)
                program.stdin.flush()
                took += len(piece)
                say(took=took)
            if frame.get("eof"):
                program.stdin.close()
                open_input = False
        except OSError:
            open_input = False  # the program does not read any more
    kill(program, signal.SIGKILL)


def main():
    try:
        try:
            request = json.loads(sys.stdin.buffer.readline())
            version, op = request["v"], request["op"]
        except (ValueError, KeyError, TypeError):
            raise Problem("bad_request", "this is not a request of the hop protocol")
        if version != 1:
            raise Problem("version", "this gate speaks version 1", supported=[1])
        if op not in ("info", "start"):
            raise Problem("bad_request", "unknown request")
        {"info": info, "start": start}[op](request)
    except Problem as p:
        say(error=p.answer)
    sys.stdout.flush()
    os._exit(0)  # a thread may still wait for input


main()
