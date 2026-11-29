from importlib.metadata import version

import agentpay


def test_version_matches_project_metadata() -> None:
    assert agentpay.__version__ == version("agentpay")
