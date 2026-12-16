#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax import user
from synnax.access import policy
from synnax.access.action import Action
from synnax.resource import ID
from x.lists import normalize


def _covers(
    subject: ID, policies: list[policy.Policy], action: Action, obj: ID
) -> bool:
    if action == policy.ACTION_RETRIEVE and obj == subject:
        return True
    for p in policies:
        if action == policy.ACTION_RETRIEVE and obj == policy.resource_id(p.key):
            return True
        if action not in p.actions:
            continue
        for o in p.objects:
            if o.type == obj.type and (not o.key or o.key == obj.key):
                return True
    return False


def allow_request(
    subject: ID, objects: ID | list[ID], action: Action, policies: list[policy.Policy]
) -> bool:
    """Returns whether the policies of the subject's roles allow the action on every
    object, as the Core decides. A subject can always retrieve its own record and the
    policies of its roles.

    :param subject: The subject that makes the request, such as a user.
    :param objects: The objects of the request.
    :param action: The action of the request.
    :param policies: The policies of the subject's roles.
    """
    return all(_covers(subject, policies, action, o) for o in normalize(objects))


class Granted:
    """Answers permission questions from the policies of a user's role."""

    _policies: policy.Client

    def __init__(self, policies: policy.Client) -> None:
        self._policies = policies

    def retrieve(
        self, grantee: user.User, objects: ID | list[ID], action: Action
    ) -> bool:
        """Retrieves the policies of the grantee's role and returns whether they allow
        the action on every object.

        :param grantee: The user that the question asks about.
        :param objects: The objects of the question.
        :param action: The action of the question.
        """
        policies = self._policies.retrieve(roles=grantee.role)
        return allow_request(user.resource_id(grantee.key), objects, action, policies)
