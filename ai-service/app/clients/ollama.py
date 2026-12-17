import httpx

from app.clients.base import InvalidModelOutput, ModelUnavailable
from app.core.config import Settings
from app.schemas.generate import GenerateRequest
from app.services.prompts import build_messages
from app.services.structured_retry import retry_gherkin, retry_messages, retry_schema


class OllamaClient:
    """Transport Ollama lokal (/api/chat), mode teks Gherkin.

    Tanpa API key, tanpa kuota, tanpa flaky jaringan: deterministik penuh
    untuk demo dan pengembangan. Kontrak keluarannya (str) identik dengan
    OpenRouterClient sehingga ScenarioGenerator tidak tahu bedanya.
    """

    def __init__(self, client: httpx.AsyncClient, settings: Settings):
        self.client = client
        self.settings = settings
        self.last_model: str = settings.ollama_model
        self.last_usage: dict = {}

    async def generate(
        self, request: GenerateRequest, feedback: str | None = None
    ) -> str:
        payload = {
            "model": self.settings.ollama_model,
            "messages": retry_messages(request, feedback) if feedback else build_messages(request),
            "stream": False,
            "think": self.settings.ollama_think,
            "options": {
                "temperature": 0,
                "num_predict": self.settings.ollama_num_predict,
                "num_ctx": self.settings.ollama_num_ctx,
            },
        }
        if feedback:
            payload["format"] = retry_schema(request)
        try:
            response = await self.client.post(
                self.settings.ollama_url + "/api/chat", json=payload
            )
        except httpx.TimeoutException:
            raise
        except httpx.HTTPError as exc:
            raise ModelUnavailable() from exc

        if response.status_code != 200:
            raise ModelUnavailable(f"Ollama error {response.status_code}")
        try:
            payload = response.json()
            content = payload["message"]["content"]
            if payload.get("done_reason") == "length":
                raise InvalidModelOutput(
                    "Response truncated by token limit; return a shorter complete feature",
                    reason="token_limit",
                )
            if not isinstance(content, str) or not content.strip():
                raise InvalidModelOutput("Empty model response", reason="empty_response")
            if payload.get("done") is not True:
                raise InvalidModelOutput("Ollama response was incomplete", reason="incomplete_response")
            self.last_model = str(payload.get("model") or self.settings.ollama_model)
            return retry_gherkin(content) if feedback else content
        except (ValueError, KeyError, TypeError) as exc:
            raise InvalidModelOutput("Unreadable model response", reason="unreadable_response") from exc
