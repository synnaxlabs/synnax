#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import uuid
from enum import StrEnum
from typing import Any, ClassVar, Final, TypeAlias, override

import numpy as np
from numpy.typing import DTypeLike
from pydantic import GetCoreSchemaHandler
from pydantic_core import core_schema

from x.telem.density import Density
from x.telem.timestamp import Timestamp
from x.telem.types_gen import (
    DATA_TYPE_NAME_BOOLEAN,
    DATA_TYPE_NAME_BYTES,
    DATA_TYPE_NAME_FLOAT32,
    DATA_TYPE_NAME_FLOAT64,
    DATA_TYPE_NAME_INT8,
    DATA_TYPE_NAME_INT16,
    DATA_TYPE_NAME_INT32,
    DATA_TYPE_NAME_INT64,
    DATA_TYPE_NAME_JSON,
    DATA_TYPE_NAME_STRING,
    DATA_TYPE_NAME_TIMESTAMP,
    DATA_TYPE_NAME_UINT8,
    DATA_TYPE_NAME_UINT16,
    DATA_TYPE_NAME_UINT32,
    DATA_TYPE_NAME_UINT64,
    DATA_TYPE_NAME_UUID,
    DATA_TYPE_NAME_VIDEO,
)

JSON_SAMPLE_TYPES: Final[tuple[type, ...]] = (list, dict, str, int, float, type(None))
"""The types of a decoded JSON sample. None is JSON null."""


class DataType(StrEnum):
    """DataType represents a data type as a string. Calling it with a sample, a list
    of samples, or a NumPy dtype infers the data type.
    """

    UINT8 = DATA_TYPE_NAME_UINT8
    UINT16 = DATA_TYPE_NAME_UINT16
    UINT32 = DATA_TYPE_NAME_UINT32
    UINT64 = DATA_TYPE_NAME_UINT64
    INT8 = DATA_TYPE_NAME_INT8
    INT16 = DATA_TYPE_NAME_INT16
    INT32 = DATA_TYPE_NAME_INT32
    INT64 = DATA_TYPE_NAME_INT64
    FLOAT32 = DATA_TYPE_NAME_FLOAT32
    FLOAT64 = DATA_TYPE_NAME_FLOAT64
    BOOLEAN = DATA_TYPE_NAME_BOOLEAN
    TIMESTAMP = DATA_TYPE_NAME_TIMESTAMP
    UUID = DATA_TYPE_NAME_UUID
    STRING = DATA_TYPE_NAME_STRING
    JSON = DATA_TYPE_NAME_JSON
    BYTES = DATA_TYPE_NAME_BYTES
    VIDEO = DATA_TYPE_NAME_VIDEO

    ALL: ClassVar[tuple[DataType, ...]]

    # Enum calls this only to build members. Later calls find a member or reach
    # _missing_, and this signature gives them their argument type.
    def __new__(cls, value: CrudeDataType) -> DataType:
        return str.__new__(cls, value)

    @classmethod
    @override
    def _missing_(cls, value: Any) -> DataType:
        if isinstance(value, str):
            raise ValueError(f"{value!r} is not a valid data type")

        if isinstance(value, (int, float, np.number, np.bool_, dict, uuid.UUID)):
            return DataType._from_sample(value)

        if isinstance(value, list):
            if len(value) == 0:
                raise ValueError("Cannot extract a data type from an empty list")
            # Lists and dicts have no scalar type, so samples that include them are
            # JSON. A mix of plain scalars stays an error.
            kinds = set(map(type, value))
            if any(issubclass(k, (list, dict)) for k in kinds) and all(
                issubclass(k, JSON_SAMPLE_TYPES) for k in kinds
            ):
                return DataType.JSON
            # The type of a sample alone sets its data type.
            if len(kinds) == 1:
                return DataType._from_sample(value[0])

            types = {DataType._from_sample(v) for v in value}
            if len(types) == 1:
                return types.pop()
            return DataType._promote(types, value)

        # NumPy maps int to a 32-bit integer on a 32-bit platform.
        if value is int:
            return DataType.INT64
        return DataType._from_dtype(np.dtype(value))

    @staticmethod
    def _from_dtype(dtype: np.dtype) -> DataType:
        if dtype.kind == "M":
            return DataType.TIMESTAMP
        if dtype.kind == "U":
            return DataType.STRING
        result = _FROM_NUMPY.get(dtype)
        if result is None:
            raise TypeError(f"Synnax has no data type for the NumPy type {dtype}")
        return result

    @staticmethod
    def _from_sample(value: Any) -> DataType:
        if isinstance(value, str):
            return DataType.STRING
        if isinstance(value, bytes):
            return DataType.BYTES
        if isinstance(value, dict):
            return DataType.JSON
        if isinstance(value, Timestamp):
            return DataType.TIMESTAMP
        if isinstance(value, (bool, np.bool_)):
            return DataType.BOOLEAN
        if isinstance(value, float):
            return DataType.FLOAT64
        if isinstance(value, int):
            return DataType.INT64
        if isinstance(value, uuid.UUID):
            return DataType.UUID
        if isinstance(value, (np.number, np.datetime64)):
            return DataType._from_dtype(value.dtype)
        raise TypeError(f"Cannot convert {type(value)} to DataType")

    @staticmethod
    def _promote(types: set[DataType], samples: list[Any]) -> DataType:
        """Returns one numeric type that holds every sample exactly, or raises."""
        if not all(
            t != DataType.TIMESTAMP and t.has_np and t.np.kind in "iuf" for t in types
        ):
            raise TypeError(f"Cannot infer one data type from {sorted(types)}")
        promoted = DataType(np.result_type(*(t.np for t in types)))
        if promoted.np.kind != "f":
            return promoted
        ints = [int(v) for v in samples if isinstance(v, (int, np.integer))]
        if len(ints) == len(samples):
            if all(-(2**63) <= i < 2**63 for i in ints):
                return DataType.INT64
            if all(0 <= i < 2**64 for i in ints):
                return DataType.UINT64
        elif all(int(promoted.np.type(i)) == i for i in ints):
            return promoted
        raise TypeError(f"No data type in {sorted(types)} holds every value exactly")

    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: Any, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        return core_schema.no_info_after_validator_function(cls, handler(str))

    @classmethod
    def validate(cls, v: Any, *args: Any, **kwargs: Any) -> DataType:
        return cls(v)

    @classmethod
    def __modify_schema__(cls, field_schema: dict[str, Any]) -> None:
        field_schema.update(type="string")

    @classmethod
    def __get_pydantic_json_schema__(
        cls, _schema_generator: Any, _field_schema: Any
    ) -> dict[str, str]:
        return {"type": "string"}

    @property
    def np(self) -> np.dtype:
        """Returns the numpy dtype of the DataType.

        :raises TypeError: If the DataType has no numpy type.
        """
        npt = _TO_NUMPY.get(self)
        if not isinstance(npt, np.dtype):
            raise TypeError(f"Cannot convert {self} to numpy type")
        return npt

    @property
    def is_variable(self) -> bool:
        return self in _VARIABLE

    @property
    def has_np(self) -> bool:
        """:returns: True if the DataType has a corresponding numpy type"""
        return self in _TO_NUMPY

    @property
    def density(self) -> Density:
        """:returns: The density of the DataType. If the density can't be determined,
        returns Density.UNKNOWN.
        """
        return _DENSITIES.get(self, Density.UNKNOWN)

    def widen(self, other: CrudeDataType) -> DataType:
        """:returns: the one data type that holds samples of both this type and other,
        by the NumPy rule for numbers: int64 with float64 gives float64, which loses
        integers above 2^53. A boolean widens to any number type, and int64 with
        timestamp gives int64.
        :raises TypeError: When no type holds both, such as text against numbers.
        :raises ValueError: When other names no data type.
        """
        other = DataType(other)
        if self == other:
            return self
        if {self, other} == {DataType.INT64, DataType.TIMESTAMP}:
            return DataType.INT64
        a, b = _number_kind(self), _number_kind(other)
        if self == DataType.BOOLEAN and b is not None:
            return other
        if other == DataType.BOOLEAN and a is not None:
            return self
        if a is None or b is None:
            raise TypeError(f"cannot widen {self} and {other} into one data type")
        (ka, sa), (kb, sb) = a, b
        if "f" in (ka, kb):
            if ka == kb:
                return self if sa >= sb else other
            f_size, i_size = (sa, sb) if ka == "f" else (sb, sa)
            return DataType.FLOAT64 if f_size == 8 or i_size > 2 else DataType.FLOAT32
        if ka == kb:
            return self if sa >= sb else other
        s_size, u_size = (sa, sb) if ka == "i" else (sb, sa)
        if u_size < s_size:
            return self if ka == "i" else other
        if u_size < 8:
            return DataType(f"int{u_size * 16}")
        return DataType.FLOAT64

    @override
    def __repr__(self) -> str:
        return f"DataType({self.value!r})"


def _number_kind(dt: DataType) -> tuple[str, int] | None:
    """:returns: the kind ("i", "u", or "f") and byte size of a number type, or None
    for any other type."""
    for prefix, kind in (("uint", "u"), ("int", "i"), ("float", "f")):
        if dt.startswith(prefix) and dt[len(prefix) :].isdigit():
            return kind, int(dt[len(prefix) :]) // 8
    return None


DataType.ALL = tuple(DataType)

CrudeDataType: TypeAlias = (
    DTypeLike | DataType | str | list[str] | np.number | int | float
)

_TO_NUMPY: dict[DataType, DTypeLike] = {
    DataType.FLOAT64: np.dtype(np.float64),
    DataType.FLOAT32: np.dtype(np.float32),
    DataType.TIMESTAMP: np.dtype(np.int64),
    DataType.INT64: np.dtype(np.int64),
    DataType.INT32: np.dtype(np.int32),
    DataType.INT16: np.dtype(np.int16),
    DataType.INT8: np.dtype(np.int8),
    DataType.UINT64: np.dtype(np.uint64),
    DataType.UINT32: np.dtype(np.uint32),
    DataType.UINT16: np.dtype(np.uint16),
    DataType.UINT8: np.dtype(np.uint8),
    DataType.BOOLEAN: np.dtype(np.bool_),
}
_FROM_NUMPY: dict[DTypeLike, DataType] = {
    np.dtype(np.float64): DataType.FLOAT64,
    np.dtype(np.float32): DataType.FLOAT32,
    np.dtype(np.int64): DataType.INT64,
    np.dtype(np.int32): DataType.INT32,
    np.dtype(np.int16): DataType.INT16,
    np.dtype(np.int8): DataType.INT8,
    np.dtype(np.uint64): DataType.UINT64,
    np.dtype(np.uint32): DataType.UINT32,
    np.dtype(np.uint16): DataType.UINT16,
    np.dtype(np.uint8): DataType.UINT8,
    np.dtype(np.bool_): DataType.BOOLEAN,
}

_VARIABLE = frozenset({DataType.STRING, DataType.JSON, DataType.BYTES, DataType.VIDEO})

_DENSITIES: dict[DataType, Density] = {
    DataType.UUID: Density.BIT128,
    DataType.FLOAT64: Density.BIT64,
    DataType.FLOAT32: Density.BIT32,
    DataType.TIMESTAMP: Density.BIT64,
    DataType.INT64: Density.BIT64,
    DataType.INT32: Density.BIT32,
    DataType.INT16: Density.BIT16,
    DataType.INT8: Density.BIT8,
    DataType.UINT64: Density.BIT64,
    DataType.UINT32: Density.BIT32,
    DataType.UINT16: Density.BIT16,
    DataType.UINT8: Density.BIT8,
    DataType.STRING: Density.UNKNOWN,
    DataType.JSON: Density.UNKNOWN,
    DataType.BYTES: Density.UNKNOWN,
    DataType.VIDEO: Density.UNKNOWN,
    DataType.BOOLEAN: Density.BIT8,
}
