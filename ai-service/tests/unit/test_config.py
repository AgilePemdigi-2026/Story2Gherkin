import pytest

from app.core import config

pytestmark = pytest.mark.unit

SERVICE_KEY = "test-only-internal-service-key-123456789"
ENV_NAMES = (
    "LLM_PROVIDER", "LLM_BASE_URL", "LLM_MODEL", "LLM_TIMEOUT_SECONDS", "AI_SERVICE_KEY",
    "OLLAMA_URL", "OLLAMA_MODEL", "OLLAMA_NUM_CTX", "OLLAMA_NUM_PREDICT", "OLLAMA_THINK",
    "OPENROUTER_BASE_URL", "OPENROUTER_API_KEY", "OPENROUTER_MODEL", "OPENROUTER_FALLBACKS",
    "OPENROUTER_MAX_TOKENS", "OPENROUTER_REASONING_EFFORT", "OPENROUTER_PROVIDER_ORDER",
    "OPENROUTER_TIMEOUT_SECONDS",
)


@pytest.fixture
def clean_env(monkeypatch):
    """Isolate from the developer's ai-service/.env and shell environment."""
    monkeypatch.setattr(config, "load_dotenv", lambda *args, **kwargs: None)
    for name in ENV_NAMES:
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("AI_SERVICE_KEY", SERVICE_KEY)
    monkeypatch.setenv("OLLAMA_MODEL", "fixture-model:1b")
    return monkeypatch


@pytest.fixture
def openrouter_env(clean_env):
    clean_env.setenv("LLM_PROVIDER", "openrouter")
    clean_env.setenv("OPENROUTER_API_KEY", "test-only-openrouter-api-key-123456789")
    clean_env.setenv("OPENROUTER_MODEL", "vendor/fixture-model:free")
    return clean_env


def test_ollama_is_the_default_provider(clean_env):
    settings = config.Settings.from_env()
    assert settings.provider == "ollama"
    assert settings.ollama_url == "http://127.0.0.1:11434"
    assert settings.ollama_model == "fixture-model:1b"
    assert settings.ollama_num_ctx == 4096
    assert settings.ollama_num_predict == 2048
    assert settings.ollama_think is False
    assert settings.timeout_seconds == 120
    assert settings.service_key == SERVICE_KEY


@pytest.mark.parametrize("value,expected", [
    ("true", True), (" TRUE ", True), ("1", True), ("yes", True), ("on", True),
    ("false", False), ("0", False), ("no", False), ("off", False), ("", False),
])
def test_ollama_think_values(clean_env, value, expected):
    clean_env.setenv("OLLAMA_THINK", value)
    assert config.Settings.from_env().ollama_think is expected


def test_invalid_ollama_think_rejected(clean_env):
    clean_env.setenv("OLLAMA_THINK", "maybe")
    with pytest.raises(ValueError, match="OLLAMA_THINK"):
        config.Settings.from_env()


def test_ollama_values_are_normalized(clean_env):
    clean_env.setenv("LLM_PROVIDER", "  OLLAMA ")
    clean_env.setenv("OLLAMA_URL", "http://ollama.internal:11434/")
    clean_env.setenv("OLLAMA_MODEL", "  qwen2.5:3b  ")
    clean_env.setenv("OLLAMA_NUM_CTX", "8192")
    clean_env.setenv("OLLAMA_NUM_PREDICT", "4096")
    clean_env.setenv("LLM_TIMEOUT_SECONDS", "20")
    settings = config.Settings.from_env()
    assert settings.provider == "ollama"
    assert settings.ollama_url == "http://ollama.internal:11434"
    assert settings.ollama_model == "qwen2.5:3b"
    assert (settings.ollama_num_ctx, settings.ollama_num_predict) == (8192, 4096)
    assert settings.timeout_seconds == 20


def test_legacy_llm_variables_are_still_accepted(clean_env):
    clean_env.delenv("OLLAMA_MODEL")
    clean_env.setenv("LLM_BASE_URL", "http://legacy-host:11434/v1")
    clean_env.setenv("LLM_MODEL", "legacy-model")
    clean_env.setenv("OPENROUTER_TIMEOUT_SECONDS", "45")
    settings = config.Settings.from_env()
    assert settings.ollama_url == "http://legacy-host:11434"
    assert settings.ollama_model == "legacy-model"
    assert settings.timeout_seconds == 45


@pytest.mark.parametrize("secret", ["", "short", " " * 40, "REPLACE_WITH_A_RANDOM_SECRET_AT_LEAST_32_CHARACTERS"])
def test_invalid_service_secret_rejected(clean_env, secret):
    clean_env.setenv("AI_SERVICE_KEY", secret)
    with pytest.raises(ValueError, match="AI_SERVICE_KEY"):
        config.Settings.from_env()


@pytest.mark.parametrize("value", ["0", "301", "nan", "inf", "not-a-number"])
def test_invalid_timeout_rejected(clean_env, value):
    clean_env.setenv("LLM_TIMEOUT_SECONDS", value)
    with pytest.raises(ValueError):
        config.Settings.from_env()


def test_ollama_model_is_required(clean_env):
    clean_env.delenv("OLLAMA_MODEL")
    with pytest.raises(ValueError, match="OLLAMA_MODEL"):
        config.Settings.from_env()


@pytest.mark.parametrize("url", ["ftp://ollama:11434", "ollama:11434", "http://"])
def test_invalid_ollama_url_rejected(clean_env, url):
    clean_env.setenv("OLLAMA_URL", url)
    with pytest.raises(ValueError, match="OLLAMA_URL"):
        config.Settings.from_env()


@pytest.mark.parametrize("name,value", [
    ("OLLAMA_NUM_CTX", "511"), ("OLLAMA_NUM_PREDICT", "0"),
    ("OLLAMA_NUM_CTX", "not-an-integer"), ("OLLAMA_NUM_PREDICT", "not-an-integer"),
])
def test_invalid_ollama_token_budget_rejected(clean_env, name, value):
    clean_env.setenv(name, value)
    with pytest.raises(ValueError):
        config.Settings.from_env()


def test_unknown_provider_rejected(clean_env):
    clean_env.setenv("LLM_PROVIDER", "unsupported")
    with pytest.raises(ValueError, match="LLM_PROVIDER"):
        config.Settings.from_env()


def test_openrouter_values_are_normalized(openrouter_env):
    openrouter_env.setenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1/")
    openrouter_env.setenv("OPENROUTER_MODEL", "  vendor/fixture-model:free  ")
    openrouter_env.setenv("OPENROUTER_FALLBACKS", " vendor/a:free , ,vendor/b:free ")
    openrouter_env.setenv("OPENROUTER_PROVIDER_ORDER", "alpha, beta")
    openrouter_env.setenv("OPENROUTER_REASONING_EFFORT", " LOW ")
    openrouter_env.setenv("OPENROUTER_MAX_TOKENS", "2048")
    settings = config.Settings.from_env()
    assert settings.provider == "openrouter"
    assert settings.base_url == "https://openrouter.ai/api/v1"
    assert settings.model == "vendor/fixture-model:free"
    assert settings.fallbacks == ("vendor/a:free", "vendor/b:free")
    assert settings.provider_order == ("alpha", "beta")
    assert settings.reasoning_effort == "low"
    assert settings.max_tokens == 2048


def test_openrouter_does_not_require_ollama_model(openrouter_env):
    openrouter_env.delenv("OLLAMA_MODEL")
    assert config.Settings.from_env().model == "vendor/fixture-model:free"


def test_ollama_does_not_require_openrouter_key(clean_env):
    assert config.Settings.from_env().api_key == ""


@pytest.mark.parametrize("secret", ["", "REPLACE_WITH_YOUR_OPENROUTER_KEY"])
def test_invalid_openrouter_key_rejected(openrouter_env, secret):
    openrouter_env.setenv("OPENROUTER_API_KEY", secret)
    with pytest.raises(ValueError, match="OPENROUTER_API_KEY"):
        config.Settings.from_env()


def test_openrouter_model_is_required(openrouter_env):
    openrouter_env.setenv("OPENROUTER_MODEL", "   ")
    with pytest.raises(ValueError, match="OPENROUTER_MODEL"):
        config.Settings.from_env()


@pytest.mark.parametrize("url", [
    "ftp://openrouter.ai/api/v1",
    "https://user:password@openrouter.ai/api/v1",
    "https://openrouter.ai/api/v1?debug=1",
    "https://openrouter.ai/api/v1#fragment",
])
def test_invalid_openrouter_base_url_rejected(openrouter_env, url):
    openrouter_env.setenv("OPENROUTER_BASE_URL", url)
    with pytest.raises(ValueError, match="OPENROUTER_BASE_URL"):
        config.Settings.from_env()


def test_openrouter_token_budget_too_small_rejected(openrouter_env):
    openrouter_env.setenv("OPENROUTER_MAX_TOKENS", "511")
    with pytest.raises(ValueError, match="OPENROUTER_MAX_TOKENS"):
        config.Settings.from_env()


def test_invalid_reasoning_effort_rejected(openrouter_env):
    openrouter_env.setenv("OPENROUTER_REASONING_EFFORT", "extreme")
    with pytest.raises(ValueError, match="OPENROUTER_REASONING_EFFORT"):
        config.Settings.from_env()
