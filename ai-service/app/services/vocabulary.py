"""Fixed step vocabulary shared by the generator and the end-to-end runner.

Gherkin steps must match one of these forms so the backend can execute them
without a manual mapping step.
"""

import re

STEP_PATTERNS = (
    ("open", re.compile(r'^I open "([^"]+)"$')),
    ("fill", re.compile(r'^I fill "([^"]+)" with "([^"]*)"$')),
    ("press_enter", re.compile(r'^I press Enter in "([^"]+)"$')),
    ("click", re.compile(r'^I click "([^"]+)"$')),
    # Dropdown (<select>): option first, then the dropdown label (Mink style).
    ("select", re.compile(r'^I select "([^"]+)" from "([^"]+)"$')),
    ("check", re.compile(r'^I check "([^"]+)"$')),
    ("uncheck", re.compile(r'^I uncheck "([^"]+)"$')),
    ("assert_text", re.compile(r'^I see "([^"]+)"$')),
    ("assert_url", re.compile(r'^the URL contains "([^"]+)"$')),
)

ALLOWED_BY_PHASE = {
    "given": {"open"},
    "when": {"open", "fill", "click", "press_enter", "select", "check", "uncheck"},
    "then": {"assert_text", "assert_url"},
}


def requested_paths(user_story: str, free_scenario: str) -> list[str]:
    """Keep path parameters and query strings intact, including repeated visits."""
    paths = re.findall(r"""(?<![\w/])/(?!/)[^\s"'`]*""", user_story + "\n" + free_scenario)
    return [path.rstrip(".,;:!?)") for path in paths]


def explicit_visibility_flow(free_scenario: str) -> tuple[list[str], list[str]] | None:
    """Read literal action lists ending with a single visibility instruction.

    If any instruction is ambiguous or contains an intermediate check, leave
    the whole flow to the model. Never infer partial constraints from prose.
    """
    instructions = re.split(r'\.\s+', free_scenario.strip().removesuffix("."))
    if re.fullmatch(r'Create one positive scenario(?: for [^."\n]+)?', instructions[0], re.I):
        instructions.pop(0)
    if len(instructions) < 3:
        return None
    start = re.fullmatch(r'Open ("/[^"\n]*")', instructions[0], re.I)
    end = re.fullmatch(
        r'Verify (?:that )?("[^"\n]+"(?: and "[^"\n]+")*) (?:is|are) visible', instructions[-1], re.I
    )
    if not start or not end:
        return None
    actions = [f"I open {start[1]}"]
    for instruction in instructions[1:-1]:
        if click := re.fullmatch(r'Click ("[^"\n]+")', instruction, re.I):
            actions.append(f"I click {click[1]}")
        elif enter := re.fullmatch(r'Press Enter in ("[^"\n]+")', instruction, re.I):
            actions.append(f"I press Enter in {enter[1]}")
        elif re.fullmatch(r'Fill "[^"\n]+" with "[^"\n]*"(?: and "[^"\n]+" with "[^"\n]*")*', instruction, re.I):
            for label, value in re.findall(r'"([^"\n]+)" with "([^"\n]*)"', instruction, re.I):
                actions.append(f'I fill "{label}" with "{value}"')
        else:
            return None
    return actions, re.findall(r'"([^"]+)"', end[1])


# Models often write dropdown steps in the shape of "I fill": label first,
# value after "with". Rewrite that to the canonical select form.
SELECT_WITH_ALIAS = re.compile(r'^I select "([^"]+)" with "([^"]+)"$')
ENTER_ON_ALIAS = re.compile(r'^I press Enter on "([^"]+)"$')


def normalize_step(text: str) -> str:
    """Rewrite known step aliases to their canonical vocabulary form."""
    match = SELECT_WITH_ALIAS.match(text.strip())
    if match:
        label, option = match.groups()
        return f'I select "{option}" from "{label}"'
    match = ENTER_ON_ALIAS.fullmatch(text.strip())
    if match:
        return f'I press Enter in "{match.group(1)}"'
    return text


def parse_step(text: str) -> tuple[str, tuple[str, ...]] | None:
    """Return (action, captured groups) when the step is in the vocabulary."""
    for action, pattern in STEP_PATTERNS:
        match = pattern.match(text.strip())
        if match:
            return action, match.groups()
    return None
