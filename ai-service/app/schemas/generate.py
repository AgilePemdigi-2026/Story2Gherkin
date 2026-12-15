from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, PrivateAttr, StringConstraints

Line = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=500, pattern=r"^[^\r\n]+$")]
Title = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=200, pattern=r"^[^\r\n]+$")]
Story = Annotated[str, StringConstraints(strip_whitespace=True, min_length=10, max_length=8000)]
FreeScenario = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=4000)]
GuiElementID = Annotated[int, Field(strict=True, ge=1, le=30)]


class StrictModel(BaseModel):
    model_config = ConfigDict(extra="forbid")


class GenerateRequest(StrictModel):
    user_story: Story
    gui_elements: list[Line] = Field(min_length=1, max_length=30)
    free_scenario: FreeScenario


class Scenario(StrictModel):
    name: Title
    kind: Literal["positive", "negative", "edge"]
    gui_element_ids: list[GuiElementID] = Field(min_length=1, max_length=30)
    given: list[Line] = Field(min_length=1)
    when: list[Line] = Field(min_length=1)
    then: list[Line] = Field(min_length=1)
    # The API groups steps for coverage. The executable Gherkin retains their original order.
    _ordered_steps: list[tuple[str, str]] = PrivateAttr(default_factory=list)


class GeneratedFeature(StrictModel):
    feature_name: Title
    scenarios: list[Scenario] = Field(min_length=1, max_length=6)
    warnings: list[Line] = Field(default_factory=list, max_length=20)


class GenerateResponse(StrictModel):
    feature: GeneratedFeature
    gherkin: str
    model: str
    prompt_version: str
    duration_ms: int
