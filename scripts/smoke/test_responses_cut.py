import unittest

from responses_cut import events, validate


class ResponsesCutTest(unittest.TestCase):
    def test_rejects_incomplete_or_misrouted_proofs(self):
        partial = (
            b'data: {"type":"response.created"}\n\n'
            b'data: {"type":"response.output_text.delta","delta":"partial"}\n\n'
        )
        call = "POST api.openai.com/v1/responses"
        cases = [
            {
                "name": "empty-then-success",
                "inbound": "POST /v1/responses",
                "attempts": [call, call],
                "events": events(partial + b'data: {"type":"response.completed"}\n\n'),
            },
            {
                "name": "partial-then-cut",
                "inbound": "POST /v1/responses",
                "attempts": [call],
                "events": events(partial + b'data: {"type":"response.failed"}\n\n'),
            },
        ]
        validate(cases)
        with self.assertRaises(ValueError):
            validate(cases[:1])
        for index, field, value in (
            (0, "inbound", "POST /v1/messages"),
            (0, "attempts", [call]),
            (1, "attempts", [call, call]),
            (1, "attempts", ["POST api.openai.com/v1/chat/completions"]),
            (0, "events", [{"type": "response.created"}] + cases[0]["events"]),
            (0, "events", cases[0]["events"] + [{"type": "response.failed"}]),
            (1, "events", cases[1]["events"][:-1]),
            (1, "events", cases[1]["events"][::2]),
            (1, "events", cases[1]["events"] * 2),
            (1, "events", list(reversed(cases[1]["events"]))),
        ):
            with self.subTest(index=index, field=field, value=value):
                invalid = cases.copy()
                invalid[index] = cases[index] | {field: value}
                with self.assertRaises(ValueError):
                    validate(invalid)
