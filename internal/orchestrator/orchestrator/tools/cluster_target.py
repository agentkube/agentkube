"""Finds the name and file kubectl needs for a cluster.

The app lists each cluster under a name of its own, which can differ from the name in the
kubeconfig file. Only the operator knows both.
"""

import os
import shlex
import subprocess
from typing import NamedTuple, Optional
from urllib.parse import quote

import requests

OPERATOR_CONTEXTS_URL = "http://localhost:4688/api/v1/contexts"


class ClusterTarget(NamedTuple):
    context: str
    kubeconfig: Optional[str] = None


def find_cluster_target(name: str) -> ClusterTarget:
    """Look up a listed name. If the operator cannot say, the name is used as it is."""
    try:
        response = requests.get(f"{OPERATOR_CONTEXTS_URL}/{quote(name, safe='')}", timeout=3)
        response.raise_for_status()
        details = response.json()["meta_data"]
        return ClusterTarget(details["originalName"], details["origin"].get("kubeconfig"))
    except (requests.RequestException, ValueError, KeyError, TypeError) as error:
        print(f"Could not look up the cluster in the operator: {type(error).__name__}")
        return ClusterTarget(name)


def quote_argument(text: str) -> str:
    """Quote text as one word for the system's shell."""
    return subprocess.list2cmdline([text]) if os.name == "nt" else shlex.quote(text)
