"""Orchestrator tests. Run from internal/orchestrator: python -m unittest discover -s tests -t ."""

import os
import tempfile

# Importing the app creates files in ~/.agentkube, so give the tests their own home folder.
_home = tempfile.TemporaryDirectory(prefix="agentkube-tests-")
os.environ["HOME"] = _home.name
os.environ["USERPROFILE"] = _home.name
