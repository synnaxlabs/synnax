#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import tarfile
from pathlib import Path
from uuid import uuid4

import pytest

import synnax as sy
from tests.user import create_user, log_in


class TestCoreClient:
    """Tests for the client of the name and the backup of the Core."""

    def test_rename(self, client: sy.Synnax, fresh_client: sy.Synnax) -> None:
        """Should show the name in the connection state of each client."""
        name = f"Core {uuid4()}"
        client.core.rename(name)
        assert fresh_client.connectivity.check().core_name == name

    @pytest.mark.parametrize("name", ["", "a" * 257])
    def test_refused_name(self, client: sy.Synnax, name: str) -> None:
        """Should refuse a name that is empty or too long."""
        with pytest.raises(sy.ValidationError):
            client.core.rename(name)

    def test_denied(self, client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should refuse a caller with no right to update the Core."""
        username = str(uuid4())
        create_user(client, username, "synnax-password", empty_role.key)
        with pytest.raises(sy.AccessDenied):
            log_in(username, "synnax-password").core.rename("Core B")

    def test_download_backup(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should write a tar archive of the key-value store."""
        dest = tmp_path / "backup.tar"
        client.core.download_backup(dest)
        with tarfile.open(dest) as archive:
            names = archive.getnames()
        assert any(name.startswith("kv/MANIFEST-") for name in names)

    @pytest.mark.parametrize("name", ["backup.zip", "backup"])
    def test_refused_backup_path(
        self, client: sy.Synnax, tmp_path: Path, name: str
    ) -> None:
        """Should refuse a path that does not end in .tar."""
        dest = tmp_path / name
        with pytest.raises(ValueError, match=r"must end in \.tar"):
            client.core.download_backup(dest)
        assert not dest.exists()

    def test_denied_backup(
        self, client: sy.Synnax, empty_role: sy.Role, tmp_path: Path
    ) -> None:
        """Should refuse a caller with no right to create a backup."""
        username = str(uuid4())
        create_user(client, username, "synnax-password", empty_role.key)
        dest = tmp_path / "backup.tar"
        with pytest.raises(sy.AccessDenied):
            log_in(username, "synnax-password").core.download_backup(dest)
        assert not dest.exists()
