#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from synnax import user
from synnax.access import policy, role
from synnax.access.action import Action
from synnax.auth.types_gen import Scope, Session
from synnax.exceptions import AccessDenied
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
    """Returns whether the policies of the subject's role allow the action on every
    object, as the Core decides. A subject can always retrieve its own record and the
    policies of its role.

    :param subject: The subject that makes the request, such as a user.
    :param objects: The objects of the request.
    :param action: The action of the request.
    :param policies: The policies of the subject's role.
    """
    return all(_covers(subject, policies, action, o) for o in normalize(objects))


def scope_allows(scope: Scope, objects: ID | list[ID], action: Action) -> bool:
    """Returns whether the scope allows the action on every object for the session that
    it narrows, as the Core decides. A narrowed session never changes a user, a role, or
    a policy. The Core also refuses what the role of the session's subject does not
    allow, which the scope does not show.

    :param scope: The scope of the session.
    :param objects: The objects of the request.
    :param action: The action of the request.
    """
    return all(
        (action == policy.ACTION_RETRIEVE or o.type not in _GRANT_TYPES)
        and any(o.type in p.types and action in p.actions for p in scope.permissions)
        for o in normalize(objects)
    )


class Granted:
    """Answers permission questions from the policies of a user's role. For the
    logged-in user, a scope that narrows the session answers in place of the policies.
    """

    _policies: policy.Client
    _session: Callable[[], Session | None]

    def __init__(
        self, policies: policy.Client, session: Callable[[], Session | None]
    ) -> None:
        self._policies = policies
        self._session = session

    def retrieve(
        self, grantee: user.User, objects: ID | list[ID], action: Action
    ) -> bool:
        """Retrieves the policies of the grantee's role and returns whether they allow
        the action on every object.

        :param grantee: The user that the question asks about.
        :param objects: The objects of the question.
        :param action: The action of the question.
        :raises AccessDenied: if the logged-in subject cannot retrieve every policy of
            the grantee's role, because the Core then leaves out the policies it cannot
            see.
        """
        # The retrieve logs in first when needed, so the session is known after it.
        policies = self._policies.retrieve(roles=grantee.role)
        subject = user.resource_id(grantee.key)
        session = self._session()
        caller = None if session is None else session.subject
        if caller != subject:
            self._check_can_retrieve_policies(caller, grantee.role)
        elif session is not None and session.scope is not None:
            return scope_allows(session.scope, objects, action)
        return allow_request(subject, objects, action, policies)

    def _check_can_retrieve_policies(
        self, caller: ID | None, grantee_role: role.Key
    ) -> None:
        if caller is not None:
            own = self._policies.retrieve(subjects=caller)
            if any(p.role == grantee_role for p in own) or allow_request(
                caller, _POLICIES, "retrieve", own
            ):
                return
        raise AccessDenied(
            "cannot answer for another user without permission to retrieve every policy"
        )


_POLICIES = ID(type="policy")

# The types of the records that decide what a subject may do.
_GRANT_TYPES = ("user", "role", "policy")
