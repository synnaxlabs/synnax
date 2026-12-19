#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import copy
import functools
import inspect
from collections.abc import Callable, Coroutine
from typing import Concatenate, ParamSpec, Protocol, TypeVar, overload

from alamos.environment import Environment
from alamos.log import NOOP_LOGGER, Logger
from alamos.meta import InstrumentationMeta
from alamos.trace import NOOP_TRACER, Tracer


class Instrumentation:
    """Instrumentation holds a logger and a tracer. Create one per application, pass it
    into services, and use NOOP as the default argument. child creates the
    instrumentation of a part of the application, with a path that extends its parent's.
    """

    Meta: InstrumentationMeta
    """Metadata about the instrumentation."""
    L: Logger
    """The logger for this instrumentation."""
    T: Tracer
    """The tracer for this instrumentation."""

    def __init__(
        self,
        *,
        key: str,
        service_name: str | None = None,
        logger: Logger = NOOP_LOGGER,
        tracer: Tracer = NOOP_TRACER,
    ):
        self.Meta = InstrumentationMeta(
            key=key,
            path=key,
            service_name=service_name,
        )
        self.L = logger.child_(self.Meta)
        self.T = tracer.child_(self.Meta)

    def child(self, key: str) -> Instrumentation:
        """
        Creates a child of this instrumentation with the given key.

        :param key: The key to set on the child. If the parent's path is "parent" and
            the provided key is "child", the child's path will be "parent.child". We
            recommend keeping this key unique within the children of the parent, as name
            conflicts may cause unexpected behavior.
        :returns: A new child Instrumentation.
        """
        ins = copy.copy(self)
        ins.Meta = self.Meta.child_(key)
        ins.L = self.L.child_(ins.Meta)
        ins.T = self.T.child_(ins.Meta)
        return ins


NOOP = Instrumentation(key="")
"""
Instrumentation that does nothing, for use as the default of an instrumentation field
or function argument.
"""


class _Traceable(Protocol):
    instrumentation: Instrumentation


_P = ParamSpec("_P")
_R = TypeVar("_R")
_T = TypeVar("_T", bound=_Traceable)


class _Decorator(Protocol):
    @overload
    def __call__(
        self, f: Callable[Concatenate[_T, _P], Coroutine[object, object, _R]], /
    ) -> Callable[Concatenate[_T, _P], Coroutine[object, object, _R]]: ...

    @overload
    def __call__(
        self, f: Callable[Concatenate[_T, _P], _R], /
    ) -> Callable[Concatenate[_T, _P], _R]: ...


def trace(env: Environment, *, key: str | None = None) -> _Decorator:
    """
    Trace the given method on the class. The class must have an `instrumentation`
    attribute of type Instrumentation. Supports both sync and async methods. An
    exception raised by the method is recorded on the span and then re-raised.

    :param key: The key of the span. Defaults to the name of the method.
    :param env: The environment to run this span under. If the Tracer's environment
        filter rejects the env, the method runs under a no-op span.
    """

    @overload
    def decorator(
        f: Callable[Concatenate[_T, _P], Coroutine[object, object, _R]],
    ) -> Callable[Concatenate[_T, _P], Coroutine[object, object, _R]]: ...

    @overload
    def decorator(
        f: Callable[Concatenate[_T, _P], _R],
    ) -> Callable[Concatenate[_T, _P], _R]: ...

    def decorator(
        f: Callable[Concatenate[_T, _P], object],
    ) -> Callable[Concatenate[_T, _P], object]:
        span_key = f.__name__ if key is None else key
        if inspect.iscoroutinefunction(f):

            @functools.wraps(f)
            async def async_wrapper(
                self: _T, /, *args: _P.args, **kwargs: _P.kwargs
            ) -> object:
                with self.instrumentation.T.trace(span_key, env=env) as span:
                    try:
                        return await f(self, *args, **kwargs)
                    except Exception as e:
                        span.record_exception(e)
                        raise

            return async_wrapper

        @functools.wraps(f)
        def wrapper(self: _T, /, *args: _P.args, **kwargs: _P.kwargs) -> object:
            with self.instrumentation.T.trace(span_key, env=env) as span:
                try:
                    return f(self, *args, **kwargs)
                except Exception as e:
                    span.record_exception(e)
                    raise

        return wrapper

    return decorator
