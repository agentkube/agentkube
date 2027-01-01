import unittest
from datetime import datetime, timedelta

from orchestrator.services.conversation.conversation import ConversationService
from tests.fakes import memory_database

LONG_AGO = datetime(2026, 1, 1)


class ConversationsTest(unittest.TestCase):
    def setUp(self):
        sessions = memory_database(self)
        self.db = sessions()
        self.addCleanup(self.db.close)

    def conversation(self, title, age_in_days=0):
        made = ConversationService.create_conversation(self.db, title)
        made.updated_at = LONG_AGO - timedelta(days=age_in_days)
        self.db.commit()
        return made.id

    def titles(self, **page):
        return [found.title for found in ConversationService.list_conversations(self.db, **page)]

    def test_new_conversation_can_be_opened_again(self):
        made = ConversationService.create_conversation(self.db)
        self.assertEqual(made.title, "New Conversation")
        self.assertEqual(ConversationService.get_conversation(self.db, made.id).id, made.id)
        self.assertIsNone(ConversationService.get_conversation(self.db, "missing"))

    def test_list_shows_the_latest_first_a_page_at_a_time(self):
        self.conversation("oldest", age_in_days=3)
        self.conversation("newest", age_in_days=1)
        self.conversation("middle", age_in_days=2)
        self.assertEqual(self.titles(), ["newest", "middle", "oldest"])
        self.assertEqual(self.titles(limit=2), ["newest", "middle"])
        self.assertEqual(self.titles(skip=2, limit=2), ["oldest"])

    def test_new_message_moves_its_conversation_to_the_top(self):
        old = self.conversation("old", age_in_days=2)
        self.conversation("recent", age_in_days=1)
        ConversationService.add_message(self.db, old, "user", "Hello again")
        self.assertEqual(self.titles(), ["old", "recent"])

    def test_renaming_changes_only_that_conversation(self):
        first, _second = self.conversation("first"), self.conversation("second")
        self.assertEqual(ConversationService.update_conversation(self.db, first, "Renamed").title, "Renamed")
        self.assertCountEqual(self.titles(), ["Renamed", "second"])
        self.assertIsNone(ConversationService.update_conversation(self.db, "missing", "Renamed"))

    def test_deleted_conversation_is_gone_everywhere(self):
        deleted, _kept = self.conversation("deleted"), self.conversation("kept")
        ConversationService.add_message(self.db, deleted, "user", "Hello")

        self.assertTrue(ConversationService.delete_conversation(self.db, deleted))

        self.assertEqual(self.titles(), ["kept"])
        self.assertIsNone(ConversationService.get_conversation_with_messages(self.db, deleted))
        self.assertIsNone(ConversationService.update_conversation(self.db, deleted, "Back"))
        self.assertIsNone(ConversationService.add_message(self.db, deleted, "user", "Still there?"))
        self.assertFalse(ConversationService.delete_conversation(self.db, deleted))

    def test_messages_come_back_in_order_and_stay_in_their_conversation(self):
        first, second = self.conversation("first"), self.conversation("second")
        answer = ConversationService.add_message(
            self.db, first, "assistant", "It ran out of memory.", model="openai/gpt-4o", kubecontext="prod")
        question = ConversationService.add_message(self.db, first, "user", "Why did it restart?")
        ConversationService.add_message(self.db, second, "user", "Something else")
        question.created_at, answer.created_at = LONG_AGO, LONG_AGO + timedelta(seconds=1)
        self.db.commit()

        found = ConversationService.get_conversation_with_messages(self.db, first)

        self.assertEqual(found["conversation"]["message_count"], 2)
        self.assertEqual([(m["role"], m["content"]) for m in found["messages"]], [
            ("user", "Why did it restart?"), ("assistant", "It ran out of memory."),
        ])
        self.assertEqual((found["messages"][1]["model"], found["messages"][1]["kubecontext"]), ("openai/gpt-4o", "prod"))
