#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import overload

from pydantic import BaseModel, Field

from freighter import UnaryClient
from synnax import channel, framer as framer_, project as project_
from synnax.control.controller import Controller
from x.control import Authority, CrudeAuthority, State
from x.params import deprecate_positional, require_named_params

_RETRIEVE_ENDPOINT = "/control/retrieve"


class _RetrieveRequest(BaseModel):
    keys: list[channel.Key] = Field(default_factory=list)


class _RetrieveResponse(BaseModel):
    states: list[State[channel.Key]] = Field(default_factory=list)


class Client:
    """Central client for control related tasks in the Synnax client, primarily used for
    acquiring control to run sequences.
    """

    framer: framer_.Client
    retriever: channel.Retriever
    client: UnaryClient

    def __init__(
        self,
        *,
        framer: framer_.Client,
        channels: channel.Retriever,
        client: UnaryClient,
    ) -> None:
        self.framer = framer
        self.retriever = channels
        self.client = client

    @overload
    def retrieve(self, *, key: channel.Key) -> State[channel.Key] | None: ...

    @overload
    def retrieve(
        self, *, name: str, project: project_.Lookup | None = None
    ) -> State[channel.Key] | None: ...

    @overload
    def retrieve(self, *, keys: list[channel.Key]) -> list[State[channel.Key]]: ...

    @overload
    def retrieve(
        self, *, names: list[str], project: project_.Lookup | None = None
    ) -> list[State[channel.Key]]: ...

    @overload
    def retrieve(self) -> list[State[channel.Key]]: ...

    @require_named_params(example_params=("name", "'valve_cmd'"))
    def retrieve(
        self,
        *,
        key: channel.Key | None = None,
        name: str | None = None,
        keys: list[channel.Key] | None = None,
        names: list[str] | None = None,
        project: project_.Lookup | None = None,
    ) -> State[channel.Key] | list[State[channel.Key]] | None:
        """Retrieves the current control state of channels in the cluster.

        :param key: Read the state of a single channel by key.
        :param name: Read the state of a single channel by name.
        :param keys: Read the state of several channels by key.
        :param names: Read the state of several channels by name.
        :param project: The project to read each channel name in: its key, its name, or
            the project. A name starts at the top of the project or of the Core-wide
            part. Without it, a name that several projects hold fails with a
            MultipleFoundError. A channel key needs no project.
        :returns: A single state, or None when the channel is uncontrolled, if key or
            name is given. Otherwise one state per controlled channel, with
            uncontrolled channels absent. Passing nothing reads every controlled
            channel in the cluster.
        :raises NotFoundError: If the channel given by key or name does not exist, or if
            the project of a name does not exist.
        :raises MultipleFoundError: If several projects hold a channel at a name, and no
            project is given.
        """
        retriever = self.retriever.in_project(project)
        single = key if key is not None else name
        if single is not None:
            resolved = retriever.look_up(single)[0]
            states = self._exec_retrieve([resolved.key])
            return states[0] if len(states) > 0 else None
        if keys is None and names is not None:
            keys = [ch.key for ch in retriever.retrieve(names)]
        if keys is None:
            return self._exec_retrieve([])
        # An empty key set reads the whole cluster, so it must not reach the Core here.
        return self._exec_retrieve(keys) if len(keys) > 0 else []

    def _exec_retrieve(self, keys: list[channel.Key]) -> list[State[channel.Key]]:
        return self.client.send(
            _RETRIEVE_ENDPOINT, _RetrieveRequest(keys=keys), _RetrieveResponse
        ).states

    @deprecate_positional("read", "write", "write_authorities")
    def acquire(
        self,
        name: str,
        *,
        read: channel.Params | None,
        write: channel.Params | None,
        write_authorities: CrudeAuthority | list[CrudeAuthority] = Authority.ABSOLUTE,
        project: project_.Lookup | None = None,
    ) -> Controller:
        """Opens a new controller for executing control sequences. We recommend using
        this method under a context manager to ensure that the controller is properly
        closed after use.

        :param name: A human-readable name for the controller to identify it across
        Synnax.
        :param read: The channels that the controller reads to make control decisions.
        The controller cannot read any other channel.
        :param write: A list of channels that the controller will need to write to
        during operation. Any channels not on this list will not be writable by the
        controller.
        :param write_authorities: The authority that the controller holds on each
        channel of write: one authority for all of them, or one for each channel, in
        the same order.
        :param project: The project to read each channel name in, here and in the calls
        of the controller: its key, its name, or the project. A name starts at the top
        of the project or of the Core-wide part. Without it, a name that several
        projects hold fails with a MultipleFoundError. A channel key needs no project.
        """
        return Controller(
            name=name,
            write=write,
            read=read,
            frame_client=self.framer,
            retriever=self.retriever.in_project(project),
            write_authorities=write_authorities,
        )
