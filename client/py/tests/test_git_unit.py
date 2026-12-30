#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

import synnax as sy


@pytest.mark.git
class TestGitUnit:
    def test_retrieve_none(self, client: sy.Synnax) -> None:
        """Should return no unit from a Core that follows no branch."""
        assert client.git.units.retrieve() == []
