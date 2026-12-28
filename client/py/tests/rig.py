#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from dataclasses import dataclass
from pathlib import Path

import synnax as sy
from tests.git import commit, init
from x.strings import random_name


@dataclass
class Rig:
    """A project with one log, and its files in a Git repository."""

    client: sy.Synnax
    project: sy.Project
    log: sy.Log
    root: Path

    @classmethod
    def create(cls, client: sy.Synnax, root: Path) -> "Rig":
        """Makes the project in the Core, and commits its files at root."""
        project = client.projects.create(name=f"Stand {random_name()}")
        log = client.logs.create(sy.Log(name="Events", project=project.key))
        root = init(root)
        assert client.tree.export(root, projects=[project.name]).not_written == []
        commit(root)
        return cls(client=client, project=project, log=log, root=root)

    @property
    def folder(self) -> Path:
        """The folder of the project in the tree."""
        return self.root / "projects" / self.project.name.lower()

    @property
    def timestamp_precision(self) -> int:
        """The timestamp precision of the log in the Core."""
        return self.client.logs.retrieve(key=self.log.key).timestamp_precision

    def edit(self, filename: str, **fields: object) -> None:
        """Sets fields of the log in the file with filename, and commits it."""
        file = self.folder / "logs" / filename
        body = {**json.loads(file.read_text(encoding="utf-8")), **fields}
        file.write_text(json.dumps(body), encoding="utf-8")
        commit(self.root)

    def edit_in_core(self, *, timestamp_precision: int) -> None:
        """Changes the log in the Core, as a person does in the Console."""
        payload = sy.log.SetTimestampPrecisionPayload(
            timestamp_precision=timestamp_precision
        )
        self.client.logs.dispatch(
            self.log.key, [sy.log.set_timestamp_precision(payload)]
        )

    def apply(self) -> sy.tree.Plan:
        """Applies the files of the project at the last commit."""
        return self.client.tree.apply(self.client.tree.plan(self.folder))
