import asyncio
import json
from dataclasses import replace
from types import SimpleNamespace

import httpx
import pytest

from app.clients import openrouter as openrouter_module
from app.clients.base import InvalidModelOutput, ModelUnavailable
from app.clients.ollama import OllamaClient
from app.clients.openrouter import MAX_TRANSPORT_ATTEMPTS, OpenRouterClient
from app.core.config import Settings
from app.schemas.generate import GenerateRequest
from app.services.generator import ScenarioGenerator
from app.services.prompts import build_messages
from app.services.structured_retry import retry_schema
from app.services.validation import validate_gherkin
from tests.support import PROVIDER_API_KEY, SERVICE_KEY, generate_request_payload, gherkin_output

pytestmark = pytest.mark.unit

OLLAMA = Settings(
    provider="ollama", ollama_url="http://ollama.test:11434", ollama_model="fixture-model:1b",
    ollama_num_ctx=8192, ollama_num_predict=1024, service_key=SERVICE_KEY,
)
OPENROUTER = Settings(
    provider="openrouter", base_url="https://openrouter.ai/api/v1", api_key=PROVIDER_API_KEY,
    model="vendor/fixture-model:free", fallbacks=("vendor/fallback:free",), max_tokens=4096,
    reasoning_effort="none", service_key=SERVICE_KEY,
)


def make_request():
    return GenerateRequest.model_validate(generate_request_payload())


class Upstream:
    """Replaces only the provider HTTP boundary; serves queued responses in order."""

    def __init__(self, *responses):
        self.responses = list(responses)
        self.requests = []

    def __call__(self, request):
        self.requests.append(request)
        response = self.responses[min(len(self.requests), len(self.responses)) - 1]
        if isinstance(response, Exception):
            raise response
        return response


def call(client_class, settings, upstream, feedback=None):
    async def run():
        transport = upstream if isinstance(upstream, httpx.AsyncBaseTransport) else httpx.MockTransport(upstream)
        async with httpx.AsyncClient(transport=transport, trust_env=False) as http:
            client = client_class(http, settings)
            return await client.generate(make_request(), feedback), client
    return asyncio.run(run())


def ollama_reply(content=None, **overrides):
    body = {"model": "fixture-model:1b", "done": True,
            "message": {"role": "assistant", "content": gherkin_output() if content is None else content}}
    return httpx.Response(200, json={**body, **overrides})


def openrouter_reply(content=None, finish_reason="stop", **overrides):
    choice = {"finish_reason": finish_reason,
              "message": {"role": "assistant", "content": gherkin_output() if content is None else content}}
    body = {"model": "vendor/fixture-model:free", "usage": {"total_tokens": 42}, "choices": [choice]}
    return httpx.Response(200, json={**body, **overrides})


@pytest.fixture
def sleeps(monkeypatch):
    """OpenRouter backs off between attempts; record the delays instead of waiting."""
    recorded = []

    async def fake_sleep(seconds):
        recorded.append(seconds)

    monkeypatch.setattr(openrouter_module, "asyncio", SimpleNamespace(sleep=fake_sleep))
    return recorded


# --- Ollama -----------------------------------------------------------------

def test_ollama_request_and_result():
    upstream = Upstream(ollama_reply(model="fixture-model:1b-q4"))
    text, client = call(OllamaClient, OLLAMA, upstream)

    assert text == gherkin_output()
    assert client.last_model == "fixture-model:1b-q4"
    assert len(upstream.requests) == 1
    request = upstream.requests[0]
    assert request.method == "POST" and str(request.url) == "http://ollama.test:11434/api/chat"
    assert "X-AI-Service-Key" not in request.headers
    assert SERVICE_KEY not in request.content.decode()
    payload = json.loads(request.content)
    assert payload == {
        "model": "fixture-model:1b",
        "messages": build_messages(make_request()),
        "stream": False,
        "think": False,
        "options": {"temperature": 0, "num_predict": 1024, "num_ctx": 8192},
    }


def test_ollama_thinking_can_be_enabled_explicitly():
    upstream = Upstream(ollama_reply())
    call(OllamaClient, replace(OLLAMA, ollama_think=True), upstream)
    assert json.loads(upstream.requests[0].content)["think"] is True


def test_ollama_truncated_response_explains_the_token_limit():
    # A thinking model can spend the whole token budget before the Gherkin ends.
    with pytest.raises(InvalidModelOutput, match="truncated by token limit") as exc:
        call(OllamaClient, OLLAMA, Upstream(ollama_reply(content="Feature: Login\n  Scenario:", done_reason="length")))
    assert exc.value.reason == "token_limit"


def test_ollama_recovers_invalid_gherkin_with_ordered_steps():
    req = GenerateRequest(
        user_story="As a tester I want to create a test case in an existing collection.",
        gui_elements=["Email address", "Password", "Sign in", "Options for <collection_name>",
                      "New Test Case", "Test Case Name", "User Story"],
        free_scenario='Open "/login". Sign in. Click "Options for <collection_name>", '
                      'then "New Test Case". Fill "Test Case Name" and press Enter. Verify "User Story".',
    )
    invalid = '''Feature: Test cases
  Scenario: Create
    Given I open "/login"
    When I click "Sign in"
    Then the URL contains "/console"
    Given I open "/collections/<collection_id>/test-cases/new"
    Then I see "User Story"
'''
    plan = {"feature": "Test cases", "scenarios": [{
        "name": "Create", "kind": "positive", "path": "/login",
        "phases": [
            {
                "when": [
                    {"action": "fill", "target": "Email address", "value": "<email>"},
                    {"action": "fill", "target": "Password", "value": "<password>"},
                    {"action": "click", "target": "Sign in"},
                ],
                "then": [
                    {"action": "assert_url", "target": "/console"},
                    {"action": "assert_text", "target": "<collection_name>"},
                ],
            },
            {
                "when": [
                    {"action": "click", "target": "Options for <collection_name>"},
                    {"action": "click", "target": "New Test Case"},
                    {"action": "fill", "target": "Test Case Name", "value": "<test_case_name>"},
                    {"action": "press_enter", "target": "Test Case Name"},
                ],
                "then": [
                    {"action": "assert_text", "target": "<test_case_name>"},
                    {"action": "assert_text", "target": "User Story"},
                ],
            },
        ],
    }]}
    upstream = Upstream(ollama_reply(invalid), ollama_reply(json.dumps(plan)))

    async def run():
        async with httpx.AsyncClient(transport=httpx.MockTransport(upstream)) as http:
            return await ScenarioGenerator(OllamaClient(http, OLLAMA), OLLAMA.ollama_model).generate(req)

    result = asyncio.run(run())
    first, retry = [json.loads(r.content) for r in upstream.requests]
    assert "format" not in first
    assert retry["format"]["type"] == "object"
    assert "not requested" in retry["messages"][-1]["content"]
    assert "/collections/" not in json.dumps(retry)
    action = retry["format"]["$defs"]["Action"]["properties"]
    assert "open" not in action["action"]["enum"]
    assert action["target"]["enum"] == req.gui_elements
    assert '"pattern":' not in json.dumps(retry["format"])
    assert result.gherkin == '''Feature: Test cases

  Scenario: Create
    Given I open "/login"
    When I fill "Email address" with "<email>"
    And I fill "Password" with "<password>"
    And I click "Sign in"
    Then the URL contains "/console"
    And I see "<collection_name>"
    When I click "Options for <collection_name>"
    And I click "New Test Case"
    And I fill "Test Case Name" with "<test_case_name>"
    And I press Enter in "Test Case Name"
    Then I see "<test_case_name>"
    And I see "User Story"
'''
    assert validate_gherkin(result.gherkin, req.gui_elements).valid
    assert result.feature.scenarios[0].gui_element_ids == list(range(1, 8))


def test_retry_schema_allows_explicit_navigation_beyond_gui_labels():
    request = make_request()
    request.free_scenario = 'Open "/login", click "Login button", then open "/settings".'
    action = retry_schema(request)["$defs"]["Action"]["properties"]
    assert "open" in action["action"]["enum"]
    assert "enum" not in action["target"]


def test_ollama_retries_premature_checks_even_when_they_are_repeated_after_enter():
    request = GenerateRequest(
        user_story="As a tester I want to add a test case to an existing collection.",
        gui_elements=["Email address", "Password", "Sign in", "Options for <collection_name>",
                      "New Test Case", "Test Case Name", "User Story"],
        free_scenario="""Create one positive scenario for an existing collection.
Open "/login". Fill "Email address" with "<email>" and "Password" with "<password>". Click "Sign in".
Click "Options for <collection_name>". Click "New Test Case".
Fill "Test Case Name" with "<test_case_name>". Press Enter in "Test Case Name".
Verify that "<test_case_name>" and "User Story" are visible.""",
    )
    premature = '''Feature: Create Test Case Inside Existing Collection
  Scenario: Positive: Create test case in existing collection
    Given I open "/login"
    When I fill "Email address" with "<email>"
    And I fill "Password" with "<password>"
    Then I see "Email address"
    And I see "Password"
    When I click "Sign in"
    Then I see "<collection_name>"
    When I click "Options for <collection_name>"
    Then I see "<collection_name>"
    When I click "New Test Case"
    Then I see "<test_case_name>"
    And I see "User Story"
    When I fill "Test Case Name" with "<test_case_name>"
    And I press Enter in "Test Case Name"
    Then I see "<test_case_name>"
    And I see "User Story"
'''
    phase = {
        "when": [
            {"action": "fill", "target": "Email address", "value": "<email>"},
            {"action": "fill", "target": "Password", "value": "<password>"},
            {"action": "click", "target": "Sign in"},
            {"action": "click", "target": "Options for <collection_name>"},
            {"action": "click", "target": "New Test Case"},
            {"action": "fill", "target": "Test Case Name", "value": "<test_case_name>"},
            {"action": "press_enter", "target": "Test Case Name"},
        ],
        "then": [{"action": "assert_text", "target": "<test_case_name>"},
                 {"action": "assert_text", "target": "User Story"}],
    }
    plan = {"feature": "Test cases", "scenarios": [
        {"name": "Create", "kind": "positive", "path": "/login", "phases": [phase]},
    ]}
    upstream = Upstream(ollama_reply(premature), ollama_reply(json.dumps(plan)))

    async def run():
        async with httpx.AsyncClient(transport=httpx.MockTransport(upstream)) as http:
            return await ScenarioGenerator(OllamaClient(http, OLLAMA), OLLAMA.ollama_model).generate(request)

    result = asyncio.run(run())
    assert len(upstream.requests) == 2
    retry = json.loads(upstream.requests[1].content)
    defs = retry["format"]["$defs"]
    assert defs["ScenarioPlan"]["properties"]["phases"]["maxItems"] == 1
    assert defs["Check"]["properties"]["target"]["enum"] == ["<test_case_name>", "User Story"]
    assert result.feature.scenarios[0].then == ['I see "<test_case_name>"', 'I see "User Story"']
    assert result.gherkin.index("press Enter") < result.gherkin.index("Then I see")
    assert validate_gherkin(result.gherkin, request.gui_elements).valid

    request.free_scenario = request.free_scenario.replace(
        'Click "Sign in".', 'Click "Sign in". Verify that "<collection_name>" is visible.'
    )
    defs = retry_schema(request)["$defs"]
    assert "maxItems" not in defs["ScenarioPlan"]["properties"]["phases"]
    assert "enum" not in defs["Check"]["properties"]["target"]


@pytest.mark.parametrize(("content", "reason"), [
    ('\n' * 24 + '{"target":"New Test Case" "action":"click"}', "invalid_plan_json"),
    ('{"feature":"Example","scenarios":[]}', "invalid_plan"),
])
def test_ollama_distinguishes_malformed_retry_json_from_invalid_plan(content, reason):
    with pytest.raises(InvalidModelOutput) as exc:
        call(OllamaClient, OLLAMA, Upstream(ollama_reply(content)), feedback="Invalid step")
    assert exc.value.reason == reason
    assert content not in str(exc.value)


@pytest.mark.parametrize("step", [
    {"action": "invent", "target": "Email"},
    {"action": "fill", "target": "Email"},
    {"action": "click", "target": "Login\nbutton"},
    {"action": "click", "target": 'Login"\nThen I see "OK'},
])
def test_ollama_rejects_invalid_retry_steps(step):
    plan = {"feature": "Sign in", "scenarios": [{
        "name": "Login", "kind": "positive", "path": "/login",
        "phases": [{"when": [step], "then": [{"action": "assert_text", "target": "Dashboard"}]}],
    }]}
    with pytest.raises(InvalidModelOutput):
        call(OllamaClient, OLLAMA, Upstream(ollama_reply(json.dumps(plan))), feedback="Invalid step")


@pytest.mark.parametrize("status", [404, 500, 503])
def test_ollama_http_error_is_unavailable(status):
    with pytest.raises(ModelUnavailable):
        call(OllamaClient, OLLAMA, Upstream(httpx.Response(status, text="model not found")))


def test_ollama_connection_error_is_unavailable():
    with pytest.raises(ModelUnavailable):
        call(OllamaClient, OLLAMA, Upstream(httpx.ConnectError("refused")))


def test_ollama_timeout_is_preserved():
    with pytest.raises(httpx.ReadTimeout):
        call(OllamaClient, OLLAMA, Upstream(httpx.ReadTimeout("slow")))


@pytest.mark.parametrize("response", [
    httpx.Response(200, content=b"{"),
    httpx.Response(200, json=[]),
    httpx.Response(200, json={"done": True}),
    ollama_reply(content=42),
    ollama_reply(content=""),
    ollama_reply(content="   "),
    ollama_reply(done=False),
], ids=["invalid_json", "list_body", "missing_message", "non_text", "empty", "blank", "incomplete"])
def test_ollama_unusable_response_is_invalid_output(response):
    with pytest.raises(InvalidModelOutput):
        call(OllamaClient, OLLAMA, Upstream(response))


# --- OpenRouter -------------------------------------------------------------

def test_openrouter_request_and_result(sleeps):
    upstream = Upstream(openrouter_reply(model="vendor/fallback:free"))
    text, client = call(OpenRouterClient, OPENROUTER, upstream)

    assert text == gherkin_output()
    assert client.last_model == "vendor/fallback:free"
    assert client.last_usage == {"total_tokens": 42}
    assert len(upstream.requests) == 1 and sleeps == []
    request = upstream.requests[0]
    assert request.method == "POST"
    assert str(request.url) == "https://openrouter.ai/api/v1/chat/completions"
    assert "X-AI-Service-Key" not in request.headers
    assert SERVICE_KEY not in request.content.decode()
    payload = json.loads(request.content)
    assert payload == {
        "model": "vendor/fixture-model:free",
        "messages": build_messages(make_request()),
        "temperature": 0,
        "max_tokens": 4096,
        "models": ["vendor/fixture-model:free", "vendor/fallback:free"],
        "reasoning": {"effort": "none"},
    }


@pytest.mark.xfail(
    strict=True,
    reason="Known bug: OpenRouterClient never sends OPENROUTER_API_KEY, so OpenRouter answers 401. "
           "Remove this marker once the client sends the Authorization header.",
)
def test_openrouter_sends_api_key(sleeps):
    upstream = Upstream(openrouter_reply())
    call(OpenRouterClient, OPENROUTER, upstream)
    assert upstream.requests[0].headers.get("Authorization") == "Bearer " + PROVIDER_API_KEY


def test_openrouter_provider_order_is_forwarded(sleeps):
    upstream = Upstream(openrouter_reply())
    call(OpenRouterClient, replace(OPENROUTER, provider_order=("alpha", "beta")), upstream)
    assert json.loads(upstream.requests[0].content)["provider"] == {"order": ["alpha", "beta"]}


def test_openrouter_specific_fields_are_omitted_for_other_compatible_hosts(sleeps):
    upstream = Upstream(openrouter_reply())
    call(OpenRouterClient, replace(OPENROUTER, base_url="http://llm.test/v1", provider_order=("alpha",)), upstream)
    assert str(upstream.requests[0].url) == "http://llm.test/v1/chat/completions"
    payload = json.loads(upstream.requests[0].content)
    assert not {"models", "reasoning", "provider"} & payload.keys()


def test_openrouter_non_dict_usage_is_ignored(sleeps):
    _, client = call(OpenRouterClient, OPENROUTER, Upstream(openrouter_reply(usage=None)))
    assert client.last_usage == {}


@pytest.mark.parametrize("status", [401, 408, 429, 500, 503])
def test_openrouter_transient_status_is_retried_then_succeeds(sleeps, status):
    upstream = Upstream(httpx.Response(status, text="busy"), openrouter_reply())
    text, _ = call(OpenRouterClient, OPENROUTER, upstream)
    assert text == gherkin_output()
    assert len(upstream.requests) == 2
    assert sleeps == [1]


@pytest.mark.parametrize("failure", [
    httpx.Response(503, text="busy"),
    httpx.ConnectError("refused"),
    httpx.ReadTimeout("slow"),
], ids=["status_503", "connection_error", "timeout"])
def test_openrouter_gives_up_after_transport_attempts(sleeps, failure):
    upstream = Upstream(failure)
    with pytest.raises(ModelUnavailable):
        call(OpenRouterClient, OPENROUTER, upstream)
    assert len(upstream.requests) == MAX_TRANSPORT_ATTEMPTS
    assert sleeps == list(range(1, MAX_TRANSPORT_ATTEMPTS + 1))


@pytest.mark.parametrize("status", [302, 400, 402, 403, 404, 422])
def test_openrouter_non_transient_status_is_not_retried(sleeps, status):
    upstream = Upstream(httpx.Response(status, text="rejected"))
    with pytest.raises(InvalidModelOutput, match=str(status)):
        call(OpenRouterClient, OPENROUTER, upstream)
    assert len(upstream.requests) == 1 and sleeps == []


@pytest.mark.parametrize("response", [
    httpx.Response(200, content=b"{"),
    httpx.Response(200, json=[]),
    httpx.Response(200, json={"choices": []}),
    httpx.Response(200, json={"choices": [{"finish_reason": "stop"}]}),
    openrouter_reply(content=42),
    openrouter_reply(content=""),
    openrouter_reply(finish_reason="length"),
    httpx.Response(200, content=b"x" * (1_048_576 + 1)),
], ids=["invalid_json", "list_body", "no_choices", "missing_message", "non_text", "empty", "truncated", "oversized"])
def test_openrouter_unusable_response_is_invalid_output(sleeps, response):
    upstream = Upstream(response)
    with pytest.raises(InvalidModelOutput):
        call(OpenRouterClient, OPENROUTER, upstream)
    assert len(upstream.requests) == 1


class TrackedStream(httpx.AsyncByteStream):
    def __init__(self, *chunks):
        self.chunks = chunks
        self.closed = False

    async def __aiter__(self):
        for chunk in self.chunks:
            yield chunk

    async def aclose(self):
        self.closed = True


def test_openrouter_stream_is_closed_after_success(sleeps):
    encoded = openrouter_reply().content
    stream = TrackedStream(encoded[:20], encoded[20:])
    text, _ = call(OpenRouterClient, OPENROUTER, Upstream(httpx.Response(200, stream=stream)))
    assert text == gherkin_output()
    assert stream.closed


def test_openrouter_stream_is_closed_after_size_limit(sleeps):
    stream = TrackedStream(b"x" * 600_000, b"x" * 600_000)
    with pytest.raises(InvalidModelOutput):
        call(OpenRouterClient, OPENROUTER, Upstream(httpx.Response(200, stream=stream)))
    assert stream.closed
