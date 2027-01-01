"""Stand-ins shared by the tests: settings, a database and an AI model."""

import json
import os
import tempfile
from datetime import datetime, timedelta
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import httpx
from openai import AsyncOpenAI
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool

from config.config import ConfigManager
from orchestrator.db.db import Base
from orchestrator.db.models import conversation, investigate, task  # noqa: F401, each adds its tables
from orchestrator.services.models.llms import PROVIDER_ENV_MAPPING


def temporary_folder(test) -> Path:
    folder = tempfile.TemporaryDirectory(prefix="agentkube-test-")
    test.addCleanup(folder.cleanup)
    return Path(folder.name)


def clear_environment(test, **values):
    """Hide AI keys and defaults set on this computer, then add some values."""
    environment = patch.dict(os.environ)
    environment.start()
    test.addCleanup(environment.stop)
    hidden = {"DEFAULT_MODEL", "LOG_LEVEL", "KUBECONFIG"}
    hidden.update(PROVIDER_ENV_MAPPING.values(), ConfigManager.PROVIDER_ENV_MAP.values())
    for name in hidden:
        os.environ.pop(name, None)
    os.environ.update(values)


def open_settings(home: Path, settings=None) -> ConfigManager:
    """Start the settings as the app does, for someone whose home folder is `home`."""
    folder = home / ".agentkube"
    folder.mkdir(exist_ok=True)
    if settings is not None:
        text = settings if isinstance(settings, str) else json.dumps(settings)
        (folder / "settings.json").write_text(text, encoding="utf-8")
    with patch.object(Path, "home", return_value=home), patch.object(ConfigManager, "_start_file_watcher"):
        return ConfigManager()


def use_settings(test, settings) -> ConfigManager:
    """Make the whole app use these settings for one test."""
    manager = open_settings(temporary_folder(test), settings)
    for name in ("config.config.config_manager", "orchestrator.services.models.llms.config_manager"):
        replaced = patch(name, manager)
        replaced.start()
        test.addCleanup(replaced.stop)
    return manager


def memory_database(test, *used_by):
    """An empty database that is gone when the test ends. Returns a session maker.

    Modules named in `used_by` use it in place of the app's own database.
    """
    engine = create_engine("sqlite://", connect_args={"check_same_thread": False}, poolclass=StaticPool)
    Base.metadata.create_all(engine)
    test.addCleanup(engine.dispose)
    sessions = sessionmaker(autocommit=False, autoflush=False, bind=engine)
    for module in used_by:
        replaced = patch(f"{module}.SessionLocal", sessions)
        replaced.start()
        test.addCleanup(replaced.stop)
    return sessions


class Clock:
    """Replaces the datetime module; every look at the clock is a second later."""

    def __init__(self):
        self.current = datetime(2026, 1, 2, 3, 4, 5)
        self.datetime = SimpleNamespace(now=self.now)

    def now(self):
        self.current += timedelta(seconds=1)
        return self.current


class FakeModel:
    """An AI company's server, without the network.

    `answer` is what the model says, as a list of pieces to stream. Use an
    httpx.Response instead to answer with an error. `requests` keeps what it
    was asked, and `client` takes the place of AsyncOpenAI.
    """

    def __init__(self, answer, usage=None):
        self.answer = answer
        self.usage = usage
        self.requests = []

    def client(self, **options):
        transport = httpx.MockTransport(self._respond)
        return AsyncOpenAI(**options, http_client=httpx.AsyncClient(transport=transport))

    def _respond(self, request):
        self.requests.append({
            "address": str(request.url), "key": request.headers["authorization"], **json.loads(request.content),
        })
        if isinstance(self.answer, httpx.Response):
            return self.answer
        pieces = [self._piece([{"index": 0, "delta": {"content": text}}]) for text in self.answer]
        pieces.append(self._piece([{"index": 0, "delta": {}, "finish_reason": "stop"}]))
        pieces.append(self._piece([], self.usage))
        lines = [f"data: {json.dumps(piece)}\n\n" for piece in pieces]
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, text="".join(lines) + "data: [DONE]\n\n")

    @staticmethod
    def _piece(choices, usage=None):
        return {
            "id": "answer", "object": "chat.completion.chunk", "created": 0, "model": "fake",
            "choices": choices, "usage": usage,
        }


async def collect(stream):
    return [item async for item in stream]
