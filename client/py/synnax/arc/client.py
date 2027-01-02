#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import random
from collections.abc import Sequence
from typing import Any, Literal, overload
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field

from freighter import Empty, UnaryClient
from synnax import (
    channel as channel_,
    project as project_,
    rack as rack_,
    task as task_,
)
from synnax.arc import actions_gen, folder
from synnax.arc.graph import Graph
from synnax.arc.task import Performance
from synnax.arc.text import Text
from synnax.arc.types_gen import (
    AutomationPayload,
    Cursor,
    GraphSource,
    Key,
    Mode,
    ModulePayload,
    Order,
    Payload,
    RetrieveRequest,
    RetrieveResponse,
    Source,
    TextSource,
    Type,
    Where,
    WhereInput,
    resource_id,
)
from synnax.resource import ID
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import crdt, filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    arcs: list[Payload] = []


class _CreateResponse(BaseModel):
    arcs: list[Payload] = []


class _UpdateTaskRequest(BaseModel):
    key: Key
    rack: rack_.Key | None = Field(default=None, ge=1)
    unbind: bool = False
    performance: Performance | None = None
    auto_start: bool | None = None
    use_units: bool = False


class _UpdateTaskResponse(BaseModel):
    task: task_.Payload | None = None


class _AffectedProgramsRequest(BaseModel):
    arc: Key | None = None
    channel: channel_.Key | None = None
    actions: list[channel_.Action] | None = None
    tasks: list[task_.Key] | None = None
    correct_units: bool = False


class UnitMove(BaseModel):
    """A channel whose new samples get another unit."""

    channel: channel_.Key
    """The key of the channel."""
    name: str
    """The name of the channel."""
    old: str
    """The unit of the stored samples."""
    new: str
    """The unit of the new samples."""


class Take(BaseModel):
    """The channels that a task writes and that another task writes too. A configure
    with take_from takes them out of it."""

    model_config = ConfigDict(populate_by_name=True)

    task: task_.Key
    """The key of the task that takes the channels."""
    from_: task_.Key = Field(alias="from")
    """The key of the other task."""
    name: str
    """The name of the other task."""
    channels: list[str]
    """The names of the channels."""
    running: bool
    """Whether the other task runs, so that it restarts or stops."""
    emptied: bool
    """Whether the other task keeps no channels, so that it cannot run."""
    refusal: str
    """Why the Core refuses to take the channels, or empty when it does not."""


class AffectedPrograms(BaseModel):
    """The records whose programs a change affects."""

    programs: list[channel_.AffectedProgram] = Field(default_factory=list)
    """Each record that you may read, with what changes in its program."""
    hidden: int = 0
    """The number of records that you may not read."""
    unit_moves: list[UnitMove] = Field(default_factory=list)
    """Each channel that you may read and that gets another unit."""
    takes: list[Take] = Field(default_factory=list)
    """What a deploy can take from the other tasks that write the same channels."""


class Automation(AutomationPayload):
    """An Arc that runs on a rack as a task. It is written in one of two modes:

    - 'text': Source code written in the Arc programming language
    - 'graph': Visual programming using a node-based editor
    """

    @property
    def resource_id(self) -> ID:
        return resource_id(self.key)


class Module(ModulePayload):
    """An Arc that holds code for other Arcs to import."""

    @property
    def resource_id(self) -> ID:
        return resource_id(self.key)


Arc = Automation | Module

_PAYLOADS: dict[Type, type[AutomationPayload] | type[ModulePayload]] = {
    "automation": AutomationPayload,
    "module": ModulePayload,
}
_ARCS: dict[Type, type[Automation] | type[Module]] = {
    "automation": Automation,
    "module": Module,
}


# The Core writes the text of a created Arc as this replica, so an edit takes another.
_SEED_REPLICA = 1
_MAX_REPLICA = 0xFFFFFFFF
_ROOT = crdt.ID(replica=0, counter=0)


def _source(mode: Mode, text: Text | None, graph: Graph | None) -> Source:
    if mode == "graph":
        if text is not None:
            raise ValueError("a graph-mode Arc takes no text")
        return GraphSource(graph=graph if graph is not None else Graph())
    if graph is not None:
        raise ValueError("a text-mode Arc takes no graph")
    return TextSource(text=text if text is not None else Text())


class Client:
    """Client for managing Arc programs in the Synnax cluster."""

    _client: UnaryClient
    _tasks: task_.Client
    folders: folder.Client
    """Creates, renames, deletes, and moves the folders of Arcs."""

    def __init__(self, client: UnaryClient, tasks: task_.Client) -> None:
        self._client = client
        self._tasks = tasks
        self.folders = folder.Client(client)

    @overload
    def create(
        self,
        *,
        name: str,
        handle: str = "",
        graph: Graph | None = None,
        text: Text | None = None,
        mode: Mode = "text",
        type: Type = "automation",
        project: project_.Key | None = None,
    ) -> Arc: ...

    @overload
    def create(self, arc: Arc) -> Arc: ...

    @overload
    def create(self, arc: Sequence[Arc]) -> list[Arc]: ...

    def create(
        self,
        arc: Arc | Sequence[Arc] | None = None,
        *,
        name: str = "",
        handle: str = "",
        graph: Graph | None = None,
        text: Text | None = None,
        mode: Mode = "text",
        type: Type = "automation",
        project: project_.Key | None = None,
    ) -> Arc | list[Arc]:
        """Creates one or more Arcs directly under the Arcs root.

        :param arc: The Arc or the Arcs to create. When omitted, one is created from the
            other arguments.
        :param name: The name of the Arc.
        :param handle: What links and import paths name the Arc by. The Core makes one
            from the name when empty.
        :param graph: The nodes and edges of a graph-mode Arc.
        :param text: The source code of a text-mode Arc.
        :param mode: Whether the Arc is written as text or as a graph.
        :param type: Whether the Arc runs on a rack or holds code to import.
        :param project: The key of the project that holds the Arc.
        :returns: The created Arc, or a list of them when ``arc`` is a list.
        :raises ValidationError: If a name or a handle is taken or invalid.
        :raises ValueError: If the Arc has both a graph and a text.
        """
        is_single = not isinstance(arc, Sequence)
        to_create: list[Payload]
        if isinstance(arc, Sequence):
            to_create = list(arc)
        elif arc is not None:
            to_create = [arc]
        else:
            to_create = [
                _PAYLOADS[type](
                    name=name,
                    handle=handle,
                    project=project,
                    source=_source(mode, text, graph),
                )
            ]
        # The Core sets reads and writes at each compile and refuses them at a create,
        # so a retrieved Arc can be created again.
        to_create = [
            a.model_copy(update={"reads": [], "writes": []}) for a in to_create
        ]

        res = self._client.send(
            "/arc/create", _CreateRequest(arcs=to_create), _CreateResponse
        ).arcs
        created = self._sugar(res)
        return created[0] if is_single else created

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        folders: UUID | list[UUID] = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_program: bool = ...,
        include_changes: bool = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Arc: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        folders: UUID | list[UUID] = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_program: bool = ...,
        include_changes: bool = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Arc: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        folders: UUID | list[UUID] = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_program: bool = ...,
        include_changes: bool = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Arc: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        folders: UUID | list[UUID] = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        search_term: str = ...,
        include_program: bool = ...,
        include_changes: bool = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Arc: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        folders: UUID | list[UUID] = ...,
        projects: project_.Key | list[project_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_program: bool = ...,
        include_changes: bool = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Arc]: ...

    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        names: list[str] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_program: bool = False,
        include_changes: bool = False,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Arc | list[Arc]:
        """Retrieves Arcs from the Core. With no arguments, retrieves every Arc.

        Each filter field takes a value, a list of values, or an operator, and an Arc
        must match every field. A plain ``key``, ``name``, or ``handle`` returns
        one Arc.

        :param key: Keeps Arcs with this key.
        :param handle: Keeps Arcs with this handle. Two folders can hold one handle.
        :param name: Keeps Arcs with this name.
        :param folders: Keeps Arcs in any of these folders.
        :param projects: Keeps Arcs in any of these projects.
        :param and_: Keeps Arcs that match every filter in the list.
        :param or_: Keeps Arcs that match any filter in the list.
        :param not_: Keeps Arcs that do not match the filter.
        :param where: A filter tree that the Arcs must also match.
        :param keys: Keeps Arcs with one of these keys.
        :param names: Keeps Arcs with one of these names.
        :param search_term: A fuzzy search term matched against Arc names.
        :param limit: The maximum number of Arcs to retrieve.
        :param order: The order of the Arcs. Defaults to no set order.
        :param after: Retrieves the Arcs past this position in the order: the key of the
            last Arc of the page before, and its value of the order field.
        :param include_program: Whether the Core compiles each automation and sets
            its program. The Core raises an error if any automation fails to compile.
        :param include_changes: Whether the Core sets, on each automation, what changed
            since its task was deployed.
        :param include_status: Whether the Core sets each module's compile status.
        :param one: Returns one Arc for any filter.
        :returns: One Arc for a plain ``key``, ``name``, or ``handle`` or when ``one``
            is set, otherwise a list of Arcs. The list leaves out keys that do not
            exist.
        :raises NotFoundError: If one Arc is wanted and none matches.
        :raises MultipleFoundError: If one Arc is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one Arc is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            name=None if names is None else filter.String(in_=names),
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_program=include_program,
            include_changes=include_changes,
            include_status=include_status,
        )
        res = self._client.send("/arc/retrieve", req, RetrieveResponse)
        arcs = self._sugar(res.arcs)
        return sole("Arc", req, arcs) if single else arcs

    def delete(self, keys: Key | list[Key]) -> None:
        self._client.send(
            "/arc/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def rename(self, key: Key, name: str) -> None:
        """Renames an Arc. Its handle, which links and import paths name it by, stays.

        :param key: The key of the Arc to rename.
        :param name: The new name for the Arc.
        :raises NotFoundError: If no Arc has the key.
        :raises ValidationError: If the name is empty or taken in the folder.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to an Arc, in order, in one transaction.

        :param key: The key of the Arc.
        :param actions: The actions to apply, such as ``arc.set_node`` and
            ``arc.add_edge``. To replace the text of an Arc, use :meth:`set_text`.
        :raises NotFoundError: If no Arc has the key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/arc/dispatch", req, Empty)

    def set_text(self, key: Key, text: str) -> None:
        """Replaces the text of the text-mode Arc with key. Edits that other editors
        make between the read and the write merge into the result.

        :raises NotFoundError: If no Arc has key.
        :raises ValueError: If the Arc is a graph-mode Arc.
        """
        source = self.retrieve(key=key).source
        if not isinstance(source, TextSource):
            raise ValueError(f"Arc {key} is a graph-mode Arc and has no text")
        doc = source.text.doc
        deleted = {(d.id.replica, d.id.counter) for d in doc.deletes}
        actions: list[actions_gen.Action] = [
            actions_gen.delete_char(actions_gen.DeleteCharPayload(id=i.id))
            for i in doc.inserts
            if (i.id.replica, i.id.counter) not in deleted
        ]
        used = {i.id.replica for i in doc.inserts}
        replica = _SEED_REPLICA
        while replica == _SEED_REPLICA or replica in used:
            replica = random.randint(_SEED_REPLICA + 1, _MAX_REPLICA)
        origin = _ROOT
        for counter, char in enumerate(text):
            id_ = crdt.ID(replica=replica, counter=counter)
            payload = actions_gen.InsertCharPayload(
                id=id_, origin=origin, side="right", char=ord(char)
            )
            actions.append(actions_gen.insert_char(payload))
            origin = id_
        self.dispatch(key, actions)

    def update_task(
        self,
        key: Key,
        *,
        rack: rack_.Key | None = None,
        unbind: bool = False,
        performance: Performance | None = None,
        auto_start: bool | None = None,
        use_units: bool = False,
    ) -> task_.Task | None:
        """Changes the task of the automation with key. A field left as None stays as
        it is.

        :param key: The key of the automation.
        :param rack: Binds the automation to the rack, creating its task or moving the
            existing one.
        :param unbind: Removes the automation from its rack and deletes its task. Leave
            the other fields as None when you set it.
        :param performance: Sets how closely the task's runtime holds timer deadlines.
        :param auto_start: Sets whether the task starts when its Driver starts.
        :param use_units: Makes the automation read each channel in the unit of the
            channel, also one that got its unit after the automation first used it.
        :returns: The task, or None after an unbind.
        :raises ValidationError: When unbinding while the task is running, when
            unbinding and setting another field, when setting a task setting of an
            automation with no rack, or when the automation does not compile with the
            units that it must use.
        """
        res = self._client.send(
            "/arc/update-task",
            _UpdateTaskRequest(
                key=key,
                rack=rack,
                unbind=unbind,
                performance=performance,
                auto_start=auto_start,
                use_units=use_units,
            ),
            _UpdateTaskResponse,
        )
        return None if res.task is None else self._tasks.sugar([res.task])[0]

    @overload
    def retrieve_affected_programs(self, *, arc: Key) -> AffectedPrograms: ...

    @overload
    def retrieve_affected_programs(
        self, *, channel: channel_.Key, actions: Sequence[channel_.Action]
    ) -> AffectedPrograms: ...

    @overload
    def retrieve_affected_programs(
        self, *, tasks: Sequence[task_.Key], correct_units: bool = False
    ) -> AffectedPrograms: ...

    def retrieve_affected_programs(
        self,
        *,
        arc: Key | None = None,
        channel: channel_.Key | None = None,
        actions: Sequence[channel_.Action] | None = None,
        tasks: Sequence[task_.Key] | None = None,
        correct_units: bool = False,
    ) -> AffectedPrograms:
        """Retrieves the records whose programs take other numbers, lose samples, or do
        not compile after a change. Changes nothing.

        :param arc: The key of an Arc that would read its channels in their units, as
            update_task with use_units makes it do.
        :param channel: The key of a channel that would get the actions.
        :param actions: The edits of the channel, as for client.channels.dispatch.
        :param tasks: The keys of tasks to deploy. A task that a deploy would refuse
            adds no record.
        :param correct_units: Checks a deploy of tasks with correct_units, as in
            client.tasks.configure.
        :returns: The records whose programs the change affects, and the channels that
            the tasks can take from other tasks.
        :raises NotFoundError: When the Arc, the channel, or a task does not exist.
        :raises ValidationError: When an action is not valid.
        """
        return self._client.send(
            "/arc/affected-programs",
            _AffectedProgramsRequest(
                arc=arc,
                channel=channel,
                actions=None if actions is None else list(actions),
                tasks=None if tasks is None else list(tasks),
                correct_units=correct_units,
            ),
            AffectedPrograms,
        )

    def _sugar(self, payloads: list[Payload]) -> list[Arc]:
        return [_ARCS[p.type].model_validate(p, from_attributes=True) for p in payloads]
