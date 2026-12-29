#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import json
import uuid
from pathlib import Path

import pytest

import freighter
import synnax as sy
from freighter import http as freighter_http


def _log_envelope_json(name: str) -> str:
    """A minimal valid v1 log envelope, matching core's testdata/import_v1.json."""
    return json.dumps(
        {
            "version": 1,
            "type": "log",
            "name": name,
            "channels": [
                {
                    "channel": 1,
                    "color": "red",
                    "notation": "scientific",
                    "precision": 2,
                    "alias": "temp",
                }
            ],
            "remote_created": False,
            "timestamp_precision": 1,
            "show_channel_names": True,
            "show_receipt_timestamp": False,
        }
    )


@pytest.fixture
def parent(client: sy.Synnax) -> sy.resource.ID:
    proj = client.projects.create(name=f"imex-proj-{uuid.uuid4()}")
    return sy.project.resource_id(proj.key)


@pytest.mark.imex
class TestImex:
    """Round-trip imex against a live Synnax Core.

    Uses the ``log`` resource type.
    """

    def test_import_valid(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """Path source → streamed upload."""
        name = f"imex-path-{uuid.uuid4()}"
        path = tmp_path / "in.json"
        path.write_text(_log_envelope_json(name))
        id = client.imex.import_(path, parent=parent)
        assert id.type == "log"
        uuid.UUID(id.key)

    def test_import_at_size_limit(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """Should import a file of exactly the largest size the Core takes."""
        path = tmp_path / "log.json"
        data = _log_envelope_json(str(uuid.uuid4())).encode()
        path.write_bytes(data.ljust(freighter.REQUEST_SIZE_LIMIT))
        assert client.imex.import_(path, parent=parent).type == "log"

    def test_import_too_large(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should report both byte counts when the client refuses the upload."""
        path = tmp_path / "log.json"
        path.write_bytes(b" " * (freighter.REQUEST_SIZE_LIMIT + 1))
        message = "the file has 4,194,305 bytes, and an import takes at most 4,194,304"
        with pytest.raises(sy.TooLargeError, match=message) as exc:
            client.imex.import_(path)
        assert isinstance(exc.value.__cause__, freighter.RequestTooLarge)
        assert exc.value.__cause__.size == path.stat().st_size

    def test_import_refused_by_core(
        self, client: sy.Synnax, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should report a 413 without guessing the limit."""
        size = freighter.REQUEST_SIZE_LIMIT + 1
        monkeypatch.setattr(freighter_http, "REQUEST_SIZE_LIMIT", size)
        path = tmp_path / "log.json"
        path.write_bytes(b" " * size)
        message = r"^the Core or a proxy on the way refused the file as too large$"
        with pytest.raises(sy.TooLargeError, match=message) as exc:
            client.imex.import_(path)
        assert isinstance(exc.value.__cause__, freighter.RequestTooLarge)
        assert exc.value.__cause__.limit is None

    def test_import_invalid(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """An envelope with an unrecognized type is rejected."""
        path = tmp_path / "in.json"
        path.write_text(
            json.dumps({"version": 1, "type": "not_a_real_type", "name": "bad"})
        )
        with pytest.raises(
            sy.ValidationError,
            match='no importer registered for type "not_a_real_type"',
        ):
            client.imex.import_(path, parent=parent)

    def test_import_names_from_file(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """A nameless envelope is named after the file, extension stripped."""
        name = f"imex-file-{uuid.uuid4()}"
        envelope = json.loads(_log_envelope_json("unused"))
        del envelope["name"]
        path = tmp_path / f"{name}.json"
        path.write_text(json.dumps(envelope))
        id = client.imex.import_(path, parent=parent)
        out = tmp_path / "out.json"
        client.imex.export(id, out)
        assert json.loads(out.read_bytes())["name"] == name

    def test_import_body_name_wins(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """A name in the envelope body takes precedence over the filename."""
        name = f"imex-body-{uuid.uuid4()}"
        path = tmp_path / "Some Other Name.json"
        path.write_text(_log_envelope_json(name))
        id = client.imex.import_(path, parent=parent)
        out = tmp_path / "out.json"
        client.imex.export(id, out)
        assert json.loads(out.read_bytes())["name"] == name

    def test_import_with_parent(self, client: sy.Synnax, tmp_path: Path) -> None:
        """The imported resource belongs to the given project."""
        proj = client.projects.create(name=f"imex-proj-{uuid.uuid4()}")
        path = tmp_path / "in.json"
        path.write_text(_log_envelope_json(f"imex-parent-{uuid.uuid4()}"))
        id = client.imex.import_(path, parent=sy.project.resource_id(proj.key))
        assert client.logs.retrieve(key=uuid.UUID(id.key)).project == proj.key

    def test_import_with_nonexistent_parent(
        self, client: sy.Synnax, tmp_path: Path
    ) -> None:
        """Importing under a parent that does not exist fails."""
        path = tmp_path / "in.json"
        path.write_text(_log_envelope_json(f"imex-orphan-{uuid.uuid4()}"))
        with pytest.raises(sy.ValidationError, match="does not exist"):
            client.imex.import_(path, parent=sy.project.resource_id(uuid.uuid4()))

    def test_export(
        self, client: sy.Synnax, tmp_path: Path, parent: sy.resource.ID
    ) -> None:
        """Path dest → streamed download; on-disk content parses back."""
        name = f"imex-export-path-{uuid.uuid4()}"
        src = tmp_path / "in.json"
        src.write_text(_log_envelope_json(name))
        id = client.imex.import_(src, parent=parent)
        out = tmp_path / "log.json"
        client.imex.export(id, out)
        parsed = json.loads(out.read_bytes())
        assert parsed["name"] == name
        assert parsed["type"] == "log"

    def test_export_nonexistent(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Exporting a resource that does not exist raises NotFoundError."""
        id = sy.resource.ID(type="log", key=str(uuid.uuid4()))
        out = tmp_path / "log.json"
        with pytest.raises(sy.NotFoundError):
            client.imex.export(id, out)
