#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy


@pytest.mark.arc
class TestArcFolder:
    """Tests for the folders that hold Arcs."""

    def test_root(self, client: sy.Synnax) -> None:
        """Should find the Arcs root."""
        root = client.arcs.folders.root()
        assert client.arcs.folders.root() == root

    def test_create_and_delete(self, client: sy.Synnax) -> None:
        """Should create a folder under the root and delete it."""
        name = f"dir_{uuid4().hex}"
        d = client.arcs.folders.create(name, parent=client.arcs.folders.root())
        assert d.name == name
        client.arcs.folders.delete(d.key)

    def test_handle(self, client: sy.Synnax) -> None:
        """Should take a given handle, or make one from the name."""
        dirs = client.arcs.folders
        root = dirs.root()
        id_ = uuid4().hex
        made = dirs.create(f"My lib {id_}", parent=root)
        assert made.handle == f"My_lib_{id_}"
        given = dirs.create(f"Other lib {id_}", parent=root, handle=f"lib_{id_}")
        assert given.handle == f"lib_{id_}"
        dirs.delete([made.key, given.key])

    def test_create_in_project(self, client: sy.Synnax) -> None:
        """Should give a folder in a project's folder the same project."""
        folders = client.arcs.folders
        project = client.projects.create(name=str(uuid4()))
        top = folders.create(
            f"dir_{uuid4().hex}", parent=folders.root(), project=project.key
        )
        assert top.project == project.key
        nested = folders.create("nested", parent=top.key)
        assert nested.project == project.key

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename a folder so its old name is free and its new one taken."""
        folders = client.arcs.folders
        root = folders.root()
        name = f"dir_{uuid4().hex}"
        d = folders.create(name, parent=root)
        renamed = f"dir_{uuid4().hex}"
        folders.rename(d.key, renamed)
        with pytest.raises(sy.PathError) as taken:
            folders.create(renamed, parent=root)
        assert taken.value.path[-1] == "name"
        freed = folders.create(name, parent=root)
        folders.delete([d.key, freed.key])

    def test_move_module_into_folder(self, client: sy.Synnax) -> None:
        """Should move a module from the root into a folder and back."""
        folders = client.arcs.folders
        root = folders.root()
        d = folders.create(f"dir_{uuid4().hex}", parent=root)
        module = client.arcs.create(
            name=f"mod_{uuid4().hex}", mode="text", type="module"
        )
        folders.move(d.key, module.resource_id)
        assert client.arcs.retrieve(key=module.key).folder == d.key
        folders.move(root, module.resource_id)
        assert client.arcs.retrieve(key=module.key).folder == root
        client.arcs.delete(module.key)
        folders.delete(d.key)
