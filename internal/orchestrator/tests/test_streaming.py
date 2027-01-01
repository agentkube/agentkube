import asyncio
import base64
import json
import unittest
from types import SimpleNamespace
from unittest.mock import patch

import httpx

from orchestrator.core.investigation import event_persistence as store
from orchestrator.core.prompt.base_prompt import format_message_with_files
from orchestrator.db.models.chat import ChatMessage
from orchestrator.db.models.investigate import InvestigationTaskRequest
from orchestrator.utils.stream_utils import prepare_input_messages, process_stream_events, run_agent_loop
from orchestrator.utils.title_generator import TitleGenerationRequest, stream_title_generation
from tests.fakes import FakeModel, clear_environment, collect, memory_database, use_settings


class AnswerTest(unittest.IsolatedAsyncioTestCase):
    """The assistant's answer as it arrives, when it uses no tools."""

    def answer(self, model, stop=None, history=None):
        return run_agent_loop(
            openai_client=model.client(api_key="k", base_url="https://ai.test/v1"), model_name="gpt-4o",
            system_prompt="Be brief.", initial_message="Why?", chat_history=history,
            tools=[], tools_map={}, tools_sdk_flags={}, trace_id="chat", termination_signal=stop or asyncio.Event(),
        )

    async def test_text_arrives_in_pieces_and_in_order(self):
        model = FakeModel(["Out ", "of ", "memory"], usage={"prompt_tokens": 7, "completion_tokens": 3, "total_tokens": 10})
        events = await collect(self.answer(model))

        self.assertEqual([event["content"] for event in events if event["type"] == "text"], ["Out ", "of ", "memory"])
        self.assertEqual(events[-1]["type"], "done")
        self.assertEqual(events[-1]["reason"], "completed")
        self.assertEqual(events[-1]["tokens"], {"input": 7, "output": 3, "total": 10})
        self.assertEqual(len(model.requests), 1)

    async def test_model_sees_the_whole_conversation(self):
        model = FakeModel(["Yes"])
        history = [ChatMessage(role="user", content="Hi"), ChatMessage(role="assistant", content="Hello")]
        await collect(self.answer(model, history=history))
        self.assertEqual([(m["role"], m["content"]) for m in model.requests[0]["messages"]], [
            ("system", "Be brief."), ("user", "Hi"), ("assistant", "Hello"), ("user", "Why?"),
        ])

    async def test_stop_ends_the_answer_part_way(self):
        stop, events = asyncio.Event(), []
        async for event in self.answer(FakeModel(["one", "two", "three"]), stop):
            events.append(event)
            if event["type"] == "text":
                stop.set()
        self.assertEqual([event["type"] for event in events], ["iteration_start", "text", "user_cancelled"])

    async def test_stop_before_the_start_asks_the_model_nothing(self):
        model, stop = FakeModel(["one"]), asyncio.Event()
        stop.set()
        self.assertEqual([event["type"] for event in await collect(self.answer(model, stop))], ["user_cancelled"])
        self.assertEqual(model.requests, [])

    async def test_provider_error_is_shown_in_its_own_words(self):
        model = FakeModel(httpx.Response(401, json={"error": {"message": "Your key has expired."}}))
        events = await collect(self.answer(model))
        self.assertEqual(events[-2], {"type": "error", "error": "Your key has expired."})
        self.assertEqual(events[-1], {"type": "done", "reason": "error"})


class EventsTest(unittest.IsolatedAsyncioTestCase):
    """What the screens receive from a streamed run."""

    async def process(self, *events):
        async def stream_events():
            for event in events:
                yield event
        result = SimpleNamespace(stream_events=stream_events)
        return await collect(process_stream_events(result, "trace-1"))

    async def test_stream_names_its_trace_first_and_says_when_it_ends(self):
        sent = await self.process()
        self.assertEqual(sent, [json.dumps({"trace_id": "trace-1"}), json.dumps({"done": True}), "[DONE]"])

    async def test_one_bad_event_does_not_end_the_stream(self):
        item = SimpleNamespace(type="function_call", name="list_pods", arguments="{not json", call_id="1")
        bad = SimpleNamespace(type="raw_response_event", data=SimpleNamespace(type="response.output_item.done", item=item))
        text = SimpleNamespace(
            type="raw_response_event", data=SimpleNamespace(type="response.output_text.delta", delta="still here"))
        sent = [json.loads(event) for event in (await self.process(bad, text))[:-1]]
        self.assertIn("error", sent[1])
        self.assertEqual(sent[2], {"text": "still here"})


class QuestionTest(unittest.TestCase):
    """How a question is put together before it is sent."""

    def test_question_follows_the_earlier_messages(self):
        history = [ChatMessage(role="user", content="Hi"), ChatMessage(role="assistant", content="Hello")]
        self.assertEqual(prepare_input_messages(None, "Why?"), "Why?")
        self.assertEqual(prepare_input_messages(history, "Why?"), [
            {"role": "user", "content": "Hi"}, {"role": "assistant", "content": "Hello"}, {"role": "user", "content": "Why?"},
        ])

    def test_attached_resources_are_included_by_name(self):
        self.assertEqual(format_message_with_files("Check this", []), "Check this")
        message = format_message_with_files("Check these", [
            {"resource_name": "checkout", "resource_content": "kind: Pod"}, {"resource_content": "kind: Service"},
        ])
        self.assertTrue(message.startswith("Check these\n"))
        for part in ("checkout", "kind: Pod", "Resource 2", "kind: Service"):
            self.assertIn(part, message)


class TitleTest(unittest.IsolatedAsyncioTestCase):
    """Naming a finished investigation."""

    def setUp(self):
        clear_environment(self)
        use_settings(self, {"models": {"providers": {
            "openai": {"enabled": True, "apiKey": base64.b64encode(b"my-key").decode()},
        }}})
        self.sessions = memory_database(self, "orchestrator.core.investigation.event_persistence")
        store.create_task_in_db("one", InvestigationTaskRequest(prompt="Why is checkout failing?", context={}))

    async def name_it(self, model):
        request = TitleGenerationRequest(task_id="one", user_prompt="Why?", root_cause="Out of memory", model="openai/gpt-4o")
        module = "orchestrator.utils.title_generator"
        with patch(f"{module}.AsyncOpenAI", model.client), patch(f"{module}.setup_openai_client"):
            sent = await collect(stream_title_generation(request))
        return [json.loads(event) for event in sent if event != "[DONE]"]

    def saved(self):
        with self.sessions() as db:
            found = db.query(store.Task).filter_by(task_id="one").one()
            return found.title, found.status

    async def test_title_is_streamed_then_saved(self):
        model = FakeModel(['"Checkout ', 'out of memory"'])
        sent = await self.name_it(model)

        self.assertEqual([event["text"] for event in sent if "text" in event], ['"Checkout ', 'out of memory"'])
        self.assertEqual(sent[-1], {"title_complete": "Checkout out of memory", "task_id": "one"})
        self.assertEqual(self.saved(), ("Checkout out of memory", "completed"))

    async def test_request_goes_to_the_chosen_provider_with_your_key(self):
        model = FakeModel(["Title"])
        await self.name_it(model)
        asked = model.requests[0]
        self.assertEqual(asked["address"], "https://api.openai.com/v1/chat/completions")
        self.assertEqual((asked["model"], asked["key"]), ("gpt-4o", "Bearer my-key"))
        self.assertIn("Out of memory", asked["messages"][-1]["content"])

    async def test_long_title_is_cut_to_fit(self):
        await self.name_it(FakeModel(["long " * 40]))
        self.assertEqual(self.saved()[0], ("long " * 40)[:60])

    async def test_old_title_stays_when_the_model_fails_or_says_nothing(self):
        for model in (FakeModel(httpx.Response(401, json={"error": {"message": "Bad key"}})), FakeModel([])):
            with self.subTest(answer=model.answer):
                await self.name_it(model)
                self.assertEqual(self.saved(), ("Why is checkout failing?", "processed"))
