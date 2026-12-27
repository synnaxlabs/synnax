#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import TypeAlias
from uuid import UUID

from freighter import UnaryClient
from synnax.exceptions import MultipleFoundError, NotFoundError
from synnax.project.types_gen import (
    Key,
    Project,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from x import filter

Lookup: TypeAlias = Key | str | Project
"""A project as a caller names it: its key, its name, or the project. A string in the
format of a key is a key, and any other string is a name."""


def _parse_key(text: str) -> Key | None:
    try:
        key = UUID(text)
    except ValueError:
        return None
    # UUID also reads forms that no key has, such as one with no hyphens.
    return key if str(key) == text.lower() else None


def look_up_key(client: UnaryClient, project: Lookup) -> Key:
    """Returns the key of the project. A key returns as it is, with no check that a
    project has it.

    :param project: The key or the name of the project, or the project.
    :raises NotFoundError: If no project has the name.
    :raises MultipleFoundError: If several projects have the name. The error gives the
        key of each.
    """
    if isinstance(project, Project):
        return project.key
    if not isinstance(project, str):
        return project
    key = _parse_key(project)
    if key is not None:
        return key
    req = RetrieveRequest(where=Where(name=filter.String(eq=project)))
    found = client.send("/project/retrieve", req, RetrieveResponse).projects
    if len(found) == 0:
        raise NotFoundError(f"project {project} not found")
    if len(found) > 1:
        keys = ", ".join(str(p.key) for p in found)
        raise MultipleFoundError(
            f"multiple projects named {project}: {keys}. Use a key to get one of them."
        )
    return found[0].key
