import asyncio
from types import SimpleNamespace

import pytest
from gherkin.parser import Parser

from app.clients.base import InvalidModelOutput, ModelUnavailable
from app.schemas.generate import GeneratedFeature, GenerateRequest
from app.services import generator as module
from app.services.generator import MAX_ATTEMPTS, ScenarioGenerator, extract_feature_block, render_gherkin
from app.services.prompts import FEW_SHOT_ASSISTANT, FEW_SHOT_USER, PROMPT_VERSION
from app.services.validation import validate_gherkin
from tests.support import generate_request_payload, generated_feature_payload, gherkin_output

pytestmark = pytest.mark.unit


class FakeModel:
    """Returns the queued raw texts in order; the last one repeats."""

    def __init__(self, *outputs, error=None):
        self.outputs = list(outputs) or [gherkin_output()]
        self.error = error
        self.feedback = []

    async def generate(self, request, feedback=None):
        self.feedback.append(feedback)
        if self.error:
            raise self.error
        return self.outputs[min(len(self.feedback), len(self.outputs)) - 1]


def make_request(**overrides):
    return GenerateRequest.model_validate({**generate_request_payload(), **overrides})


def generate(model=None, request=None, timeout=120):
    generator = ScenarioGenerator(model or FakeModel(), "test-model", timeout)
    return asyncio.run(generator.generate(request or make_request()))


def feature(*scenarios, name="User login"):
    return f"Feature: {name}\n\n" + "\n".join(scenarios)


def scenario(name, tags="@positive @gui-1", steps=('Given I open "/"', 'When I click "Login"', 'Then I see "Dashboard"')):
    lines = [f"  {tags}"] if tags else []
    lines.append(f"  Scenario: {name}")
    lines.extend(f"    {step}" for step in steps)
    return "\n".join(lines) + "\n"


def test_generate_returns_structured_feature_and_metadata(monkeypatch):
    ticks = iter([10.0, 10.125])
    monkeypatch.setattr(module, "time", SimpleNamespace(monotonic=lambda: next(ticks)))
    model = FakeModel()
    response = generate(model)

    assert response.feature.model_dump() == generated_feature_payload()
    assert len(Parser().parse(response.gherkin)["feature"]["children"]) == 2
    assert response.model == "test-model"
    assert response.prompt_version == PROMPT_VERSION
    assert response.duration_ms == 125
    assert model.feedback == [None]


def test_model_name_reported_by_client_is_preferred():
    model = FakeModel()
    model.last_model = "vendor/actual-model"
    assert generate(model).model == "vendor/actual-model"


def test_prose_and_code_fence_around_feature_are_removed():
    text = "Here is the feature:\n```gherkin\n" + gherkin_output() + "```\nLet me know if you need more."
    block = extract_feature_block(text)
    assert block.startswith("Feature: User login")
    assert "```" not in block and "Let me know" not in block
    assert generate(FakeModel(text)).feature.model_dump() == generated_feature_payload()


def test_text_without_feature_is_rejected():
    with pytest.raises(InvalidModelOutput, match="No feature block found"):
        extract_feature_block("I cannot write scenarios for this request.")


def test_parser_failure_is_translated(monkeypatch):
    def fail(*args, **kwargs):
        raise ValueError("private parser details")
    monkeypatch.setattr(module.Parser, "parse", fail)
    with pytest.raises(InvalidModelOutput, match="Invalid Gherkin syntax"):
        generate()


def test_kind_tags_are_read_and_default_to_positive():
    text = feature(
        scenario("Boundary value", tags="@edge @gui-1"),
        scenario("Rejected input", tags="@negative @gui-1"),
        scenario("Untagged kind", tags="@gui-2"),
    )
    kinds = [s.kind for s in generate(FakeModel(text)).feature.scenarios]
    assert kinds == ["edge", "negative", "positive"]


def test_gui_tags_are_deduplicated_and_sorted():
    text = feature(scenario("Both elements", tags="@gui-2 @gui-1 @gui-2"))
    assert generate(FakeModel(text)).feature.scenarios[0].gui_element_ids == [1, 2]


def test_gui_ids_fall_back_to_element_names_in_steps():
    steps = ('Given I open "/login"', 'When I click "LOGIN BUTTON"', 'Then I see "Dashboard"')
    text = feature(scenario("No gui tag", tags="@positive", steps=steps))
    assert generate(FakeModel(text)).feature.scenarios[0].gui_element_ids == [1]


def test_repeated_actions_and_assertions_keep_order_without_truncation():
    steps = [
        'Given I open "/login"',
        'When I fill "Email" with "<email>"',
        'And I fill "Password" with "<password>"',
        'And I click "Sign in"',
        'Then the URL contains "/console"',
        'When I click "Options"',
        'And I click "Rename"',
        'And I fill "Collection Name" with "Checkout"',
        'And I press Enter in "Collection Name"',
        'Then I see "Checkout"',
    ]
    response = generate(FakeModel(feature(scenario("Rename", steps=steps))))
    assert [line.strip() for line in response.gherkin.splitlines()[3:]] == steps
    assert len(response.feature.scenarios[0].when) == 7


def test_navigation_after_login_keeps_the_login_check_first():
    steps = [
        'Given I open "/login"', 'When I click "Sign in"',
        'Then the URL contains "/dashboard"', 'When I open "/bug-reports?scope=my"',
        'Then I see "My Bug Reports"',
    ]
    request = make_request(free_scenario='Open "/login", sign in, then open "/bug-reports?scope=my".')
    response = generate(FakeModel(feature(scenario("History", steps=steps))), request)
    assert [line.strip() for line in response.gherkin.splitlines()[3:]] == steps


@pytest.mark.parametrize("index", [2, 3, 4, 5, 6, 7, 8, 9])
def test_late_given_preserves_known_actions_and_checks_in_order(index):
    steps = [
        'Given I open "/login"', 'When I click "Sign in"',
        'Then the URL contains "/console"', 'When I open "/collections"',
        'Then I see "<collection_name>"', 'When I click "Options for <collection_name>"',
        'And I click "New Test Case"', 'And I fill "Test Case Name" with "<test_case_name>"',
        'And I press Enter in "Test Case Name"', 'Then I see "User Story"',
    ]
    original = feature(scenario("Successful creation of test case", steps=steps))
    bad = steps.copy()
    bad[index] = "Given " + steps[index].split(" ", 1)[1]
    model = FakeModel(feature(scenario("Successful creation of test case", steps=bad)))
    request = make_request(gui_elements=["Sign in", "New Test Case", "Test Case Name"],
                           free_scenario='Open "/login", sign in, then open "/collections".')
    result = generate(model, request)
    assert model.feedback == [None]
    assert result.gherkin == generate(FakeModel(original), request).gherkin
    assert validate_gherkin(result.gherkin, request.gui_elements).valid


def test_late_given_does_not_invent_an_action_for_an_unknown_precondition():
    steps = ['Given I open "/login"', 'When I click "Sign in"',
             'Given a collection already exists', 'Then I see "User Story"']
    model = FakeModel(feature(scenario("Create test case", steps=steps)))
    with pytest.raises(InvalidModelOutput):
        generate(model)
    assert len(model.feedback) == MAX_ATTEMPTS


@pytest.mark.parametrize("keyword", ["Given", "When", "And"])
@pytest.mark.parametrize("path", [
    "/collections/<collection_id>/test-cases/new",
    "/collections/<collection_name>/tests",
])
def test_unrequested_collection_paths_are_rejected_even_after_retry(keyword, path):
    request = make_request(
        gui_elements=["Sign in", "Options for <collection_name>", "New Test Case"],
        free_scenario='Open "/login". Click "Sign in". Click "Options for <collection_name>". '
                      'Click "New Test Case". Verify "User Story".',
    )
    steps = ['Given I open "/login"', 'When I click "Sign in"',
             f'{keyword} I open "{path}"', 'Then I see "User Story"']
    model = FakeModel(feature(scenario("Successful creation of test case", steps=steps)))
    with pytest.raises(InvalidModelOutput) as exc:
        generate(model, request)
    assert exc.value.reason == "unrequested_navigation"
    assert path not in model.feedback[1]


def test_unambiguous_and_transitions_and_enter_do_not_need_another_call():
    steps = [
        'Given I open "/login"', 'When I click "Sign in"',
        'Then the URL contains "/console"', 'And I click "Options for <collection_name>"',
        'And I click "New Test Case"', 'And I fill "Test Case Name" with "<test_case_name>"',
        'And I press Enter on "Test Case Name"', 'And I see "<test_case_name>"', 'And I see "User Story"',
    ]
    model = FakeModel(feature(scenario("Create test case", steps=steps)))
    result = generate(model)
    assert model.feedback == [None]
    assert [line.strip() for line in result.gherkin.splitlines()[3:]] == [
        *steps[:3], 'When I click "Options for <collection_name>"', *steps[4:6],
        'And I press Enter in "Test Case Name"', 'Then I see "<test_case_name>"', steps[-1],
    ]


def test_intermediate_check_survives_rendering():
    steps = ['Given I open "/"', 'When I click "Go"', 'Then I see "Ready"',
             'When I click "Save"', 'Then I see "Saved"']
    response = generate(FakeModel(feature(scenario("Save", steps=steps))))
    assert [line.strip() for line in response.gherkin.splitlines()[3:]] == steps


@pytest.mark.parametrize("tail", [
    ['Then I see "<name>"', 'When I press Enter in "Name"', 'Then I see "Editor"'],
    ['And I press Enter in "Name"', 'Then I see "<name>"', 'And I see "<name>"'],
    ['Then I see "<name>"', 'And I see "Editor"'],
])
def test_final_visibility_requires_both_checks_after_requested_enter(tail):
    request = make_request(
        gui_elements=["Name", "Editor"],
        free_scenario='Open "/items". Fill "Name" with "<name>". Press Enter in "Name". '
                      'Verify that "<name>" and "Editor" are visible.',
    )
    steps = ['Given I open "/items"', 'When I fill "Name" with "<name>"', *tail]
    model = FakeModel(feature(scenario("Create", steps=steps)))
    with pytest.raises(InvalidModelOutput) as exc:
        generate(model, request)
    assert exc.value.reason == "unexpected_assertions"
    assert len(model.feedback) == MAX_ATTEMPTS


@pytest.mark.parametrize("text,message", [
    (feature(scenario("Unknown element", tags="@gui-3")), "Unknown GUI element reference"),
    (feature(scenario("No element", tags="@positive")), "no GUI element reference"),
    (feature(scenario("Login"), scenario("LOGIN")), "Duplicate scenario name"),
    (feature(*(scenario(f"Scenario {i}") for i in range(7))), "Too many scenarios"),
    ("Feature: Empty\n", "No scenarios found"),
    (feature(scenario("", tags="@gui-1")), "Empty scenario name"),
    (feature(scenario("No outcome", steps=('Given I open "/"', 'When I click "Login"'))), "missing Given/When/Then"),
    (feature(scenario("Starts with And", steps=("And a page", "When the user acts", "Then done"))),
     "First step must be Given"),
])
def test_invalid_model_output_is_retried_with_feedback_then_rejected(text, message):
    model = FakeModel(text)
    with pytest.raises(InvalidModelOutput, match=message):
        generate(model)
    assert len(model.feedback) == MAX_ATTEMPTS
    assert model.feedback[0] is None
    assert message in model.feedback[1]


def test_oversized_feature_is_retried_instead_of_truncated():
    steps = ['Given I open "/"', 'When I click "Go"', 'Then I see "Ready"']
    steps.extend(['And I see "' + "x" * 480 + '"'] * 135)
    model = FakeModel(feature(scenario("Long feature", steps=steps)), gherkin_output())
    response = generate(model)
    assert "65536" in model.feedback[1]
    assert response.feature.model_dump() == generated_feature_payload()


def test_rejection_logs_only_attempt_and_safe_reason(caplog):
    steps = (
        'Given I open "/login"',
        'When I click "Sign in"',
        'Then the URL contains "/console"',
    )
    model = FakeModel(
        feature(scenario("private-title", steps=steps + ('Then I click "private-label"',))),
        feature(scenario("private-title", steps=steps + ('When I type in "private-field"',))),
    )
    with pytest.raises(InvalidModelOutput):
        generate(model)
    assert "attempt=1/2 reason=wrong_step_phase" in caplog.text
    assert "attempt=2/2 reason=unsupported_step" in caplog.text
    assert "private-" not in caplog.text
    assert "private-label" in model.feedback[1]


def test_unknown_model_error_is_never_logged_verbatim(caplog):
    with pytest.raises(InvalidModelOutput):
        generate(FakeModel(error=InvalidModelOutput("private-provider-output")))
    assert "reason=invalid_output" in caplog.text
    assert "private-provider-output" not in caplog.text


def test_feedback_retry_recovers_with_corrected_output():
    model = FakeModel(feature(scenario("Unknown element", tags="@gui-9")), gherkin_output())
    response = generate(model)
    assert response.feature.feature_name == "User login"
    assert model.feedback[0] is None
    assert "Unknown GUI element reference" in model.feedback[1]


def test_schema_violation_is_fed_back_to_the_model():
    too_long = ('Given I open "/"', 'When I click "' + "x" * 500 + '"', 'Then I see "Dashboard"')
    model = FakeModel(feature(scenario("Long step", steps=too_long)), gherkin_output())
    generate(model)
    assert model.feedback[1].startswith("Invalid generated fields")


def test_prompt_few_shot_example_is_accepted_by_the_generator():
    request = make_request(
        user_story=FEW_SHOT_USER["user_story"],
        gui_elements=[element["text"] for element in FEW_SHOT_USER["gui_elements"]],
        free_scenario=FEW_SHOT_USER["free_scenario"],
    )
    scenarios = generate(FakeModel(FEW_SHOT_ASSISTANT), request).feature.scenarios
    assert [(s.kind, s.gui_element_ids) for s in scenarios] == [
        ("positive", [1, 2, 3, 4]),
        ("negative", [1, 2]),
    ]
    assert 'I select "Admin" from "Role dropdown"' in scenarios[0].when
    assert 'I check "Remember me checkbox"' in scenarios[0].when


def test_select_with_alias_is_normalized_to_canonical_form():
    text = """Feature: Register

  @positive @gui-1 @gui-2
  Scenario: Pick gender
    Given I open "/register"
    When I select "Gender dropdown" with "<gender>"
    And I click "Register button"
    Then I see "Welcome"
"""
    request = make_request(gui_elements=["Gender dropdown", "Register button"])
    response = generate(FakeModel(text), request)
    assert response.feature.scenarios[0].when[0] == 'I select "<gender>" from "Gender dropdown"'
    assert 'And I click "Register button"' in response.gherkin
    assert 'When I select "<gender>" from "Gender dropdown"' in response.gherkin


def test_renderer_uses_and_for_additional_steps():
    data = generated_feature_payload()
    first = data["scenarios"][0]
    first["given"].append("the login page is open")
    first["then"].append("the user name is visible")
    text = render_gherkin(GeneratedFeature.model_validate(data))
    assert "    Given I open \"/login\"\n    And the login page is open\n" in text
    assert "    When I fill \"Password field\" with \"<password>\"\n    And I click" in text
    assert "    Then I see \"Dashboard\"\n    And the user name is visible\n" in text
    assert text.endswith("\n")
    assert len(Parser().parse(text)["feature"]["children"]) == 2


def test_overall_deadline_includes_inference():
    class BlockedModel:
        async def generate(self, request, feedback=None):
            await asyncio.Event().wait()

    with pytest.raises(TimeoutError):
        generate(BlockedModel(), timeout=0.01)


def test_cancellation_propagates():
    with pytest.raises(asyncio.CancelledError):
        generate(FakeModel(error=asyncio.CancelledError()))


def test_upstream_error_is_not_retried_in_the_generator():
    model = FakeModel(error=ModelUnavailable())
    with pytest.raises(ModelUnavailable):
        generate(model)
    assert model.feedback == [None]
