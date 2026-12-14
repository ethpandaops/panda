"""The report payload is published (gh-pages, release assets), so it must not carry trace URLs."""

from __future__ import annotations

import json

from scripts.release_report import build_payload, render_template

TRACE_URL = "https://traces.example.internal/project/p/traces/abc123"


def test_published_payload_and_page_omit_trace_urls():
    runs = [
        {
            "id": "q1",
            "question": "how many blocks?",
            "correct": True,
            "score": 0.3,
            "trace_id": "abc123",
            "trace_url": TRACE_URL,
        }
    ]
    payload = build_payload(record={"cases": "", "tag": "t"}, runs=runs, history=[])

    assert payload["runs"][0]["id"] == "q1"
    assert payload["runs"][0]["trace_id"] == "abc123"
    assert "trace_url" not in payload["runs"][0]
    assert TRACE_URL not in json.dumps(payload)
    assert TRACE_URL not in render_template(payload)
    assert runs[0]["trace_url"] == TRACE_URL
