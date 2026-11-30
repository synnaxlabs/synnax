#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path
from typing import Any

import pytest
import yaml

SKILLS = sorted(
    (Path(__file__).resolve().parents[3] / ".agents" / "skills").glob("*/SKILL.md")
)


def front_matter(path: Path) -> Any:
    empty, header, _ = path.read_text().split("---\n", 2)
    assert empty == ""
    return yaml.safe_load(header)


def test_skills_found() -> None:
    assert SKILLS


# An agent sees a skill only through its front matter. When the front matter does not
# parse, the skill shows with no description and never loads on its own.
@pytest.mark.parametrize("path", SKILLS, ids=lambda path: path.parent.name)
def test_front_matter_parses(path: Path) -> None:
    header = front_matter(path)
    assert header["name"] == path.parent.name
    assert isinstance(header["description"], str)
