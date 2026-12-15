import copy

import pytest
from pydantic import ValidationError

from app.schemas.generate import GeneratedFeature, GenerateRequest
from tests.support import generate_request_payload, generated_feature_payload

pytestmark = pytest.mark.unit


def test_request_strips_whitespace():
    request = GenerateRequest(
        user_story="  As a user, I want to log in.  ",
        gui_elements=["  Login button  "],
        free_scenario="  The user clicks the Login button.  ",
    )
    assert request.user_story == "As a user, I want to log in."
    assert request.gui_elements == ["Login button"]
    assert request.free_scenario == "The user clicks the Login button."


@pytest.mark.parametrize("field,value", [
    ("user_story", "x" * 10), ("user_story", "x" * 8000),
    ("gui_elements", ["x"]), ("gui_elements", ["element"] * 30), ("gui_elements", ["x" * 500]),
    ("free_scenario", "x"), ("free_scenario", "x" * 4000),
    ("free_scenario", "The user opens the page.\nThe user clicks Save."),
])
def test_request_valid_boundaries(field, value):
    GenerateRequest.model_validate({**generate_request_payload(), field: value})


@pytest.mark.parametrize("field,value", [
    ("user_story", "short"), ("user_story", " " * 20), ("user_story", "x" * 8001),
    ("gui_elements", []), ("gui_elements", ["x"] * 31),
    ("gui_elements", [""]), ("gui_elements", [" " * 3]),
    ("gui_elements", ["a\nb"]), ("gui_elements", ["a\rb"]), ("gui_elements", ["x" * 501]),
    ("free_scenario", ""), ("free_scenario", " " * 3), ("free_scenario", "x" * 4001),
    ("unexpected", "value"),
])
def test_request_invalid_values(field, value):
    with pytest.raises(ValidationError):
        GenerateRequest.model_validate({**generate_request_payload(), field: value})


@pytest.mark.parametrize("field", ["user_story", "gui_elements", "free_scenario"])
def test_request_missing_field_rejected(field):
    data = generate_request_payload()
    del data[field]
    with pytest.raises(ValidationError):
        GenerateRequest.model_validate(data)


def test_feature_payload_is_valid_and_warnings_default_to_empty():
    data = generated_feature_payload()
    del data["warnings"]
    feature = GeneratedFeature.model_validate(data)
    assert feature.warnings == []
    assert [s.gui_element_ids for s in feature.scenarios] == [[1, 2], [2]]


@pytest.mark.parametrize("field,value", [
    ("name", ""), ("name", "name\ninjection"), ("name", "x" * 201),
    ("kind", "unknown"),
    ("gui_element_ids", []), ("gui_element_ids", [0]), ("gui_element_ids", [31]),
    ("gui_element_ids", [True]), ("gui_element_ids", ["1"]),
    ("given", []), ("when", []), ("then", []),
    ("given", ["step"] * 5 + [""]), ("when", ["x" * 501]), ("then", ["a\nScenario: injected"]),
    ("extra", "unexpected field"),
])
def test_invalid_scenario_structure(field, value):
    data = generated_feature_payload()
    data["scenarios"][0][field] = value
    with pytest.raises(ValidationError):
        GeneratedFeature.model_validate(data)


@pytest.mark.parametrize("field,value", [
    ("feature_name", ""), ("feature_name", "x\ny"), ("feature_name", "x" * 201),
    ("scenarios", []), ("scenarios", [generated_feature_payload()["scenarios"][0]] * 7),
    ("warnings", ["warning"] * 21), ("extra", "field"),
])
def test_invalid_feature_structure(field, value):
    with pytest.raises(ValidationError):
        GeneratedFeature.model_validate({**generated_feature_payload(), field: copy.deepcopy(value)})
