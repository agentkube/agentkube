import base64
import unittest

from orchestrator.services.byok import get_provider_for_model
from tests.fakes import clear_environment, use_settings


def encoded(key):
    return base64.b64encode(key.encode()).decode()


class ChooseProviderTest(unittest.TestCase):
    """Which company a model's requests go to, and with whose key."""

    def setUp(self):
        clear_environment(self)

    def test_model_goes_to_the_provider_in_its_name(self):
        use_settings(self, {"models": {"providers": {
            "openai": {"enabled": True, "apiKey": encoded("openai-key")},
            "anthropic": {"enabled": True, "apiKey": encoded("anthropic-key")},
        }}})
        for name, model, key, address in (
            ("openai/gpt-4o", "gpt-4o", "openai-key", "https://api.openai.com/v1"),
            ("anthropic/claude-sonnet", "claude-sonnet", "anthropic-key", "https://api.anthropic.com/v1"),
            ("OpenAI/gpt-4o", "gpt-4o", "openai-key", "https://api.openai.com/v1"),
        ):
            with self.subTest(name=name):
                provider = get_provider_for_model(name)
                self.assertEqual((provider.model_name, provider.api_key, provider.base_url), (model, key, address))
                self.assertTrue(provider.validate())

    def test_openrouter_keeps_the_name_of_the_company_behind_it(self):
        use_settings(self, {"models": {"providers": {"openrouter": {"enabled": True, "apiKey": encoded("router-key")}}}})
        provider = get_provider_for_model("openrouter/openai/gpt-4o")
        self.assertEqual(provider.provider_id, "openrouter")
        self.assertEqual(provider.model_name, "openai/gpt-4o")
        self.assertEqual(provider.api_key, "router-key")

    def test_one_providers_key_is_never_used_for_another(self):
        use_settings(self, {"models": {"providers": {"openai": {"enabled": True, "apiKey": encoded("openai-key")}}}})
        provider = get_provider_for_model("anthropic/claude-sonnet")
        self.assertEqual(provider.api_key, "")
        self.assertFalse(provider.validate())

    def test_your_own_address_replaces_the_usual_one(self):
        use_settings(self, {"models": {"providers": {
            "openai": {"enabled": True, "apiKey": encoded("k"), "baseUrl": "https://ai.example.com/v1"},
        }}})
        self.assertEqual(get_provider_for_model("openai/gpt-4o").base_url, "https://ai.example.com/v1")

    def test_models_on_this_computer_need_no_key(self):
        use_settings(self, {"models": {"providers": {"vllm": {"enabled": True, "endpoint": "http://10.0.0.5:8000/v1"}}}})
        ollama, vllm = get_provider_for_model("ollama/llama3"), get_provider_for_model("vllm/mistral")
        self.assertEqual(ollama.base_url, "http://127.0.0.1:11434/v1")
        self.assertEqual(vllm.base_url, "http://10.0.0.5:8000/v1")
        for provider in (ollama, vllm):
            self.assertTrue(provider.is_local_provider)
            self.assertTrue(provider.validate())

    def test_model_with_no_provider_uses_the_one_given(self):
        use_settings(self, {"models": {"providers": {"groq": {"enabled": True, "apiKey": encoded("groq-key")}}}})
        self.assertEqual(get_provider_for_model("llama-3", provider="groq").api_key, "groq-key")
        self.assertFalse(get_provider_for_model("llama-3").validate())

    def test_unknown_provider_with_an_address_can_be_used(self):
        use_settings(self, {"models": {"providers": {
            "my-company": {"enabled": True, "apiKey": encoded("k"), "baseUrl": "https://ai.example.com/v1"},
        }}})
        self.assertTrue(get_provider_for_model("my-company/model-1").validate())
        self.assertFalse(get_provider_for_model("another-company/model-1").validate())


class ProviderSettingsTest(unittest.TestCase):
    def setUp(self):
        clear_environment(self)

    def test_settings_from_an_older_version_still_work(self):
        settings = use_settings(self, {"models": {"externalProviderSettings": {
            "openai": {"enabled": True, "apiKey": encoded("old-key"), "baseUrl": "https://old.example.com"},
        }}})
        self.assertTrue(settings.is_provider_enabled("openai"))
        self.assertEqual(settings.get_provider_api_key("openai"), "old-key")
        self.assertEqual(settings.get_provider_base_url("openai"), "https://old.example.com")

    def test_saved_key_wins_over_the_environment(self):
        clear_environment(self, OPENAI_API_KEY="from-environment", GROQ_API_KEY="from-environment")
        settings = use_settings(self, {"models": {"providers": {"openai": {"enabled": True, "apiKey": encoded("saved")}}}})
        self.assertEqual(settings.get_provider_api_key("openai"), "saved")
        self.assertEqual(settings.get_provider_api_key("groq"), "from-environment")
        self.assertTrue(settings.is_provider_enabled("groq"))

    def test_provider_needs_to_be_switched_on_and_have_a_key(self):
        settings = use_settings(self, {"models": {"providers": {
            "openai": {"enabled": False, "apiKey": encoded("k")},
            "anthropic": {"enabled": True, "apiKey": ""},
            "ollama": {"enabled": True},
        }}})
        self.assertFalse(settings.is_provider_enabled("openai"))
        self.assertFalse(settings.is_provider_enabled("anthropic"))
        self.assertFalse(settings.is_provider_enabled("google"))
        self.assertTrue(settings.is_provider_enabled("ollama"))

    def test_connecting_and_disconnecting_leaves_other_providers_alone(self):
        settings = use_settings(self, {"models": {
            "currentModel": "openai/gpt-4o",
            "providers": {"openai": {"enabled": True, "apiKey": encoded("openai-key")}},
        }})

        self.assertTrue(settings.connect_provider("anthropic", "anthropic-key"))
        self.assertEqual(settings.get_provider_api_key("anthropic"), "anthropic-key")
        self.assertTrue(settings.is_provider_enabled("anthropic"))

        self.assertTrue(settings.disconnect_provider("anthropic"))
        self.assertIsNone(settings.get_provider_api_key("anthropic"))
        self.assertFalse(settings.is_provider_enabled("anthropic"))

        self.assertEqual(settings.get_provider_api_key("openai"), "openai-key")
        self.assertEqual(settings.DEFAULT_MODEL, "openai/gpt-4o")
