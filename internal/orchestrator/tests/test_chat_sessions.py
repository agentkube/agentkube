import unittest
from unittest.mock import patch

from orchestrator.session import (
    ACTIVE_SESSIONS, SESSION_ABORT_SIGNALS, ReasoningPart, Session, SessionStatus, TextPart, TodoPart, ToolPart,
    cleanup_session_state, get_or_create_session,
)
from tests.fakes import Clock, temporary_folder


class ChatSessionsTest(unittest.TestCase):
    """Chats are kept as files, so they can be carried on after a restart."""

    def setUp(self):
        self.folder = temporary_folder(self)
        replaced = {
            "SESSION_STORAGE_DIR": self.folder / "session",
            "MESSAGE_STORAGE_DIR": self.folder / "message",
            "TODO_STORAGE_DIR": self.folder / "todo",
            "datetime": Clock(),
        }
        module = patch.multiple("orchestrator.session.session", **replaced)
        module.start()
        self.addCleanup(module.stop)

    def files(self):
        return [path for path in self.folder.rglob("*") if path.is_file()]

    def test_latest_used_chat_is_listed_first(self):
        first, second = Session.create("first"), Session.create("second")
        self.assertEqual([chat.title for chat in Session.list()], ["second", "first"])
        Session.add_message(first.id, "user", "Hello again")
        self.assertEqual([chat.title for chat in Session.list()], ["first", "second"])
        self.assertEqual([chat.id for chat in Session.list(limit=1)], [first.id])
        self.assertNotEqual(first.id, second.id)

    def test_changes_last_and_leave_the_rest_alone(self):
        chat = Session.create("Checkout", directory="/work", model="openai/gpt-4o")
        Session.update(chat.id, title="Checkout failing", status=SessionStatus.BUSY)
        saved = Session.get(chat.id)
        self.assertEqual((saved.title, saved.status), ("Checkout failing", SessionStatus.BUSY))
        self.assertEqual((saved.directory, saved.model), ("/work", "openai/gpt-4o"))
        self.assertIsNone(Session.update("missing", title="x"))

    def test_messages_come_back_in_order_with_every_part(self):
        chat = Session.create("Checkout")
        Session.add_message(chat.id, "user", "Why?")
        parts = [
            ReasoningPart(id="1", content="Look at pods. "),
            ToolPart(id="2", call_id="c", tool_name="list_pods", arguments={"namespace": "shop"}, state="completed", result="ok"),
            TodoPart(id="3", todo_id="t", content="Read logs", status="in_progress"),
            TextPart(id="4", content="Out of memory."),
        ]
        Session.add_message(chat.id, "assistant", "", parts=parts)

        question, answer = Session.get_messages(chat.id)
        self.assertEqual((question.role, question.content), ("user", "Why?"))
        self.assertEqual(answer.parts, parts)
        self.assertEqual(answer.content, "Look at pods. Out of memory.")
        self.assertEqual(Session.get(chat.id).message_count, 2)
        self.assertIsNone(Session.add_message("missing", "user", "Hello"))

    def test_answer_is_built_up_piece_by_piece(self):
        chat = Session.create("Checkout")
        answer = Session.create_message(chat.id, "assistant")
        Session.add_part(chat.id, answer.id, TextPart(id="text", content="Out "))
        Session.add_part(chat.id, answer.id, ToolPart(id="tool", tool_name="list_pods"))
        Session.append_to_text_part(chat.id, answer.id, "text", "of memory")
        Session.update_part(chat.id, answer.id, "tool", {"state": "completed", "result": "2 pods", "success": True})

        text, tool = Session.get_message(chat.id, answer.id).parts
        self.assertEqual(text.content, "Out of memory")
        self.assertEqual((tool.state, tool.result, tool.success), ("completed", "2 pods", True))

    def test_deleting_a_chat_removes_its_files_and_no_others(self):
        kept, deleted = Session.create("kept"), Session.create("deleted")
        for chat in (kept, deleted):
            Session.add_message(chat.id, "user", "Hello")
            Session.get_todo_file(chat.id).write_text('[{"content": "Read logs"}]', encoding="utf-8")

        self.assertTrue(Session.delete(deleted.id))

        self.assertIsNone(Session.get(deleted.id))
        self.assertEqual([path for path in self.files() if deleted.id in str(path)], [])
        self.assertEqual(len(Session.get_messages(kept.id)), 1)
        self.assertEqual(Session.get_todos(kept.id), [{"content": "Read logs"}])
        self.assertFalse(Session.delete(deleted.id))

    def test_damaged_file_hides_only_itself(self):
        good, bad = Session.create("good"), Session.create("bad")
        Session.add_message(good.id, "user", "Hello")
        Session.get_session_file(bad.id).write_text('{"id": "', encoding="utf-8")
        (Session.get_messages_dir(good.id) / "damaged.json").write_text("{", encoding="utf-8")
        Session.get_todo_file(good.id).write_text("{", encoding="utf-8")

        self.assertEqual([chat.title for chat in Session.list()], ["good"])
        self.assertIsNone(Session.get(bad.id))
        self.assertEqual([message.content for message in Session.get_messages(good.id)], ["Hello"])
        self.assertEqual(Session.get_todos(good.id), [])

    def test_known_chat_is_carried_on_and_unknown_one_starts_afresh(self):
        chat = get_or_create_session(title="Checkout")
        again = get_or_create_session(session_id=chat.id, title="Ignored")
        fresh = get_or_create_session(session_id="from-another-computer", title="Fresh")
        for started in (chat, fresh):
            self.addCleanup(cleanup_session_state, started.id)

        self.assertEqual((again.id, again.title), (chat.id, "Checkout"))
        self.assertEqual((fresh.title, len(Session.list())), ("Fresh", 2))

        cleanup_session_state(chat.id)
        self.assertNotIn(chat.id, ACTIVE_SESSIONS)
        self.assertNotIn(chat.id, SESSION_ABORT_SIGNALS)
        self.assertEqual(Session.get(chat.id).title, "Checkout")
