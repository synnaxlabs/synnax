#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload
from uuid import uuid4

from pydantic import BaseModel, Field

import synnax.ranger.types_gen as ranger
from freighter import UnaryClient
from synnax.exceptions import NotFoundError, ValidationError
from synnax.ranger.kv.payload import Pair
from x import patch
from x.lists import normalize


class _RetrieveRequest(BaseModel):
    range: ranger.Key
    keys: list[str]


class _RetrieveResponse(BaseModel):
    pairs: list[Pair] = Field(default_factory=list)


class _CreateRequest(BaseModel):
    pairs: list[Pair]
    dispatch_key: str


class _SetAction(BaseModel):
    type: Literal["set"] = "set"
    set: patch.Set


class _DispatchRequest(BaseModel):
    key: str
    dispatch_key: str
    actions: list[_SetAction]


class _DeleteRequest(BaseModel):
    range: ranger.Key
    keys: list[str]


class _EmptyResponse(BaseModel): ...


class Client:
    _client: UnaryClient
    _rng_key: ranger.Key

    def __init__(self, *, rng: ranger.Key, client: UnaryClient) -> None:
        self._client = client
        self._rng_key = rng

    @overload
    def get(self, keys: str) -> str: ...

    @overload
    def get(self, keys: list[str]) -> dict[str, str]: ...

    def get(self, keys: str | list[str]) -> dict[str, str] | str:
        """Retrieves values by key. An empty list retrieves every pair.

        :raises NotFoundError: If a key has no pair on the range.
        """
        req = _RetrieveRequest(range=self._rng_key, keys=normalize(keys))
        res = self._client.send("/range/kv/retrieve", req, _RetrieveResponse)
        if isinstance(keys, str):
            return res.pairs[0].value
        return {pair.key: pair.value for pair in res.pairs}

    @overload
    def create(self, key: str, value: Any) -> None: ...

    @overload
    def create(self, key: dict[str, Any]) -> None: ...

    def create(self, key: str | dict[str, Any], value: Any = None) -> None:
        """Creates pairs on the range. Change the value of a pair with set.

        :raises ValidationError: If the range has a pair with one of the keys.
        """
        items = {key: value} if isinstance(key, str) else key
        pairs = [Pair(range=self._rng_key, key=k, value=v) for k, v in items.items()]
        req = _CreateRequest(pairs=pairs, dispatch_key=str(uuid4()))
        self._client.send("/range/kv/create", req, _EmptyResponse)

    def set(self, key: str, value: Any) -> None:
        """Sets the value of the pair with the key.

        :raises NotFoundError: If the range has no pair with the key.
        """
        pair = Pair(range=self._rng_key, key=key, value=value)
        req = _DispatchRequest(
            key=f"{self._rng_key}<--->{key}",
            dispatch_key=str(uuid4()),
            actions=[_SetAction(set=patch.Set(path=["value"], value=pair.value))],
        )
        self._client.send("/range/kv/dispatch", req, _EmptyResponse)

    def delete(self, keys: str | list[str]) -> None:
        req = _DeleteRequest(range=self._rng_key, keys=normalize(keys))
        self._client.send("/range/kv/delete", req, _EmptyResponse)

    def __getitem__(self, key: str) -> str:
        return self.get(key)

    def __setitem__(self, key: str, value: Any) -> None:
        """Sets the value of the pair with the key, and creates the pair when the range
        has none. When another client creates the pair first, sets its value.
        """
        try:
            self.set(key, value)
            return
        except NotFoundError:
            pass
        try:
            self.create(key, value)
        except ValidationError as create_err:
            try:
                self.set(key, value)
            except NotFoundError:
                raise create_err from None

    def __delitem__(self, key: str) -> None:
        self.delete(key)
