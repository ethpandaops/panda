"""Unit tests for harden.report — a LEAN summary ranked by metrics + a traces-dir pointer."""

from __future__ import annotations

from harden.report import summarize_record, worst_records
from harness.runner import Question, RunRecord
from harness.scoring import RunScore
from harness.trace import RunTrace, ToolCall


def _record(qid, *, correct, score, tokens=1000, tools=None, output="ans", crashed=False):
    trace = RunTrace(
        question=f"text-{qid}",
        subject="opencode:m:cli",
        output=output,
        tool_calls=tools or [],
        crashed=crashed,
    )
    rs = RunScore(
        subject="opencode:m:cli",
        question_id=qid,
        correct=correct,
        correctness=1.0 if correct else 0.0,
        tokens=tokens,
        n_tools=len(tools or []),
        score=score,
    )
    return RunRecord(question=Question(id=qid, text=f"text-{qid}"), trace=trace, score=rs)


def test_worst_records_ranks_wrong_then_wasteful():
    recs = [
        _record("good", correct=True, score=0.9),
        _record("wrong", correct=False, score=0.0),
        _record("wasteful", correct=True, score=0.2),
    ]
    worst = worst_records(recs, 2)
    assert [r.question.id for r in worst] == ["wrong", "wasteful"]


def test_summary_is_lean_no_raw_output():
    # the summary shows the step SHAPE + answer, but NOT the raw tool output (that's on disk)
    rec = _record(
        "q1", correct=False, score=0.0,
        tools=[ToolCall("bash", 'panda clickhouse query ds "SELECT 1"', "Code: 60. Table missing", True)],
    )
    text = summarize_record(rec)
    assert "q1" in text
    assert "Code: 60. Table missing" not in text  # raw output stays out of the summary
