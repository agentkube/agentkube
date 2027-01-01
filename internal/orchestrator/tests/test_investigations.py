import contextlib
import sqlite3
import unittest
from unittest.mock import patch

from orchestrator.core.investigation import event_persistence as store
from orchestrator.db.auto_migrate import migrate_on_startup
from orchestrator.db.models.investigate import InvestigationTask, InvestigationTaskRequest
from orchestrator.utils.investigation_queue import investigation_manager
from tests.fakes import memory_database, temporary_folder


class InvestigationTest(unittest.TestCase):
    """An investigation is kept, so its page can be opened again later."""

    def setUp(self):
        self.sessions = memory_database(
            self, "orchestrator.core.investigation.event_persistence", "orchestrator.utils.investigation_queue")

    def start(self, task_id, prompt="Why is checkout failing?", **details):
        request = InvestigationTaskRequest(prompt=prompt, context=details.pop("context", {}), **details)
        self.assertTrue(store.create_task_in_db(task_id, request))

    def test_new_investigation_keeps_what_was_asked(self):
        logs = [{"log_name": "checkout", "log_content": "OOMKilled"}]
        self.start("one", context={"kubecontext": "prod"}, model="openai/gpt-4o", log_context=logs)

        saved = investigation_manager.get_investigation_status("one")
        self.assertEqual((saved["title"], saved["status"], saved["resolved"]), ("Why is checkout failing?", "processed", "no"))
        self.assertEqual((saved["events"], saved["sub_tasks"]), ([], []))
        with self.sessions() as db:
            asked = db.query(InvestigationTask).filter_by(task_id="one").one().to_dict()
        self.assertEqual(asked["context"], {"kubecontext": "prod"})
        self.assertEqual((asked["model"], asked["log_context"]), ("openai/gpt-4o", logs))

    def test_long_question_gives_a_short_title_but_is_kept_whole(self):
        self.start("one", prompt="a" * 500)
        self.assertEqual(investigation_manager.get_investigation_status("one")["title"], "a" * 100)
        with self.sessions() as db:
            self.assertEqual(db.query(InvestigationTask).one().prompt, "a" * 500)

    def test_steps_come_back_in_order_and_once_each(self):
        self.start("one")
        self.start("two")
        steps = [{"step_index": 0, "text": "Look at pods"}, {"step_index": 1, "text": "Read logs"}]
        for step in (*steps, steps[1]):
            self.assertTrue(store.save_event_to_db("one", step))
        self.assertEqual(store.get_stored_events("one"), steps)
        self.assertEqual(store.get_stored_events("two"), [])

    def test_events_without_a_step_number_are_all_kept(self):
        self.start("one")
        for _ in range(2):
            store.save_event_to_db("one", {"type": "heartbeat"})
        self.assertEqual(len(store.get_stored_events("one")), 2)

    def test_findings_add_up(self):
        self.start("one")
        store.add_subtask_to_db("one", {"subject": "Pods"})
        store.add_subtask_to_db("one", {"subject": "Logs"})
        saved = investigation_manager.get_investigation_status("one")
        self.assertEqual([found["subject"] for found in saved["sub_tasks"]], ["Pods", "Logs"])

    def test_finishing_keeps_the_result_and_the_steps(self):
        self.start("one")
        store.save_event_to_db("one", {"step_index": 0})
        self.assertTrue(store.update_task_status("one", "completed", summary="Out of memory", not_a_column="ignored"))

        saved = investigation_manager.get_investigation_status("one")
        self.assertEqual((saved["status"], saved["summary"]), ("completed", "Out of memory"))
        self.assertEqual(saved["events"], [{"step_index": 0}])
        self.assertEqual(store.get_task_status("one"), "completed")

    def test_unknown_investigation_is_reported_as_missing(self):
        self.assertIsNone(investigation_manager.get_investigation_status("missing"))
        self.assertIsNone(store.get_task_status("missing"))
        self.assertEqual(store.get_stored_events("missing"), [])
        self.assertFalse(store.save_event_to_db("missing", {"step_index": 0}))
        self.assertFalse(store.add_subtask_to_db("missing", {}))
        self.assertFalse(store.update_task_status("missing", "completed"))


class UpgradeTest(unittest.TestCase):
    """Starting a new version on the database of an older one."""

    def setUp(self):
        self.path = temporary_folder(self) / "app.db"
        location = patch("orchestrator.db.auto_migrate.get_database_path", return_value=self.path)
        location.start()
        self.addCleanup(location.stop)

    def run_sql(self, statement):
        with contextlib.closing(sqlite3.connect(self.path)) as database, database:
            return database.execute(statement).fetchall()

    def test_missing_columns_are_added_and_nothing_is_lost(self):
        self.run_sql("CREATE TABLE tasks (id VARCHAR PRIMARY KEY, task_id VARCHAR, title VARCHAR, retired VARCHAR)")
        self.run_sql("INSERT INTO tasks VALUES ('1', 'one', 'Checkout failing', 'old')")

        self.assertTrue(migrate_on_startup())
        self.assertTrue(migrate_on_startup(), "starting again should change nothing")

        columns = {column[1] for column in self.run_sql("PRAGMA table_info(tasks)")}
        self.assertLessEqual({"summary", "remediation", "resolved", "matched_pattern"}, columns)
        self.assertEqual(self.run_sql("SELECT id, task_id, title, retired, summary FROM tasks"), [
            ("1", "one", "Checkout failing", "old", None),
        ])

    def test_first_start_has_nothing_to_upgrade(self):
        self.assertTrue(migrate_on_startup())
        self.assertFalse(self.path.exists())
