"""grader_for routes judge specs to the right promptfoo grading provider."""

from config.settings import (
    CODEX_JUDGE_REASONING_EFFORT,
    SUBJECT_ENVAR,
    default_subjects,
    grader_for,
)


def test_ef_prefix_uses_ef_inference_with_reasoning_on():
    g = grader_for("ef/deepseek-v4.1-flash")
    assert g["id"] == "openai:chat:deepseek-v4.1-flash"
    assert g["config"]["apiBaseUrl"] == "https://inference.ethereum.foundation/v1"
    assert g["config"]["apiKeyEnvar"] == "EF_INFERENCE_API_KEY"
    # promptfoo drops a top-level reasoning_effort for non-OpenAI models; passthrough reaches the body.
    assert g["config"]["passthrough"] == {"reasoning_effort": "high"}


def test_bare_model_uses_opencode_go_gateway():
    g = grader_for("qwen3.7-plus")
    assert g["id"] == "openai:chat:qwen3.7-plus"
    assert g["config"]["apiBaseUrl"].endswith("/zen/go/v1")
    # opencode-go path is keyed off an API key, not a file provider.
    assert "apiKeyEnvar" in g["config"]
    headers = g["config"]["headers"]
    assert headers["User-Agent"]
    assert headers["x-opencode-session"]
    assert grader_for("another-model")["config"]["headers"]["x-opencode-session"] == headers["x-opencode-session"]


def test_codex_prefix_uses_direct_codex_judge():
    g = grader_for("codex/gpt-5.4")
    assert g["id"].startswith("file://") and g["id"].endswith("promptfoo/judge.py")
    assert g["config"] == {"model": "gpt-5.4", "reasoning_effort": CODEX_JUDGE_REASONING_EFFORT}


def test_codex_prefix_is_stripped_for_any_model():
    for model in ("gpt-5.5", "gpt-5.3-codex"):
        g = grader_for(f"codex/{model}")
        assert g["id"].endswith("promptfoo/judge.py")
        assert g["config"]["model"] == model


def test_default_subject_comes_from_the_environment(monkeypatch):
    monkeypatch.setenv(SUBJECT_ENVAR, " litellm/example-model:cli ")
    assert default_subjects() == ["litellm/example-model:cli"]
