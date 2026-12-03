"""Pydantic settings for ethpandaops-panda evaluation harness."""

import os
import uuid
from pathlib import Path

from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict

_JUDGE_PROVIDER = str(Path(__file__).resolve().parents[1] / "promptfoo" / "judge.py")

# Reasoning effort for the direct-Codex judge. Grading is a short rubric verdict, so a
# light effort keeps it fast and cheap without hurting reliability.
CODEX_JUDGE_REASONING_EFFORT = "low"

# Default values - single source of truth. Everything else references these; don't
# re-hardcode the strings at call sites.
# The subjects rode opencode-go/deepseek-v4-flash until 2026-08, when it went opt-in
# provider-side and started answering with nothing at all; they ride the LiteLLM proxy
# (LITELLM_PROXY_URL / LITELLM_PROXY_API_KEY) now.
DEFAULT_AGENT_MODEL = "litellm/starflinger-anthropic"
DEFAULT_AGENT_ROUTE = "cli"
# A subject spec is "<provider>/<model>:<route>".
DEFAULT_SUBJECT = f"{DEFAULT_AGENT_MODEL}:{DEFAULT_AGENT_ROUTE}"
# The loop optimizes across every subject listed here, so a harness improvement has to help
# all of them (it can't overfit to one). Only one for now: the proxy's other chat model is
# not wanted as a subject, and starflinger-openai currently answers "No fallback model
# group found". Add a second non-Claude model here when one is available — with a single
# subject a harness change can pass by suiting one vendor.
DEFAULT_SUBJECTS = [DEFAULT_SUBJECT]
# Judge quality matters more than judge cost: a flaky judge contaminates the harden
# gates, so the judge must be a reliable rubric-follower AND family-distinct from the
# subjects (a judge scoring its own family is a self-preference risk — that rules out the
# subjects' own families here). The DeepSeek judge rides EF inference rather than the
# subjects' proxy, which keeps judge and subject on separate gateways as well as separate
# families.
DEFAULT_EVALUATOR_MODEL = "ef/deepseek-v4.1-flash"
# The zen gateway is OpenAI-compatible; promptfoo grades through its generic
# openai:chat driver pointed at this base URL.
OPENCODE_ZEN_BASE_URL = "https://opencode.ai/zen/go/v1"
# Keep the judge's gateway route stable for the lifetime of one eval process.
# OpenCode Go requires a session header on OpenAI-compatible grader calls.
OPENCODE_JUDGE_SESSION = uuid.uuid4().hex
# A LiteLLM proxy is OpenAI-compatible the same way, so both the subject and the
# judge can ride one when the zen gateway drops a model (or to bench a model zen
# does not carry). LITELLM_PROXY_URL is the proxy root, without /v1.
LITELLM_PREFIX = "litellm/"
LITELLM_URL_ENVAR = "LITELLM_PROXY_URL"
LITELLM_KEY_ENVAR = "LITELLM_PROXY_API_KEY"
# EF inference (inference.ethereum.foundation) is a LiteLLM proxy in front of vLLM.
EF_PREFIX = "ef/"
EF_INFERENCE_BASE_URL = "https://inference.ethereum.foundation/v1"
EF_KEY_ENVAR = "EF_INFERENCE_API_KEY"
EF_JUDGE_REASONING_EFFORT = "high"
# promptfoo caps non-OpenAI models at 1024 output tokens, which reasoning exhausts before the verdict.
EF_JUDGE_MAX_TOKENS = 16384
# promptfoo retries a judge request that times out 4 times by default, so one stalled
# request costs five full REQUEST_TIMEOUT_MS windows; one retry is enough.
JUDGE_MAX_RETRIES = 1


def litellm_base_url() -> str:
    """The proxy's OpenAI-compatible base URL, or "" when it is not configured."""
    root = os.environ.get(LITELLM_URL_ENVAR, "").rstrip("/")
    return f"{root}/v1" if root else ""


def _opencode_key_envar() -> str:
    """The env var holding the opencode-go key: CI exports OPENCODE_GO_API_KEY, local
    dev typically has OPENCODE_API_KEY. promptfoo reads exactly one name."""
    return "OPENCODE_GO_API_KEY" if os.environ.get("OPENCODE_GO_API_KEY") else "OPENCODE_API_KEY"


def grader_for(model: str) -> dict:
    """A promptfoo grading-provider spec for a judge model.

    Spelling decides the transport:
    - a ``codex/<model>`` prefix (e.g. ``codex/gpt-5.4``) grades through the Codex Responses
      API directly, authenticating from ``~/.codex/auth.json`` (the same Codex/ChatGPT
      subscription the subject uses) — so it needs NO OpenAI API key and NO OpenRouter detour.
      The ``codex/`` prefix is stripped and the remainder is passed as the model id.
    - a ``litellm/<model>`` prefix grades through the LiteLLM proxy named by
      ``LITELLM_PROXY_URL``, authenticating with ``LITELLM_PROXY_API_KEY``.
    - an ``ef/<model>`` prefix (e.g. ``ef/deepseek-v4.1-flash``) grades through EF inference,
      authenticating with ``EF_INFERENCE_API_KEY``, with high reasoning.
    - any other model name (e.g. ``qwen3.7-plus``) grades through the opencode-go zen gateway
      via promptfoo's generic ``openai:chat`` driver + the opencode-go API key.
    """
    if model.startswith(EF_PREFIX):
        spec = model[len(EF_PREFIX) :]
        return {
            "id": f"openai:chat:{spec}",
            "label": f"judge:ef/{spec}",
            "config": {
                "apiBaseUrl": EF_INFERENCE_BASE_URL,
                "apiKeyEnvar": EF_KEY_ENVAR,
                "max_tokens": EF_JUDGE_MAX_TOKENS,
                "maxRetries": JUDGE_MAX_RETRIES,
                # promptfoo only sends its own reasoning_effort for OpenAI reasoning models.
                "passthrough": {"reasoning_effort": EF_JUDGE_REASONING_EFFORT},
            },
        }
    if model.startswith(LITELLM_PREFIX):
        spec = model[len(LITELLM_PREFIX) :]
        base = litellm_base_url()
        if not base:
            raise ValueError(
                f"{model} needs {LITELLM_URL_ENVAR} (the proxy root, e.g. "
                "https://ai.example.com) exported."
            )
        return {
            "id": f"openai:chat:{spec}",
            "label": f"judge:litellm/{spec}",
            "config": {
                "apiBaseUrl": base,
                "apiKeyEnvar": LITELLM_KEY_ENVAR,
                "maxRetries": JUDGE_MAX_RETRIES,
            },
        }
    if model.startswith("codex/"):
        spec = model[len("codex/") :]
        return {
            "id": f"file://{_JUDGE_PROVIDER}",
            "label": f"judge:codex/{spec}",
            "config": {
                "model": spec,
                "reasoning_effort": CODEX_JUDGE_REASONING_EFFORT,
            },
        }
    return {
        "id": f"openai:chat:{model}",
        "config": {
            "apiBaseUrl": OPENCODE_ZEN_BASE_URL,
            "apiKeyEnvar": _opencode_key_envar(),
            "maxRetries": JUDGE_MAX_RETRIES,
            "headers": {
                "x-opencode-session": OPENCODE_JUDGE_SESSION,
                "User-Agent": "panda-eval/1.0",
            },
        },
    }


DEFAULT_GRADER = grader_for(DEFAULT_EVALUATOR_MODEL)


class EvalSettings(BaseSettings):
    """Configuration for the ethpandaops-panda evaluation harness."""

    model_config = SettingsConfigDict(
        env_prefix="MCP_EVAL_",
        env_file=".env",
        env_file_encoding="utf-8",
        extra="ignore",
    )

    # Model under test
    model: str = Field(
        default=DEFAULT_AGENT_MODEL,
        description="Model under test as an opencode '<provider>/<model>' "
        "(e.g. litellm/starflinger-anthropic).",
    )
    opencode_route: str = Field(
        default=DEFAULT_AGENT_ROUTE,
        description="'cli' (the only route) gives opencode a shell + the built `panda` "
        "binary and steers it through the CLI.",
    )
    opencode_sandbox: bool = Field(
        default=False,
        description="Run opencode inside a container with no repo mount (only a linux "
        "`panda` binary + config) so the subject's bash can't read the eval cases. The "
        "harness sets OPENCODE_SANDBOX_PANDA_BIN + OPENCODE_SANDBOX_SERVER_URL.",
    )
    opencode_timeout: float = Field(
        default=90.0,
        description="Per-question timeout (seconds) for the opencode SDK client.",
    )
    reasoning_effort: str = Field(
        default="high",
        description="Reasoning/thinking effort for the model under test "
        "(none, low, medium, high). Maps to the agent's thinking-token budget.",
    )

    # ethpandaops-panda connection (external server, auth disabled)
    mcp_url: str = Field(
        default="http://localhost:2480",
        description="URL of the ethpandaops-panda server",
    )

    # Evaluation settings
    max_turns: int = Field(
        default=15,
        description="Maximum number of conversation turns per test",
    )
    permission_mode: str = Field(
        default="bypassPermissions",
        description="Permission mode for the agent",
    )

    # Metric thresholds

    # Cost tracking
    track_costs: bool = Field(
        default=True,
        description="Whether to track and report costs",
    )

    # Logging
    verbose: bool = Field(
        default=False,
        description="Enable verbose output",
    )
    log_tool_calls: bool = Field(
        default=True,
        description="Log tool calls during execution",
    )

    # Local traces
    save_traces: bool = Field(
        default=True,
        description="Save detailed traces to local traces/ directory",
    )
    traces_dir: Path = Field(
        default=Path("traces"),
        description="Directory for saving trace files",
    )

    # Grader / evaluator LLM settings (the promptfoo llm-rubric judge default)
    evaluator_model: str = Field(
        default=DEFAULT_EVALUATOR_MODEL,
        description="Default model for grading llm-rubric asserts. "
        "Supports OpenRouter models, OpenAI models, or Claude models.",
    )

    # Test data
    cases_dir: Path = Field(
        default=Path("cases"),
        description="Directory containing test case YAML files",
    )

    # Agent behavior restriction
    # Langfuse tracing (self-hosted, pre-configured keys work out of the box)
    langfuse_enabled: bool = Field(
        default=False,
        description="Enable Langfuse tracing for eval runs",
    )
    langfuse_host: str = Field(
        default="http://localhost:3000",
        description="Langfuse server URL (self-hosted)",
    )
    langfuse_public_key: str = Field(
        default="pk-lf-mcp-eval-local",
        description="Langfuse project public key (default works with docker-compose)",
    )
    langfuse_secret_key: str = Field(
        default="sk-lf-mcp-eval-local",
        description="Langfuse project secret key (default works with docker-compose)",
    )


# Pricing per million tokens (as of 2025)
MODEL_PRICING = {
    "claude-sonnet-4-5": {"input": 3.00, "output": 15.00},
    "claude-opus-4-5": {"input": 15.00, "output": 75.00},
    "claude-haiku-4-5": {"input": 0.80, "output": 4.00},
}


def calculate_cost(model: str, input_tokens: int, output_tokens: int) -> float:
    """Calculate cost in USD for a given model and token count."""
    pricing = MODEL_PRICING.get(model, MODEL_PRICING["claude-sonnet-4-5"])
    input_cost = (input_tokens / 1_000_000) * pricing["input"]
    output_cost = (output_tokens / 1_000_000) * pricing["output"]
    return input_cost + output_cost
