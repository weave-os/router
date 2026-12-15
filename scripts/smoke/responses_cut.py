"""Exercise native Responses stream commitment on a disposable replay stack."""

from http.client import HTTPConnection
import json
import re
from urllib.request import Request


def events(body: bytes) -> list[dict]:
    stream = []
    for block in body.decode().replace("\r\n", "\n").split("\n\n"):
        lines = block.splitlines()
        data = "\n".join(line[5:].strip() for line in lines if line.startswith("data:"))
        if not data:
            continue
        event = json.loads(data)
        kind = event["type"]
        for line in lines:
            if line.startswith("event:") and line[6:].strip() != kind:
                raise ValueError("SSE event name disagrees with payload")
        entry = {"type": kind}
        if kind == "response.output_text.delta":
            entry["delta"] = event["delta"]
        stream.append(entry)
    return stream


def upstream_calls(smoke) -> list[str]:
    logs = smoke.command(*smoke.compose, "logs", "--no-color", "mitmproxy", capture=True)
    return re.findall(r'mitmproxy: "([^"]+)" key=\w+ mode=replay-only', logs.stdout)


def collect(smoke, base_url: str, key: str) -> dict:
    revision = smoke.command("git", "rev-parse", "HEAD", capture=True).stdout.strip()
    cases = []
    previous = upstream_calls(smoke)
    for name in ("empty-then-success", "partial-then-cut"):
        request = Request(
            base_url + "/v1/responses",
            method="POST",
            headers={
                "Authorization": f"Bearer {key}",
                "Content-Type": "application/json",
                "X-Weave-Force-Model": "gpt-5.4-nano",
                "X-Weave-Routing-Marker": "off",
            },
            data=json.dumps({
                "model": "auto", "stream": True, "input": "smoke-responses-" + name,
            }).encode(),
        )
        inbound = f"{request.get_method()} {request.selector}"
        # Direct loopback only, without environment proxies or redirect handling.
        connection = HTTPConnection(request.host, timeout=90)
        try:
            connection.request(request.get_method(), request.selector, request.data, request.headers)
            response = connection.getresponse()
            if response.status != 200 or response.headers.get_content_type() != "text/event-stream":
                raise ValueError(f"{name}: {inbound} expected SSE, got HTTP {response.status}")
            stream = events(response.read())
        finally:
            connection.close()
        calls = upstream_calls(smoke)
        if calls[:len(previous)] != previous:
            raise ValueError("upstream log history changed")
        cases.append({
            "name": name,
            "inbound": inbound,
            "attempts": calls[len(previous):],
            "events": stream,
        })
        previous = calls
    return {"revision": revision, "project": smoke.project, "cases": cases}


def validate(cases: list[dict]) -> None:
    expected = {
        "empty-then-success": (2, "response.completed"),
        "partial-then-cut": (1, "response.failed"),
    }
    if [case["name"] for case in cases] != list(expected):
        raise ValueError("expected both responses-cut cases exactly once")
    terminals = {"response.completed", "response.failed", "response.incomplete", "error"}
    for case in cases:
        name = case["name"]
        count, terminal = expected[name]
        if case["inbound"] != "POST /v1/responses":
            raise ValueError(f"{name}: wrong inbound route {case['inbound']}")
        if case["attempts"] != ["POST api.openai.com/v1/responses"] * count:
            raise ValueError(f"{name}: unexpected upstream attempts {case['attempts']}")
        stream = case["events"]
        kinds = [event["type"] for event in stream]
        # A fresh key gets a first-turn notice, including extra deltas.
        if (
            not kinds
            or kinds[0] != "response.created"
            or "response.created" in kinds[1:]
            or kinds[-1] != terminal
            or terminals.intersection(kinds[:-1])
            or not any(
                event["type"] == "response.output_text.delta"
                and event["delta"].rsplit("\n", 1)[-1] == "partial"
                for event in stream[:-1]
            )
        ):
            raise ValueError(f"{name}: unexpected SSE sequence {stream}")
