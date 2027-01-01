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

SCRIPT = Path(__file__).resolve().parents[1] / "specs_without_core.sh"

# A package with test helpers behind a barrel, a barrel of that barrel, and specs.
FILES = {
    "src/testutil/client.ts": "export const createTestClient = () => new Synnax();\n",
    "src/testutil/query.ts": (
        'import { createTestClient } from "@/testutil/client";\n'
        "export const namesInOrder = async () => createTestClient();\n"
    ),
    "src/testutil/telem.ts": "export class ManualClock {}\n",
    "src/testutil/index.ts": (
        'export * from "@/testutil/client";\n'
        'export * from "@/testutil/query";\n'
        'export * from "@/testutil/telem";\n'
    ),
    "src/all.ts": 'export * from "@/testutil";\n',
    "src/barrel.spec.ts": (
        'import { namesInOrder } from "@/testutil";\nawait namesInOrder();\n'
    ),
    "src/nested.spec.ts": (
        'import {\n  namesInOrder,\n} from "@/all";\nawait namesInOrder();\n'
    ),
    "src/direct.spec.ts": (
        'import { namesInOrder } from "@/testutil/query";\nawait namesInOrder();\n'
    ),
    "src/client.spec.ts": (
        'import { createTestClient } from "@/testutil";\ncreateTestClient();\n'
    ),
    "src/clock.spec.ts": (
        'import { ManualClock } from "@/testutil";\nnew ManualClock();\n'
    ),
    "src/vectors.spec.ts": 'import { vectors } from "@/testutil/vectors";\n',
    "src/pure.spec.ts": "it('adds', () => expect(1 + 1).toBe(2));\n",
}


def specs_without_core(tmp_path: Path) -> list[str]:
    for path, text in FILES.items():
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text(text)
    subprocess.run(["git", "init", "-q"], cwd=tmp_path, check=True)
    subprocess.run(["git", "add", "."], cwd=tmp_path, check=True)
    result = subprocess.run(
        ["bash", str(SCRIPT)], cwd=tmp_path, capture_output=True, text=True, check=True
    )
    return result.stdout.split()


class TestSpecsWithoutCore:
    """Tests for listing the specs of a TypeScript package that need no Core."""

    def test_should_list_only_the_specs_that_need_no_core(self, tmp_path: Path) -> None:
        assert specs_without_core(tmp_path) == [
            "src/clock.spec.ts",
            "src/pure.spec.ts",
            "src/vectors.spec.ts",
        ]
