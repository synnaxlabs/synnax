#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "updater_endpoint.sh"

BASE = "https://docs.synnaxlabs.com/releases"


def endpoint(product: str, channel: str, version: str) -> str:
    result = subprocess.run(
        [str(SCRIPT), product, channel, version],
        capture_output=True,
        text=True,
        check=True,
    )
    return result.stdout.strip()


class TestConsole:
    def test_should_poll_the_feed_of_its_train(self) -> None:
        assert (
            endpoint("console", "latest", "0.62.3")
            == f"{BASE}/console/0.62/latest.json"
        )

    def test_should_poll_the_next_feed_of_its_train_for_a_candidate(self) -> None:
        assert (
            endpoint("console", "next", "0.63.0-rc.2")
            == f"{BASE}/console/0.63/next.json"
        )

    def test_should_keep_a_two_digit_patch_on_its_train(self) -> None:
        assert (
            endpoint("console", "latest", "0.62.10")
            == f"{BASE}/console/0.62/latest.json"
        )


class TestDesktop:
    def test_should_poll_the_feed_of_the_product(self) -> None:
        assert endpoint("desktop", "latest", "1.1.0") == f"{BASE}/desktop/latest.json"


def test_should_fail_without_an_app_version() -> None:
    result = subprocess.run(
        [str(SCRIPT), "console", "latest", ""], capture_output=True, text=True
    )
    assert result.returncode != 0
