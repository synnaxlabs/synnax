#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest

from relock_newest_py import (
    EXPORT,
    PUBLISHED,
    add_overrides,
    dependents,
    main,
    runtime_names,
)

ROOT_PYPROJECT = """[project]
name = "workspace"

[tool.uv]
required-version = ">=0.13"

[tool.uv.workspace]
members = ["alamos/py", "client/py", "freighter/py", "x/py"]

[tool.uv.sources]
alamos = { workspace = true }
synnax-x = { workspace = true }
"""

LOCK = """version = 1

[[package]]
name = "alamos"
source = { editable = "alamos/py" }
dependencies = [{ name = "opentelemetry-api" }]

[[package]]
name = "opentelemetry-api"
source = { registry = "https://pypi.org/simple" }

[[package]]
name = "opentelemetry-sdk"
source = { registry = "https://pypi.org/simple" }
dependencies = [{ name = "opentelemetry-api" }, { name = "typing-extensions" }]

[[package]]
name = "scipy"
source = { registry = "https://pypi.org/simple" }
dependencies = [{ name = "numpy" }]
"""


def project(*dependencies: str) -> str:
    listed = ", ".join(f'"{d}"' for d in dependencies)
    return f'[project]\nname = "p"\ndependencies = [{listed}]\n'


@pytest.fixture
def root(tmp_path: Path) -> Path:
    (tmp_path / "pyproject.toml").write_text(ROOT_PYPROJECT)
    (tmp_path / "uv.lock").write_text(LOCK)
    files = {
        "alamos/py": project("opentelemetry-api>=1.45,<2"),
        "client/py": project("alamos", "synnax-x", "numpy>=2.5,<3"),
        "freighter/py": project("urllib3>=2.8,<3"),
        "x/py": project("numpy>=2.5,<3", "pandas[excel]>=3.1,<4"),
    }
    for directory, text in files.items():
        (tmp_path / directory).mkdir(parents=True)
        (tmp_path / directory / "pyproject.toml").write_text(text)
    return tmp_path


class FakeUV:
    def __init__(self, export: str) -> None:
        self.export = export
        self.calls: list[list[str]] = []

    def __call__(self, command: list[str], capture: bool) -> str:
        self.calls.append(command)
        if command == EXPORT:
            assert capture
            return self.export
        return ""


class TestRuntimeNames:
    def test_lists_third_party_runtime_dependencies(self, root: Path) -> None:
        assert runtime_names(root) == {
            "numpy",
            "opentelemetry-api",
            "pandas",
            "urllib3",
        }


class TestAddOverrides:
    def test_adds_a_bare_override_for_each_name(self) -> None:
        assert add_overrides(ROOT_PYPROJECT, ["pydantic", "numpy"]) == (
            ROOT_PYPROJECT.replace(
                "[tool.uv]\n",
                '[tool.uv]\noverride-dependencies = ["numpy", "pydantic"]\n',
            )
        )

    def test_refuses_existing_overrides(self) -> None:
        text = ROOT_PYPROJECT.replace(
            "[tool.uv]\n", '[tool.uv]\noverride-dependencies = ["x"]\n'
        )
        with pytest.raises(ValueError, match="already sets"):
            add_overrides(text, ["numpy"])

    def test_refuses_a_root_without_one_uv_table(self) -> None:
        with pytest.raises(ValueError, match="exactly one"):
            add_overrides('[project]\nname = "workspace"\n', ["numpy"])


class TestDependents:
    def test_lists_registry_packages_that_depend_on_a_name(self) -> None:
        assert dependents(LOCK, ["opentelemetry-api", "numpy"]) == {
            "opentelemetry-sdk",
            "scipy",
        }

    def test_lists_nothing_for_an_unused_name(self) -> None:
        assert dependents(LOCK, ["websockets"]) == set()


class TestMain:
    def test_overrides_and_relocks_dependents(self, root: Path) -> None:
        uv = FakeUV(
            "opentelemetry-api==1.45.2\nnumpy==2.5.5 ; sys_platform == 'linux'\n"
        )
        assert main(root, uv) == 0
        assert (
            'override-dependencies = ["numpy", "opentelemetry-api", "pandas", '
            '"urllib3"]' in (root / "pyproject.toml").read_text()
        )
        command = uv.calls[-1]
        assert command[:4] == ["uv", "lock", "--exclude-newer", "1 day"]
        assert command[5::4] == [
            "numpy",
            "opentelemetry-api",
            "opentelemetry-sdk",
            "scipy",
        ]
        assert "opentelemetry-sdk=allow" in command

    def test_fails_when_the_export_is_empty(self, root: Path) -> None:
        uv = FakeUV("")
        assert main(root, uv) == 1
        assert uv.calls == [EXPORT]
        assert "override" not in (root / "pyproject.toml").read_text()

    def test_fails_when_no_package_lists_a_dependency(self, root: Path) -> None:
        for package in PUBLISHED:
            (root / package / "pyproject.toml").write_text(project("alamos"))
        uv = FakeUV("numpy==2.5.5\n")
        assert main(root, uv) == 1
        assert uv.calls == []
