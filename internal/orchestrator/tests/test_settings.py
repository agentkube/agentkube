import json
import platform
import unittest
from pathlib import Path
from unittest.mock import patch

from config.config import ConfigManager
from config.setup import setup_config_directory
from tests.fakes import clear_environment, open_settings, temporary_folder


class LoadSettingsTest(unittest.TestCase):
    def setUp(self):
        clear_environment(self)
        self.home = temporary_folder(self)

    def assert_defaults(self, settings):
        self.assertEqual(settings.get_settings(), {})
        self.assertEqual(settings.DEFAULT_MODEL, "openai/gpt-4o-mini")
        self.assertTrue(settings.streaming)
        self.assertEqual(settings.temperature, 0.7)
        self.assertEqual(settings.get_deny_list(), [])

    def test_no_settings_file_means_defaults(self):
        self.assert_defaults(open_settings(self.home))

    def test_damaged_settings_file_means_defaults(self):
        for text in ("", "{", "not json"):
            with self.subTest(text=text):
                self.assert_defaults(open_settings(self.home, text))

    def test_saved_choices_are_used(self):
        settings = open_settings(self.home, {
            "models": {"currentModel": "anthropic/claude", "settings": {"streaming": False, "temperature": 0.1}},
            "agents": {"denyList": ["delete"]},
        })
        self.assertEqual(settings.DEFAULT_MODEL, "anthropic/claude")
        self.assertFalse(settings.streaming)
        self.assertEqual(settings.temperature, 0.1)
        self.assertEqual(settings.get_deny_list(), ["delete"])

    def test_environment_wins_over_the_saved_model(self):
        clear_environment(self, DEFAULT_MODEL="groq/llama")
        settings = open_settings(self.home, {"models": {"currentModel": "anthropic/claude"}})
        self.assertEqual(settings.DEFAULT_MODEL, "groq/llama")

    def test_each_agent_can_have_its_own_model(self):
        chosen = {"provider": "openai", "model": "gpt-4o"}
        settings = open_settings(self.home, {"agentModelMapping": {"chat": chosen}})
        self.assertEqual(settings.get_agent_model_config("chat"), chosen)
        self.assertEqual(settings.get_agent_model_config("logAnalyzer"), {"provider": "default", "model": ""})

    def test_cluster_settings_that_are_empty_or_damaged_are_ignored(self):
        for text in ("", "   \n", "clusters: [unclosed"):
            with self.subTest(text=text):
                folder = self.home / ".agentkube"
                folder.mkdir(exist_ok=True)
                (folder / "additionalConfig.yaml").write_text(text, encoding="utf-8")
                self.assertEqual(open_settings(self.home).get_additional_config(), {})


class ChangeSettingsTest(unittest.TestCase):
    def setUp(self):
        clear_environment(self)
        self.home = temporary_folder(self)
        self.settings = open_settings(self.home, {
            "general": {"language": "en", "autoUpdate": True},
            "models": {"currentModel": "openai/gpt-4o"},
        })

    def test_a_change_keeps_everything_else_and_lasts(self):
        self.assertTrue(self.settings.update_settings({"general": {"autoUpdate": False}}))

        expected = {
            "general": {"language": "en", "autoUpdate": False},
            "models": {"currentModel": "openai/gpt-4o"},
        }
        self.assertEqual(self.settings.get_settings(), expected)
        self.assertEqual(open_settings(self.home).get_settings(), expected)

    def test_a_new_model_is_used_at_once(self):
        self.settings.update_settings({"models": {"currentModel": "google/gemini"}})
        self.assertEqual(self.settings.DEFAULT_MODEL, "google/gemini")

    def test_a_change_made_outside_the_app_is_picked_up(self):
        self.settings.settings_path.write_text('{"models": {"currentModel": "groq/llama"}}', encoding="utf-8")
        self.settings._handle_file_changes([(1, str(self.settings.settings_path))])
        self.assertEqual(self.settings.DEFAULT_MODEL, "groq/llama")

    def test_a_half_written_file_does_not_wipe_settings_in_use(self):
        self.settings.settings_path.write_text('{"models": {"curr', encoding="utf-8")
        self.settings._handle_file_changes([(1, str(self.settings.settings_path))])
        self.assertEqual(self.settings.DEFAULT_MODEL, "openai/gpt-4o")
        self.assertEqual(self.settings.get_settings()["general"]["language"], "en")

    def test_rules_are_empty_until_written_and_then_last(self):
        for read, write in (
            ("get_user_rules", "update_user_rules"),
            ("get_cluster_rules", "update_cluster_rules"),
            ("get_kubeignore", "update_kubeignore"),
        ):
            with self.subTest(read=read):
                self.assertEqual(getattr(self.settings, read)(), "")
                self.assertTrue(getattr(self.settings, write)("Be brief.\nUse UK English.\n"))
                self.assertEqual(getattr(open_settings(self.home), read)(), "Be brief.\nUse UK English.\n")


class MergeTest(unittest.TestCase):
    def test_new_values_win_and_the_rest_stays(self):
        old = {"a": {"b": {"c": 1, "d": 2}}, "list": [1, 2, 3], "kept": "yes", "text": "old"}
        new = {"a": {"b": {"c": 9}, "e": 5}, "list": [4], "text": {"now": "a dictionary"}}
        self.assertEqual(ConfigManager.deep_merge(old, new), {
            "a": {"b": {"c": 9, "d": 2}, "e": 5},
            "list": [4],
            "kept": "yes",
            "text": {"now": "a dictionary"},
        })

    def test_false_zero_and_empty_are_real_values(self):
        merged = ConfigManager.deep_merge({"a": True, "b": 1, "c": "x", "d": [1]}, {"a": False, "b": 0, "c": "", "d": []})
        self.assertEqual(merged, {"a": False, "b": 0, "c": "", "d": []})

    def test_merging_leaves_the_originals_alone(self):
        old, new = {"a": {"b": 1}}, {"a": {"c": 2}}
        ConfigManager.deep_merge(old, new)
        self.assertEqual((old, new), ({"a": {"b": 1}}, {"a": {"c": 2}}))


class FirstRunTest(unittest.TestCase):
    def setUp(self):
        clear_environment(self)
        self.home = temporary_folder(self)
        home = patch.object(Path, "home", return_value=self.home)
        home.start()
        self.addCleanup(home.stop)

    def saved(self):
        return json.loads((self.home / ".agentkube" / "settings.json").read_text(encoding="utf-8"))

    def test_first_run_creates_settings_the_app_can_read(self):
        setup_config_directory()
        settings = open_settings(self.home)
        self.assertEqual(settings.DEFAULT_MODEL, "openai/gpt-4o-mini")
        self.assertFalse(settings.get_settings()["general"]["usageAnalytics"])
        self.assertEqual(self.saved()["kubeconfig"]["path"], str(self.home / ".kube" / "config"))

    def test_later_runs_keep_what_was_changed(self):
        setup_config_directory()
        open_settings(self.home).update_settings({"general": {"language": "si"}})
        (self.home / ".agentkube" / "rules" / "user_rules.md").write_text("Be brief.", encoding="utf-8")

        setup_config_directory()

        self.assertEqual(self.saved()["general"]["language"], "si")
        self.assertEqual(open_settings(self.home).get_user_rules(), "Be brief.")

    def test_kubeconfig_path_from_another_computer_is_replaced(self):
        windows = platform.system() == "Windows"
        other = r"C:\Users\someone-else\.kube\config" if windows else "/home/someone-else/.kube/config"
        open_settings(self.home, {"kubeconfig": {"path": other, "contextAutoRefresh": False}})

        setup_config_directory()

        self.assertEqual(self.saved()["kubeconfig"], {
            "path": str(self.home / ".kube" / "config"), "contextAutoRefresh": False,
        })

    def test_kubeconfig_path_that_exists_is_kept(self):
        mine = self.home / "clusters.yaml"
        mine.write_text("", encoding="utf-8")
        open_settings(self.home, {"kubeconfig": {"path": str(mine)}})

        setup_config_directory()

        self.assertEqual(self.saved()["kubeconfig"]["path"], str(mine))
