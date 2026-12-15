from app.services.vocabulary import ALLOWED_BY_PHASE, normalize_step, parse_step


def test_select_with_alias_is_rewritten():
    assert normalize_step('I select "Gender dropdown" with "<gender>"') == (
        'I select "<gender>" from "Gender dropdown"'
    )
    assert normalize_step('I click "Login"') == 'I click "Login"'


def test_accepts_supported_steps():
    assert parse_step('I open "/login"') == ("open", ("/login",))
    assert parse_step('I fill "Email" with "<email>"') == ("fill", ("Email", "<email>"))
    assert parse_step('I press Enter in "Name"') == ("press_enter", ("Name",))
    assert parse_step('I click "Masuk"') == ("click", ("Masuk",))
    assert parse_step('I see "Dashboard"') == ("assert_text", ("Dashboard",))
    assert parse_step('the URL contains "/dashboard"') == ("assert_url", ("/dashboard",))


def test_accepts_dropdown_and_checkbox_steps():
    assert parse_step('I select "Female" from "Gender dropdown"') == (
        "select", ("Female", "Gender dropdown"),
    )
    assert parse_step('I select "<gender>" from "Gender"') == ("select", ("<gender>", "Gender"))
    assert parse_step('I check "Terms checkbox"') == ("check", ("Terms checkbox",))
    assert parse_step('I uncheck "Newsletter checkbox"') == ("uncheck", ("Newsletter checkbox",))


def test_rejects_free_form_steps():
    assert parse_step("the user enters a valid email") is None
    assert parse_step("I open /login") is None
    assert parse_step('I select "Gender dropdown" with "<gender>"') is None


def test_phase_rules():
    assert ALLOWED_BY_PHASE["given"] == {"open"}
    assert ALLOWED_BY_PHASE["when"] == {"open", "fill", "click", "press_enter", "select", "check", "uncheck"}
    assert ALLOWED_BY_PHASE["then"] == {"assert_text", "assert_url"}
