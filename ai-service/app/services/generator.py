import asyncio
import logging
import re
import time

from gherkin.parser import Parser
from pydantic import ValidationError

from app.clients.base import InvalidModelOutput, ModelClient
from app.schemas.generate import GeneratedFeature, GenerateRequest, GenerateResponse, Scenario
from app.services.prompts import PROMPT_VERSION
from app.services.vocabulary import (
    ALLOWED_BY_PHASE, explicit_visibility_flow, normalize_step, parse_step, requested_paths,
)

logger = logging.getLogger(__name__)
MAX_ATTEMPTS = 2

KINDS = ("positive", "negative", "edge")
GUI_TAG = re.compile(r"^@gui-(\d+)$")


def extract_feature_block(text: str) -> str:
    """Ambil blok feature dari teks model: mulai dari baris Feature:
    pertama, buang prosa trailing dengan memundurkan akhir sampai lolos parser.
    """
    lines = text.splitlines()
    start = next(
        (i for i, line in enumerate(lines) if line.strip().lower().startswith("feature:")),
        None,
    )
    if start is None:
        raise InvalidModelOutput("No feature block found", reason="missing_feature")
    for end in range(len(lines), start, -1):
        candidate = "\n".join(lines[start:end]).strip() + "\n"
        try:
            Parser().parse(candidate)
            return candidate
        except Exception:
            continue
    raise InvalidModelOutput("Invalid Gherkin syntax", reason="invalid_syntax")


def render_gherkin(feature: GeneratedFeature) -> str:
    lines = [f"Feature: {feature.feature_name}"]
    for scenario in feature.scenarios:
        lines.extend(["", f"  Scenario: {scenario.name}"])
        if scenario._ordered_steps:
            lines.extend(f"    {keyword} {text}" for keyword, text in scenario._ordered_steps)
            continue
        for keyword, steps in (("Given", scenario.given), ("When", scenario.when), ("Then", scenario.then)):
            lines.extend(
                f"    {keyword if index == 0 else 'And'} {step}"
                for index, step in enumerate(steps)
            )
    return "\n".join(lines) + "\n"


class ScenarioGenerator:
    def __init__(self, client: ModelClient, model: str, timeout_seconds: float = 120):
        self.client = client
        self.model = model
        self.timeout_seconds = timeout_seconds

    async def generate(self, request: GenerateRequest) -> GenerateResponse:
        started = time.monotonic()
        try:
            feature, gherkin = await asyncio.wait_for(
                self._generate_with_feedback(request), timeout=self.timeout_seconds
            )
        except asyncio.TimeoutError as exc:
            raise TimeoutError("Scenario generation timed out") from exc
        return GenerateResponse(
            feature=feature,
            gherkin=gherkin,
            model=getattr(self.client, "last_model", "") or self.model,
            prompt_version=PROMPT_VERSION,
            duration_ms=int((time.monotonic() - started) * 1000),
        )

    async def _generate_with_feedback(self, request: GenerateRequest) -> tuple[GeneratedFeature, str]:
        feedback: str | None = None
        for attempt in range(1, MAX_ATTEMPTS + 1):
            try:
                text = await self.client.generate(request, feedback)
                feature = self._build(text, request)
                gherkin = render_gherkin(feature)
                if len(gherkin) > 65536:
                    raise InvalidModelOutput(
                        "Feature exceeds the review limit of 65536 characters", reason="review_limit"
                    )
                return feature, gherkin
            except InvalidModelOutput as exc:
                feedback = str(exc) or "Invalid output"
                reason = exc.reason
            except ValidationError as exc:
                feedback = f"Invalid generated fields: {exc.errors()[0]['loc']}"
                reason = "invalid_fields"
            logger.warning(
                "Scenario generation rejected attempt=%d/%d reason=%s prompt=%s",
                attempt, MAX_ATTEMPTS, reason, PROMPT_VERSION,
            )
        raise InvalidModelOutput(feedback or "Invalid model output", reason=reason)

    def _build(self, text: str, request: GenerateRequest) -> GeneratedFeature:
        gherkin = extract_feature_block(text)
        try:
            document = Parser().parse(gherkin)
        except Exception as exc:
            raise InvalidModelOutput(f"Invalid Gherkin syntax: {exc}", reason="invalid_syntax") from exc
        children = (document.get("feature") or {}).get("children", [])
        if not children:
            raise InvalidModelOutput("No scenarios found", reason="missing_scenarios")
        if len(children) > 6:
            raise InvalidModelOutput("Too many scenarios", reason="too_many_scenarios")
        scenarios = [self._build_scenario(ch.get("scenario", {}), request) for ch in children]
        seen = set()
        for sc in scenarios:
            key = sc.name.casefold()
            if key in seen:
                raise InvalidModelOutput(f"Duplicate scenario name: {sc.name}", reason="duplicate_scenario")
            seen.add(key)
        return GeneratedFeature(
            feature_name=(document["feature"].get("name") or "").strip(),
            scenarios=scenarios,
            warnings=[],
        )

    def _build_scenario(self, node: dict, request: GenerateRequest) -> Scenario:
        name = (node.get("name") or "").strip()
        if not name:
            raise InvalidModelOutput("Empty scenario name", reason="empty_scenario_name")
        tags = [t.get("name", "") for t in node.get("tags", [])]
        kind = next((t[1:] for t in tags if t[1:] in KINDS), "positive")
        ids = sorted({int(m.group(1)) for t in tags if (m := GUI_TAG.match(t))})
        if any(i < 1 or i > len(request.gui_elements) for i in ids):
            raise InvalidModelOutput(
                f"Unknown GUI element reference in scenario: {name}", reason="unknown_gui_id"
            )
        if not ids:
            ids = self._detect_ids(node.get("steps", []), request.gui_elements)
        if not ids:
            raise InvalidModelOutput(
                f"Scenario has no GUI element reference: {name}", reason="missing_gui_reference"
            )
        groups = {"given": [], "when": [], "then": []}
        paths = requested_paths(request.user_story, request.free_scenario)
        ordered_steps = []
        phase = ""
        for step in node.get("steps", []):
            text = normalize_step((step.get("text") or "").strip())
            if not text:
                raise InvalidModelOutput(f"Empty step in scenario: {name}", reason="empty_step")
            keyword = step["keyword"].strip()
            if not phase and keyword != "Given":
                raise InvalidModelOutput(
                    f"First step must be Given in scenario: {name}", reason="missing_initial_given"
                )
            if keyword == "Then" and phase == "given":
                raise InvalidModelOutput(
                    f"Then must follow When in scenario: {name}", reason="then_before_when"
                )
            if keyword not in ("Given", "When", "Then", "And"):
                raise InvalidModelOutput(f"Unsupported step keyword: {keyword}", reason="unsupported_keyword")
            parsed = parse_step(text)
            if parsed is None:
                raise InvalidModelOutput(
                    f"Step is not in the supported vocabulary: {text}", reason="unsupported_step"
                )
            action, arguments = parsed
            if action == "open" and ordered_steps and arguments[0] not in paths:
                raise InvalidModelOutput(
                    "Extra navigation was not requested. Use the specified clicks in order "
                    "instead of guessing a path or collection ID.",
                    reason="unrequested_navigation",
                )
            # After the first action a known step cannot restart the Given
            # section. Keep its position and infer only the transition.
            if keyword in ("Given", "And") and phase in ("when", "then"):
                target_phase = "then" if action in ALLOWED_BY_PHASE["then"] else "when"
                keyword = "And" if target_phase == phase else target_phase.title()
            if keyword != "And":
                phase = keyword.lower()
            if action not in ALLOWED_BY_PHASE[phase]:
                raise InvalidModelOutput(
                    f'Step "{text}" is not allowed in {phase}', reason="wrong_step_phase"
                )

            groups[phase].append(text)
            ordered_steps.append((keyword, text))
        if not all(groups.values()):
            raise InvalidModelOutput(f"Scenario missing Given/When/Then: {name}", reason="missing_phase")
        if flow := explicit_visibility_flow(request.free_scenario):
            actions, targets = flow
            expected = sorted(f'I see "{target}"' for target in targets)
            steps = [text for _, text in ordered_steps]
            if steps[:len(actions)] != actions or sorted(steps[len(actions):]) != expected:
                raise InvalidModelOutput(
                    "Use one phase. Complete all actions first, then check only the requested "
                    "visible texts once each. Do not add intermediate assertions.",
                    reason="unexpected_assertions",
                )
        scenario = Scenario(name=name, kind=kind, gui_element_ids=ids, **groups)
        scenario._ordered_steps = ordered_steps
        return scenario

    @staticmethod
    def _detect_ids(steps: list, elements: list[str]) -> list[int]:
        """Fallback bila model lupa tag @gui-N: cocokkan substring
        case-insensitive. Coverage otoritatif tetap dihitung backend."""
        joined = " ".join(s.get("text", "") for s in steps).casefold()
        return [i for i, e in enumerate(elements, start=1) if e.casefold() in joined]
