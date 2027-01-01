#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

# On Python 3.15 and later, pandas loads on first use. Older versions ignore this.
__lazy_modules__ = ["pandas"]

import copy
import json
import operator
import sys
import uuid
from collections.abc import Callable, Iterable, Iterator, Sequence
from datetime import datetime
from itertools import islice, repeat
from types import UnionType
from typing import (
    Any,
    Final,
    Protocol,
    TypeAlias,
    TypeIs,
    Union,
    get_args,
    get_origin,
    overload,
    override,
)

import numpy as np
import numpy.typing as npt
import pandas as pd
from pydantic import BaseModel, Field, GetCoreSchemaHandler, JsonValue, TypeAdapter
from pydantic_core import core_schema

from x.codec import Bytes
from x.interop import ArrayOperators
from x.params import deprecate_positional
from x.telem.alignment import Alignment, CrudeAlignment
from x.telem.bounds import Bounds
from x.telem.data_type import CrudeDataType, DataType
from x.telem.size import Size
from x.telem.time_range import CrudeTimeRange, TimeRange
from x.telem.time_span import TimeSpan
from x.telem.timestamp import Timestamp

_VARIABLE_LENGTH_PREFIX_SIZE = 4
_BYTES_TYPES = (DataType.BYTES, DataType.VIDEO)
# NumPy wraps a datetime64 of these units that overflows nanoseconds instead of raising:
# years and months in every release, and each unit coarser than nanoseconds before 2.5.
_WRAPPING_UNITS = (
    {"Y", "M"}
    if np.lib.NumpyVersion(np.__version__) >= "2.5.0"
    else {"Y", "M", "W", "D", "h", "m", "s", "ms", "us"}
)

SampleValue: TypeAlias = (
    np.number | np.bool_ | uuid.UUID | Timestamp | bytes | JsonValue
)
"""A sample of a series whose data type is known only at runtime."""


def _encode_samples(samples: list[Any], data_type: DataType) -> bytes:
    if data_type == DataType.JSON:
        try:
            parts = [json.dumps(d, allow_nan=False).encode("utf-8") for d in samples]
        except ValueError as e:
            raise ValueError(
                "[Series] - a JSON sample cannot hold NaN or infinity. A missing value "
                "in a pandas float column is NaN."
            ) from e
        return _encode_variable(parts)
    if data_type == DataType.STRING:
        return _encode_variable([str(d).encode("utf-8") for d in samples])
    if data_type == DataType.TIMESTAMP:
        return np.array([Timestamp(d) for d in samples], dtype=np.int64).tobytes()
    if data_type == DataType.UUID:
        uuids = [d for d in samples if isinstance(d, uuid.UUID)]
        if len(uuids) != len(samples):
            raise TypeError("[Series] - a UUID series accepts only UUIDs")
        return b"".join(d.bytes for d in uuids)
    if data_type in _BYTES_TYPES:
        parts = [d for d in samples if isinstance(d, bytes)]
        if len(parts) != len(samples):
            raise TypeError(f"[Series] - a {data_type} series accepts only bytes")
        return _encode_variable(parts)
    return np.array(samples, dtype=data_type.np).tobytes()


def _encode_variable(parts: list[bytes]) -> bytes:
    return b"".join(
        len(p).to_bytes(_VARIABLE_LENGTH_PREFIX_SIZE, "little") + p for p in parts
    )


def _variable_spans(data: bytes) -> Iterator[tuple[int, int]]:
    offset = 0
    while offset + _VARIABLE_LENGTH_PREFIX_SIZE <= len(data):
        length = int.from_bytes(
            data[offset : offset + _VARIABLE_LENGTH_PREFIX_SIZE], "little"
        )
        offset += _VARIABLE_LENGTH_PREFIX_SIZE
        yield offset, offset + length
        offset += length


def _iter_variable(data: bytes) -> Iterator[bytes]:
    return (data[start:end] for start, end in _variable_spans(data))


class _Codec[T](Protocol):
    def get(self, data: bytes, index: int) -> T: ...

    def iter(self, data: bytes) -> Iterator[T]: ...


class _NumericCodec[N: np.number | np.bool_]:
    def __init__(self, scalar: type[N]) -> None:
        self._scalar = scalar

    def get(self, data: bytes, index: int) -> N:
        return self._scalar(np.frombuffer(data, self._scalar)[index])

    def iter(self, data: bytes) -> Iterator[N]:
        samples: np.ndarray[tuple[int], np.dtype[N]] = np.frombuffer(data, self._scalar)
        return iter(samples)


class _TimestampCodec:
    def get(self, data: bytes, index: int) -> Timestamp:
        return Timestamp(np.frombuffer(data, np.int64)[index])

    def iter(self, data: bytes) -> Iterator[Timestamp]:
        samples: np.ndarray[tuple[int], np.dtype[np.int64]] = np.frombuffer(
            data, np.int64
        )
        return (Timestamp(s) for s in samples)


class _UUIDCodec:
    def get(self, data: bytes, index: int) -> uuid.UUID:
        size = DataType.UUID.density
        count = size.sample_count(len(data))
        if not -count <= index < count:
            raise IndexError(f"[Series] - Index {index} out of bounds")
        start = size.size_span(index % count)
        return uuid.UUID(bytes=data[start : start + size])

    def iter(self, data: bytes) -> Iterator[uuid.UUID]:
        size = DataType.UUID.density
        return (
            uuid.UUID(bytes=data[start : start + size])
            for start in range(0, len(data), size)
        )


class _VariableCodec[U: SampleValue]:
    def __init__(self, decode: Callable[[bytes], U]) -> None:
        self._decode = decode

    def get(self, data: bytes, index: int) -> U:
        for i, (start, end) in enumerate(_variable_spans(data)):
            if i == index:
                return self._decode(data[start:end])
        raise IndexError(f"[Series] - Index {index} out of bounds")

    def iter(self, data: bytes) -> Iterator[U]:
        return (self._decode(s) for s in _iter_variable(data))


def _decode_string(sample: bytes) -> str:
    return sample.decode("utf-8")


_JSON: TypeAdapter[JsonValue] = TypeAdapter(JsonValue)

_CODECS: dict[DataType, _Codec[SampleValue]] = {
    DataType.FLOAT64: _NumericCodec(np.float64),
    DataType.FLOAT32: _NumericCodec(np.float32),
    DataType.INT64: _NumericCodec(np.int64),
    DataType.INT32: _NumericCodec(np.int32),
    DataType.INT16: _NumericCodec(np.int16),
    DataType.INT8: _NumericCodec(np.int8),
    DataType.UINT64: _NumericCodec(np.uint64),
    DataType.UINT32: _NumericCodec(np.uint32),
    DataType.UINT16: _NumericCodec(np.uint16),
    DataType.UINT8: _NumericCodec(np.uint8),
    DataType.BOOLEAN: _NumericCodec(np.bool_),
    DataType.TIMESTAMP: _TimestampCodec(),
    DataType.UUID: _UUIDCodec(),
    DataType.STRING: _VariableCodec(_decode_string),
    DataType.JSON: _VariableCodec(_JSON.validate_json),
    DataType.BYTES: _VariableCodec(bytes),
    DataType.VIDEO: _VariableCodec(bytes),
}

_SAMPLE_TYPES: dict[DataType, type] = {
    DataType.FLOAT64: np.float64,
    DataType.FLOAT32: np.float32,
    DataType.INT64: np.int64,
    DataType.INT32: np.int32,
    DataType.INT16: np.int16,
    DataType.INT8: np.int8,
    DataType.UINT64: np.uint64,
    DataType.UINT32: np.uint32,
    DataType.UINT16: np.uint16,
    DataType.UINT8: np.uint8,
    DataType.BOOLEAN: np.bool_,
    DataType.TIMESTAMP: Timestamp,
    DataType.UUID: uuid.UUID,
    DataType.STRING: str,
    DataType.BYTES: bytes,
    DataType.VIDEO: bytes,
}


def _holds[U: SampleValue](series: Series, sample_type: type[U]) -> TypeIs[Series[U]]:
    held = _SAMPLE_TYPES.get(series.data_type)
    return held is not None and issubclass(held, sample_type)


def _data_types(annotation: object) -> set[DataType]:
    """:returns: The data types whose samples are all of the annotated type.
    :raises TypeError: If the annotation is not a class, a union, or JsonValue.
    """
    if annotation == JsonValue:
        return {DataType.JSON} | _data_types(str | bool | int | float)
    if isinstance(annotation, UnionType) or get_origin(annotation) is Union:
        return set().union(*(_data_types(a) for a in get_args(annotation)))
    if isinstance(annotation, type):
        return {dt for dt, t in _SAMPLE_TYPES.items() if issubclass(t, annotation)}
    raise TypeError(f"[Series] - cannot validate samples of {annotation}")


class _Payload(BaseModel):
    time_range: TimeRange | None = None
    data_type: DataType
    data: Bytes
    alignment: Alignment = Alignment(0, 0)
    alignment_multiple: int = 1
    clock: int = Field(default=0, exclude_if=lambda c: c == 0)
    unit_key: int = Field(default=0, exclude_if=lambda u: u == 0)


def _from_payload(p: _Payload) -> Series:
    return Series(
        p.data,
        data_type=p.data_type,
        time_range=p.time_range,
        alignment=p.alignment,
        alignment_multiple=p.alignment_multiple,
        clock=p.clock,
        unit_key=p.unit_key,
    )


def _to_payload(s: Series) -> _Payload:
    return _Payload(
        time_range=s.time_range,
        data_type=s.data_type,
        data=s.data,
        alignment=s.alignment,
        alignment_multiple=s.alignment_multiple,
        clock=s.clock,
        unit_key=s.unit_key,
    )


class Series[T: SampleValue = SampleValue](ArrayOperators):
    """Series is a strongly typed array of telemetry samples backed by an underlying
    binary buffer. It is interoperable with np.ndarray, meaning that it can be safely
    passed as an argument to any function/method that accepts a numpy array.

    T is the type of each sample. A constructed Series holds any SampleValue, and
    as_ narrows it to one sample type.

    Series also have an optional 'time_range' property that can be used to define the
    time range occupied by the Series' data. This property is guaranteed to be defined
    when reading data from a Synnax cluster, and is particularly useful for
    understanding the alignment of samples in relation to another series. This is
    especially relevant in the context of a Frame (framer.Frame).
    """

    time_range: TimeRange | None
    """An optional property defines the time range occupied by the
    Series' data. This property is guaranteed to be defined when reading data from
    a Synnax cluster, and is particularly useful for understanding the alignment of
    samples in relation to another series. This is especially relevant in the context
    of a Frame (framer.Frame). When set by the Cluster, the start of the time range
    represents the timestamp of the first sample in the array (inclusive), while the
    end of the time range is set to the nanosecond AFTER the last sample in the array
    (exclusive).
    """
    data_type: DataType
    """The data type of the Series"""
    data: bytes
    """The underlying buffer"""
    alignment: Alignment
    """The alignment of the Series, representing the position within an array of
    arrays
    """
    alignment_multiple: int
    """The number of alignment steps between consecutive samples. Above one when the
    Core reduced the Series from a longer one."""
    clock: int
    """The key of the clock that timed the samples. Zero means no clock."""
    unit_key: int
    """The key of the unit of the samples, among the units of their channel. Zero is the
    unit of the samples from before the channel had one."""
    unit: str
    """The unit of the samples, such as psi. A read sets it, and it is empty when the
    samples have no unit. No payload holds it."""
    target_unit: str | None
    """The unit that a read asked for, when the samples do not convert to it. It is None
    for every other series. No payload holds it."""
    # _scope names the frame that the alignments hold in, or is None when they name the
    # same samples in every frame. No payload holds it.
    _scope: uuid.UUID | None
    _len_cache: int | None

    def __len__(self) -> int:
        if not self.data_type.is_variable:
            return self.data_type.density.sample_count(len(self.data))
        if self._len_cache is None:
            self._len_cache = sum(1 for _ in _variable_spans(self.data))
        return self._len_cache

    @deprecate_positional("data_type", "time_range", "alignment", "alignment_multiple")
    def __init__(
        self: Series[SampleValue],
        data: CrudeSeries,
        *,
        data_type: CrudeDataType | None = None,
        time_range: CrudeTimeRange | None = None,
        alignment: CrudeAlignment | None = None,
        alignment_multiple: int | None = None,
        clock: int | None = None,
        unit_key: int | None = None,
        unit: str | None = None,
        target_unit: str | None = None,
    ):
        if data_type is not None:
            data_type = DataType(data_type)
        align = None if alignment is None else Alignment(alignment)
        scope: uuid.UUID | None = None
        if isinstance(data, MultiSeries):
            if len(data.series) != 1:
                raise ValueError(
                    "[Series] - MultiSeries with more than one series cannot be "
                    "converted to a Series"
                )
            data = data.series[0]
        if isinstance(
            data, (Timestamp, int, float, np.number, np.bool_, np.datetime64)
        ):
            data_type = data_type or DataType(data)
            data_ = _encode_samples([data], data_type)
        elif isinstance(data, Series):
            if data_type is not None and data_type != data.data_type:
                data = data.astype(data_type)
            data_type = data.data_type
            data_ = data.data
            time_range = data.time_range if time_range is None else time_range
            align = data.alignment if align is None else align
            if alignment_multiple is None:
                alignment_multiple = data.alignment_multiple
            if clock is None:
                clock = data.clock
            if unit_key is None:
                unit_key = data.unit_key
            if unit is None:
                unit = data.unit
            if target_unit is None:
                target_unit = data.target_unit
            scope = data._scope if align == data.alignment else None
        elif isinstance(data, np.ndarray) or _is_pandas_series(data):
            arr: np.ndarray
            if _is_pandas_series(data):
                arr, text = _from_pandas(data)
                data_type = data_type or text
            else:
                arr = data
            if arr.dtype.kind == "O":
                samples = arr.tolist()
                has_none = any(map(operator.is_, samples, repeat(None)))
                if data_type is None:
                    present = [s for s in samples if s is not None] if has_none else []
                    data_type = DataType(present or samples)
                # None is JSON null, and a missing value for any other type.
                if data_type != DataType.JSON and has_none:
                    raise _missing_values(data)
                data_ = _encode_samples(samples, data_type)
            else:
                data_type = data_type or DataType(arr.dtype)
                if arr.dtype.kind == "M":
                    arr = _to_nanoseconds(arr)
                if data_type.has_np:
                    data_ = arr.astype(data_type.np).tobytes()
                else:
                    data_ = _encode_samples(arr.tolist(), data_type)
        elif isinstance(data, list):
            data_type = data_type or DataType(data)
            data_ = _encode_samples(data, data_type)
        elif isinstance(data, (str, dict, uuid.UUID)):
            data_type = data_type or DataType([data])
            data_ = _encode_samples([data], data_type)
        else:
            if data_type is None:
                raise ValueError(
                    "[Series] - data_type must be specified if a buffer is given",
                )
            data_type = DataType(data_type)
            data_ = data
        self.data_type = data_type
        self.data = data_
        self.time_range = (
            time_range
            if time_range is None or isinstance(time_range, TimeRange)
            else TimeRange(time_range)
        )
        self.alignment = Alignment(0) if align is None else align
        self.alignment_multiple = (
            1 if alignment_multiple is None else alignment_multiple
        )
        self.clock = 0 if clock is None else clock
        self.unit_key = 0 if unit_key is None else unit_key
        self.unit = "" if unit is None else unit
        self.target_unit = target_unit
        self._scope = scope
        self._codec: Final[_Codec[T]] = _CODECS[data_type]
        self._len_cache = None

    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: object, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        payload = handler.generate_schema(_Payload)
        serialization = core_schema.plain_serializer_function_ser_schema(
            _to_payload, return_schema=payload
        )
        validation = core_schema.union_schema(
            [
                core_schema.is_instance_schema(cls),
                core_schema.no_info_after_validator_function(_from_payload, payload),
            ],
        )
        args = get_args(source_type)
        if not args or args[0] == SampleValue:
            validation["serialization"] = serialization
            return validation
        data_types = _data_types(args[0])

        def check(series: Series) -> Series:
            if series.data_type in data_types:
                return series
            raise ValueError(
                f"[Series] - a {series.data_type} series does not hold samples of "
                f"type {args[0]}"
            )

        return core_schema.no_info_after_validator_function(
            check, validation, serialization=serialization
        )

    def as_[U: SampleValue](self, sample_type: type[U]) -> Series[U]:
        """Narrows the sample type of the Series.

        :param sample_type: The type of each sample, such as np.float64, Timestamp,
            str, bytes, or uuid.UUID.
        :returns: The same Series, typed to hold samples of sample_type.
        :raises TypeError: If the data type of the Series does not hold samples of
            sample_type.
        """
        if _holds(self, sample_type):
            return self
        raise TypeError(
            f"[Series] - a {self.data_type} series does not hold samples of type "
            f"{sample_type.__name__}"
        )

    @override
    def __array__(
        self, dtype: np.dtype | None = None, copy: bool | None = None
    ) -> np.ndarray:
        """Implemented so that the Series can be passed around as a numpy array. See
        https://numpy.org/doc/stable/user/basics.interoperability.html#the-array-method.
        """
        if not self.data_type.has_np:
            dt = self.data_type
            raise ValueError(f"""
                [Series] - {dt} does not have a numpy equivalent, so it can't
                be interpreted as a numpy array.
                """)

        arr = np.frombuffer(self.data, dtype=self.data_type.np)
        if dtype is not None and dtype != arr.dtype:
            arr = arr.astype(dtype, copy=True)
        elif copy:
            arr = arr.copy()
        return arr

    @overload
    def to_numpy[N: np.number | np.bool_](
        self: Series[N], dtype: None = None, *, copy: bool | None = None
    ) -> npt.NDArray[N]: ...

    @overload
    def to_numpy(
        self, dtype: np.dtype | None = None, *, copy: bool | None = None
    ) -> np.ndarray: ...

    @deprecate_positional("copy")
    def to_numpy(
        self, dtype: np.dtype | None = None, *, copy: bool | None = None
    ) -> np.ndarray:
        """Converts the Series to a numpy array. This is necessary for matplotlib
        interop.
        """
        return self.__array__(dtype=dtype, copy=copy)

    @overload
    def __getitem__(self, index: int) -> T: ...

    @overload
    def __getitem__(self, index: slice) -> Series[T]: ...

    def __getitem__(self, index: int | slice) -> T | Series[T]:
        if isinstance(index, slice):
            return self._slice(index)
        if index < 0 and self.data_type.is_variable:
            index += len(self)
        return self._codec.get(self.data, index)

    def _slice(self, index: slice) -> Series[T]:
        start, stop, step = index.indices(len(self))
        if step < 1:
            raise ValueError(
                "[Series] - a slice step must be positive, as a Series needs "
                "increasing alignments"
            )
        if self.data_type.is_variable:
            view = memoryview(self.data)
            data = b"".join(
                view[s - _VARIABLE_LENGTH_PREFIX_SIZE : e]
                for s, e in islice(_variable_spans(self.data), start, stop, step)
            )
        else:
            density = int(self.data_type.density)
            samples = np.frombuffer(self.data, np.uint8).reshape(-1, density)
            data = samples[start:stop:step].tobytes()
        sliced = copy.copy(self)
        sliced.data = data
        sliced.alignment = Alignment(
            int(self.alignment) + start * self.alignment_multiple
        )
        sliced.alignment_multiple = self.alignment_multiple * step
        sliced._len_cache = None
        return sliced

    def __iter__(self) -> Iterator[T]:
        return self._codec.iter(self.data)

    @override
    def __str__(self) -> str:
        return str(list(self))

    @override
    def __repr__(self) -> str:
        return (
            f"Series(data_type={self.data_type!r}, len={len(self)}, "
            f"time_range={self.time_range!r}, alignment={self.alignment!r})"
        )

    @property
    def size(self) -> Size:
        """:returns: A Size representing the number of bytes in the Series' data."""
        return Size(len(self.data))

    @property
    def alignment_bounds(self) -> Bounds:
        """:returns: The bounds of alignments covered by this Series.

        The lower bound is the alignment of the first sample (inclusive), and the
        upper bound is the alignment just after the last sample (exclusive).
        This represents the range [alignment, alignment + length * alignment_multiple).
        """
        return Bounds(
            lower=int(self.alignment),
            upper=int(self.alignment) + len(self) * self.alignment_multiple,
        )

    def astype(self, data_type: CrudeDataType) -> Series:
        """Converts the Series to data_type. Numeric and timestamp types convert to
        each other. They and STRING convert to JSON, where each sample is a JSON number,
        boolean, or string. BYTES and VIDEO convert to each other with no change to
        their samples.

        :raises TypeError: When the Series cannot convert to data_type.
        :raises ValueError: When data_type names no data type, or when a sample
            converted to JSON is NaN or infinity.
        """
        data_type = DataType(data_type)
        data: list[Any] | np.ndarray
        if self.data_type.has_np and data_type.has_np:
            data = self.__array__().astype(data_type.np)
        elif self.data_type.has_np and data_type == DataType.JSON:
            data = self.__array__()
        elif (self.data_type == DataType.STRING and data_type == DataType.JSON) or (
            self.data_type in _BYTES_TYPES and data_type in _BYTES_TYPES
        ):
            data = list(self)
        else:
            raise TypeError(
                f"[Series] - Cannot convert a {self.data_type} series to {data_type}"
            )
        converted = Series(
            data=data,
            data_type=data_type,
            time_range=self.time_range,
            alignment=self.alignment,
            alignment_multiple=self.alignment_multiple,
            clock=self.clock,
            unit_key=self.unit_key,
            unit=self.unit,
            target_unit=self.target_unit,
        )
        converted._scope = self._scope
        return converted

    def to_datetime(self) -> list[datetime]:
        samples: Iterable[np.int64] = self.__array__()
        return [pd.Timestamp(t).to_pydatetime() for t in samples]


def _from_pandas(data: pd.Series) -> tuple[np.ndarray, DataType | None]:
    """Returns the samples of a pandas column as a NumPy array, and STRING when the
    column holds text.

    :raises ValueError: When a column with no NumPy dtype has missing values.
    """
    dtype = data.dtype
    if isinstance(dtype, pd.DatetimeTZDtype):
        return data.dt.tz_convert(None).to_numpy(), None
    if isinstance(dtype, np.dtype) and dtype.kind != "O":
        return data.to_numpy(), None
    # None stays, since it is JSON null. Series refuses it for other types.
    missing = data.isna().to_numpy()
    if missing.any():
        values = data.to_numpy(dtype=object)[missing]
        if any(v is not None for v in values):
            raise _missing_values(data)
    if isinstance(dtype, pd.StringDtype):
        return data.to_numpy(dtype=object), DataType.STRING
    np_dtype = getattr(dtype, "numpy_dtype", None)
    if isinstance(np_dtype, np.dtype):
        return data.to_numpy(dtype=np_dtype), None
    return data.to_numpy(dtype=object), None


def _to_nanoseconds(arr: np.ndarray) -> np.ndarray:
    out = arr.astype("datetime64[ns]")
    if np.datetime_data(arr.dtype)[0] in _WRAPPING_UNITS:
        present = ~np.isnat(arr)
        if (out[present].astype(arr.dtype) != arr[present]).any():
            raise OverflowError("Overflow when converting between datetime64 units")
    return out


def _missing_values(data: object) -> ValueError:
    if not _is_pandas_series(data):
        return ValueError("[Series] - array has missing values")
    name = "" if data.name is None else f" {data.name!r}"
    return ValueError(f"[Series] - pandas column{name} has missing values")


def _is_pandas_series(data: object) -> TypeIs[pd.Series]:
    # A value cannot be a pandas Series while pandas is not loaded, and the check keeps
    # pandas unloaded.
    return "pandas" in sys.modules and isinstance(data, pd.Series)


type TypedCrudeSeries = Series | pd.Series | np.ndarray


def to_float(value: SampleValue) -> float:
    """Converts a sample from a numeric channel to a float.

    :raises TypeError: If the sample is not numeric.
    """
    if isinstance(value, (int, float, np.number, np.bool_)):
        return float(value)
    raise TypeError(f"Expected a numeric sample, got {value!r}")


def to_int(value: SampleValue) -> int:
    """Converts a sample from an integer or timestamp channel to an int.

    :raises TypeError: If the sample is not an integer.
    """
    if isinstance(value, (int, np.integer, np.bool_)):
        return int(value)
    raise TypeError(f"Expected an integer sample, got {value!r}")


CrudeSample: TypeAlias = (
    np.number
    | np.bool_
    | np.datetime64
    | str
    | uuid.UUID
    | dict[str, Any]
    | float
    | int
    | Timestamp
)
"""A single sample that a Series can be built from."""

_CrudeSampleList: TypeAlias = (
    list[float]
    | list[int]
    | list[bool]
    | list[str]
    | list[bytes]
    | list[dict[str, Any]]
    | list[uuid.UUID]
    | list[Timestamp]
    | list[np.datetime64]
    # list is invariant, so each NumPy scalar type that DataType supports needs its
    # own member. list[np.number] takes a typed list that mixes them.
    | list[np.float64]
    | list[np.float32]
    | list[np.int64]
    | list[np.int32]
    | list[np.int16]
    | list[np.int8]
    | list[np.uint64]
    | list[np.uint32]
    | list[np.uint16]
    | list[np.uint8]
    | list[np.bool_]
    | list[np.number[Any]]
)

type CrudeSeries = (
    Series
    | MultiSeries
    | bytes
    | pd.Series
    | np.ndarray
    | _CrudeSampleList
    | CrudeSample
)

# Built from the aliases above, so it cannot drift from them. It does not read
# CrudeSeries, because evaluating that alias loads pandas.
_CRUDE_SAMPLE_TYPES: tuple[type, ...] = tuple(
    {get_origin(t) or t for t in get_args(CrudeSample)}
    | {get_origin(s) or s for t in get_args(_CrudeSampleList) for s in get_args(t)}
)


def is_crude_series(series: CrudeSeries | list[CrudeSeries]) -> TypeIs[CrudeSeries]:
    """Returns whether series is one crude series rather than a list of them.

    A list is one series when every element is a sample: a member of CrudeSample, or
    an element type of a list member of CrudeSeries.
    """
    return not isinstance(series, list) or all(
        isinstance(s, _CRUDE_SAMPLE_TYPES) for s in series
    )


def elapsed_seconds(d: npt.NDArray[np.int64]) -> npt.NDArray[np.float64]:
    """Converts a Series of timestamps to elapsed seconds since the first timestamp.

    :param d: A Series of timestamps.
    :returns: A Series of elapsed seconds.
    """
    return (d - d[:1]) / TimeSpan.SECOND


def _unit_of(series: Iterable[Series]) -> str:
    """:returns: the one unit of the series, or an empty string if one has none.
    :raises ValueError: When they hold samples in units that do not convert to one
        unit."""
    unit: str | None = None
    missing = False
    for s in series:
        if s.unit == "":
            missing = True
            continue
        other = unit if s.target_unit is None else s.target_unit
        if other is not None and other != s.unit:
            raise ValueError(
                f"[MultiSeries] - cannot read samples in {s.unit} and in {other} as "
                f"one array: read them in {s.unit}, or read each series on its own"
            )
        unit = s.unit
    return "" if missing or unit is None else unit


class MultiSeries[T: SampleValue = SampleValue](ArrayOperators):
    _series: tuple[Series[T], ...]

    def __init__(self, series: Sequence[Series[T]]):
        """:param series: The series to hold, of any data types. A read of one series
        keeps its exact type, and a read of the whole MultiSeries widens to its
        data_type."""
        self._series = tuple(series)

    @property
    def series(self) -> tuple[Series[T], ...]:
        """The series that make up the MultiSeries, in order."""
        return self._series

    def as_[U: SampleValue](self, sample_type: type[U]) -> MultiSeries[U]:
        """Narrows the sample type of the MultiSeries.

        :param sample_type: The type of each sample, such as np.float64, Timestamp,
            str, bytes, or uuid.UUID.
        :returns: A MultiSeries of the same series, typed to hold samples of
            sample_type.
        :raises TypeError: If the data type of the MultiSeries does not hold samples
            of sample_type.
        """
        return MultiSeries([s.as_(sample_type) for s in self.series])

    @override
    def __array__(
        self, dtype: np.dtype | None = None, copy: bool | None = None
    ) -> np.ndarray:
        if len(self.series) == 0:
            target_dtype = dtype if dtype is not None else np.float64
            return np.empty((0,), dtype=target_dtype)
        _unit_of(self.series)
        if len(self.series) == 1:
            return self.series[0].__array__(dtype=dtype, copy=copy)
        target_dtype = dtype if dtype is not None else self._widened_type().np
        pre_alloc = np.empty((len(self),), dtype=target_dtype)
        start = 0
        for s in self.series:
            end = start + len(s)
            pre_alloc[start:end] = s.__array__(dtype=target_dtype)
            start = end
        # The result is a new array, so it is always a copy.
        return pre_alloc

    @deprecate_positional("copy")
    def to_numpy(
        self, dtype: np.dtype | None = None, *, copy: bool | None = None
    ) -> np.ndarray:
        return self.__array__(dtype=dtype, copy=copy)

    @property
    def time_range(self) -> TimeRange | None:
        if len(self.series) == 0:
            return TimeRange.ZERO
        first = self.series[0].time_range
        last = self.series[-1].time_range
        if first is None or last is None:
            return None
        return TimeRange(start=first.start, end=last.end)

    @property
    def alignment(self) -> Alignment:
        """:returns: The alignment of the first sample in the MultiSeries.

        If the MultiSeries is empty, returns Alignment(0, 0).
        """
        if len(self.series) == 0:
            return Alignment(0, 0)
        return self.series[0].alignment

    @property
    def alignment_bounds(self) -> Bounds:
        """:returns: The bounds of alignments covered by this MultiSeries.

        The lower bound is the alignment of the first sample in the first series, and
        the upper bound is the alignment just after the last sample in the last series.
        If the MultiSeries is empty, returns Bounds(0, 0).
        """
        if len(self.series) == 0:
            return Bounds(0, 0)
        return Bounds(
            lower=self.series[0].alignment_bounds.lower,
            upper=self.series[-1].alignment_bounds.upper,
        )

    @property
    def data_type(self) -> DataType | None:
        """:returns: the one data type that holds every series, widened by
        DataType.widen, or None when there are no series.
        :raises TypeError: When no data type holds every series."""
        if len(self.series) == 0:
            return None
        return self._widened_type()

    def _widened_type(self) -> DataType:
        """:returns: the one data type that holds every series, of which there must be
        at least one."""
        dt = self.series[0].data_type
        for s in self.series[1:]:
            dt = dt.widen(s.data_type)
        return dt

    @property
    def unit(self) -> str:
        """:returns: the one unit of every series, or an empty string if a series has
        none.
        :raises ValueError: When the series hold samples in units that do not convert to
            one unit."""
        return _unit_of(self.series)

    def __len__(self) -> int:
        return sum(len(s) for s in self.series)

    def __getitem__(self, index: int) -> T:
        length = len(self)
        if not -length <= index < length:
            raise IndexError(
                f"[MultiSeries] - Index {index} out of bounds for {length}"
            )
        index %= length
        for s in self.series:
            if index < len(s):
                return s[index]
            index -= len(s)
        raise AssertionError("unreachable")

    def __iter__(self) -> Iterator[T]:
        for s in self.series:
            yield from s

    @override
    def __str__(self) -> str:
        return str(list(self))

    @property
    def size(self) -> Size:
        return Size(sum(s.size for s in self.series))
