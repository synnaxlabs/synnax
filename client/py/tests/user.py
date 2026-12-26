#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import synnax as sy
from tests.conftest import HOST, PORT


def create_user(
    client: sy.Synnax, username: str, password: str, role: sy.access.role.Key
) -> sy.user.User:
    """Creates a user with the role, named after the username, that can log in with
    the password.
    """
    user = client.users.create(name=username, role=role)
    client.auth.passwords.create(
        username, password, subject=sy.user.resource_id(user.key)
    )
    return user


def log_in(username: str, password: str) -> sy.Synnax:
    """Returns a client of the test Core that logs in with the username and password."""
    return sy.Synnax(
        host=HOST, port=PORT, username=username, password=password, insecure=True
    )


def create_user_client(
    client: sy.Synnax, role: sy.access.role.Key
) -> tuple[sy.user.User, sy.Synnax]:
    """Creates a user with the role and a random name, and returns it with a client
    that logs in as it.
    """
    username, password = str(uuid4()), "synnax-password"
    user = create_user(client, username, password, role)
    return user, log_in(username, password)
