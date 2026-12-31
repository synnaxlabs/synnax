#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax import project
from synnax.exceptions import NotFoundError
from x.exceptions import Error


class GitError(Error):
    """Raised when Git cannot give the files of a unit, such as when they have changes
    that are in no commit, or when the checkout lacks the commit that the Core applied
    last.
    """


class UnknownProjectError(NotFoundError):
    """Raised when the Core cannot tell which project the files of a folder belong to.

    Attributes:
        candidates: Are the projects that the files most likely belong to.
    """

    candidates: list[project.Project]

    def __init__(self, message: str, candidates: list[project.Project]) -> None:
        super().__init__(message)
        self.candidates = candidates
