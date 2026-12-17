"""An empty turn must fail rather than score as an answer."""

from typing import Any

from agent.opencode_agent import OpenCodeAgent
from config.settings import EvalSettings


class _FakeSession:
    """Mimics an opencode session; the turn's messages only exist after chat().

    execute() snapshots message ids before the turn and attributes only new ones,
    so the pre-chat read must be empty or every message is filtered out as `seen`.
    """

    def __init__(self, messages: list[dict[str, Any]]) -> None:
        self._messages = messages
        self._chatted = False

    async def create(self):
        return type("S", (), {"id": "sess-1"})()

    async def messages(self, id: str):  # noqa: A002 - matches the SDK signature
        return self._messages if self._chatted else []

    async def chat(self, **kwargs):
        self._chatted = True
        return None


class _FakeClient:
    def __init__(self, messages: list[dict[str, Any]]) -> None:
        self.session = _FakeSession(messages)


async def _run(monkeypatch, messages: list[dict[str, Any]]):
    agent = OpenCodeAgent(EvalSettings())

    async def _noop_ensure_server() -> None:
        return None

    monkeypatch.setattr(agent, "_ensure_server", _noop_ensure_server)
    agent._client = _FakeClient(messages)
    agent._langfuse = None
    return await agent.execute("what datasources are available?")


async def test_execute_marks_empty_turn_as_error(monkeypatch):
    empty_turn = [{"info": {"id": "m1", "role": "assistant"}, "parts": []}]

    result = await _run(monkeypatch, empty_turn)

    assert result.is_error
    assert result.output == ""


async def test_execute_surfaces_provider_error(monkeypatch):
    errored = [
        {
            "info": {"id": "m1", "role": "assistant", "error": {"message": "no such model"}},
            "parts": [],
        }
    ]

    result = await _run(monkeypatch, errored)

    assert result.is_error
    assert "no such model" in (result.error_message or "")


async def test_execute_keeps_a_real_answer(monkeypatch):
    answered = [
        {
            "info": {"id": "m1", "role": "assistant", "tokens": {"input": 10, "output": 5}},
            "parts": [{"type": "text", "text": "clickhouse, prometheus"}],
        }
    ]

    result = await _run(monkeypatch, answered)

    assert not result.is_error
    assert result.output == "clickhouse, prometheus"
