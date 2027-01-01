import functools
import unittest
from unittest.mock import patch

import httpx

from orchestrator.services.models.llms import ModelService
from orchestrator.services.models.models_dev import CACHE_TTL_SECONDS, ModelsDevService
from tests.fakes import clear_environment, use_settings

CATALOGUE = {
    "openai": {"name": "OpenAI", "env": ["OPENAI_API_KEY"], "models": {
        "gpt-4o": {
            "name": "GPT-4o", "family": "gpt", "tool_call": True,
            "cost": {"input": 2.5, "output": 10}, "limit": {"context": 128000, "output": None},
        },
        "gpt-3": {"name": "GPT-3", "status": "deprecated"},
    }},
    "anthropic": {"name": "Anthropic", "models": {"claude": {"name": "Claude", "cost": None}}},
    "new-company": {"name": "New Company", "env": ["NEW_COMPANY_KEY"], "models": {"one": {}}},
    "broken": "not a provider",
}


class CatalogueTestCase(unittest.IsolatedAsyncioTestCase):
    """Takes the place of the models.dev website."""

    def setUp(self):
        clear_environment(self)
        self.visits = 0
        self.online = True
        ModelsDevService.invalidate_cache()
        self.addCleanup(ModelsDevService.invalidate_cache)
        client = functools.partial(httpx.AsyncClient, transport=httpx.MockTransport(self.answer))
        website = patch("orchestrator.services.models.models_dev.httpx.AsyncClient", client)
        website.start()
        self.addCleanup(website.stop)

    def answer(self, _request):
        self.visits += 1
        return httpx.Response(200, json=CATALOGUE) if self.online else httpx.Response(503)


class CatalogueTest(CatalogueTestCase):
    async def test_models_are_read_even_when_details_are_missing(self):
        model = (await ModelsDevService.get_model("openai", "gpt-4o")).to_dict()
        self.assertEqual(model["full_id"], "openai/gpt-4o")
        self.assertEqual(model["cost"]["output"], 10)
        self.assertEqual(model["limit"], {"context": 128000, "input": 0, "output": 0})

        bare = (await ModelsDevService.get_model("new-company", "one")).to_dict()
        self.assertEqual(bare["name"], "one")
        self.assertEqual(bare["modalities"], {"input": ["text"], "output": ["text"]})
        self.assertIsNone(await ModelsDevService.get_model("openai", "missing"))
        self.assertIsNone(await ModelsDevService.get_provider("broken"))

    async def test_catalogue_is_downloaded_once_an_hour(self):
        await ModelsDevService.get_catalog()
        await ModelsDevService.get_catalog()
        self.assertEqual(self.visits, 1)

        ModelsDevService._cache_time -= CACHE_TTL_SECONDS
        await ModelsDevService.get_catalog()
        self.assertEqual(self.visits, 2)

    async def test_last_catalogue_is_used_while_offline(self):
        before = await ModelsDevService.get_catalog()
        ModelsDevService._cache_time -= CACHE_TTL_SECONDS
        self.online = False
        self.assertEqual(await ModelsDevService.get_catalog(), before)

    async def test_offline_from_the_start_is_empty_then_recovers(self):
        self.online = False
        self.assertEqual(await ModelsDevService.get_catalog(), {})
        self.online = True
        self.assertIn("openai", await ModelsDevService.get_catalog())

    async def test_search_looks_at_names_families_and_providers(self):
        for query, found in (
            ("gpt-4", ["openai/gpt-4o"]),
            ("CLAUDE", ["anthropic/claude"]),
            ("openai", ["openai/gpt-4o", "openai/gpt-3"]),
            ("nothing like it", []),
        ):
            with self.subTest(query=query):
                self.assertEqual([model.full_id for model in await ModelsDevService.search_models(query)], found)


class EnabledModelsTest(CatalogueTestCase):
    async def enabled(self):
        return [model["full_id"] for model in await ModelService.list_enabled_models()]

    async def test_first_time_offers_every_current_model_of_connected_providers(self):
        clear_environment(self, OPENAI_API_KEY="k", NEW_COMPANY_KEY="k")
        settings = use_settings(self, {})
        self.assertEqual(await self.enabled(), ["new-company/one", "openai/gpt-4o"])
        self.assertEqual(settings.get_enabled_model_ids(), ["new-company/one", "openai/gpt-4o"])

    async def test_nothing_is_offered_before_a_provider_is_connected(self):
        settings = use_settings(self, {})
        self.assertEqual(await self.enabled(), [])
        settings.connect_provider("anthropic", "key")
        self.assertEqual(await self.enabled(), ["anthropic/claude"])

    async def test_switching_models_on_and_off_lasts(self):
        settings = use_settings(self, {"models": {"enabledModels": ["openai/gpt-4o"]}})

        await ModelService.enable_model("anthropic", "claude")
        await ModelService.enable_model("anthropic", "claude")
        self.assertEqual(await self.enabled(), ["anthropic/claude", "openai/gpt-4o"])

        await ModelService.disable_model("openai", "gpt-4o")
        self.assertEqual(settings.load_settings()["models"]["enabledModels"], ["anthropic/claude"])

    async def test_switching_off_the_last_model_leaves_none(self):
        clear_environment(self, OPENAI_API_KEY="k")
        use_settings(self, {"models": {"enabledModels": ["openai/gpt-4o"]}})
        await ModelService.disable_model("openai", "gpt-4o")
        self.assertEqual(await self.enabled(), [])

    async def test_your_own_model_is_listed_though_the_catalogue_does_not_know_it(self):
        use_settings(self, {"models": {"enabledModels": ["ollama/my-model:7b", "openai/gpt-4o"]}})
        models = {model["full_id"]: model for model in await ModelService.list_enabled_models()}
        self.assertEqual(models["ollama/my-model:7b"]["name"], "my-model:7b")
        self.assertEqual(models["openai/gpt-4o"]["name"], "GPT-4o")

    async def test_full_list_marks_what_is_switched_on(self):
        use_settings(self, {"models": {"enabledModels": ["openai/gpt-4o"]}})
        marked = {model["full_id"]: model["enabled"] for model in await ModelService.list_all_models()}
        self.assertEqual(marked, {
            "openai/gpt-4o": True, "openai/gpt-3": False, "anthropic/claude": False, "new-company/one": False,
        })

    async def test_providers_show_whether_they_are_connected(self):
        use_settings(self, {}).connect_provider("anthropic", "key")
        connected = {provider["id"]: provider["connected"] for provider in await ModelService.get_providers()}
        self.assertEqual(connected, {"openai": False, "anthropic": True, "new-company": False})
