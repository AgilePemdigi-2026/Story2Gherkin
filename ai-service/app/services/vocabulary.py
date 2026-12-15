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


# Models often write dropdown steps in the shape of "I fill": label first,
# value after "with". Rewrite that to the canonical select form.
SELECT_WITH_ALIAS = re.compile(r'^I select "([^"]+)" with "([^"]+)"$')


def normalize_step(text: str) -> str:
    """Rewrite known step aliases to their canonical vocabulary form."""
    match = SELECT_WITH_ALIAS.match(text.strip())
    if match:
        label, option = match.groups()
        return f'I select "{option}" from "{label}"'
    return text


def parse_step(text: str) -> tuple[str, tuple[str, ...]] | None:
    """Return (action, captured groups) when the step is in the vocabulary."""
    for action, pattern in STEP_PATTERNS:
        match = pattern.match(text.strip())
        if match:
            return action, match.groups()
    return None
