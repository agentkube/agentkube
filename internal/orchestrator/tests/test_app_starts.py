import unittest

from fastapi.testclient import TestClient

from main import app


class AppStartsTest(unittest.TestCase):
    def test_health_check_answers(self):
        client = TestClient(app, base_url="http://localhost:4689")
        self.assertEqual(client.get("/health").status_code, 200)
