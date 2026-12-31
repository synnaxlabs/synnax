#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from math import trunc
from typing import Any, TypeAlias, override

from pydantic import GetCoreSchemaHandler
from pydantic_core import core_schema


class Size(int):
    @classmethod
    def __get_pydantic_core_schema__(
        cls, source_type: Any, handler: GetCoreSchemaHandler
    ) -> core_schema.CoreSchema:
        return core_schema.no_info_after_validator_function(cls, handler(int))

    @override
    def __mul__(self, rhs: CrudeSize) -> Size:
        return Size(super().__mul__(Size(rhs)))

    @override
    def __str__(self) -> str:
        tot_tb = self.trunc(Size.TB)
        tot_gb = self.trunc(Size.GB)
        tot_mb = self.trunc(Size.MB)
        tot_kb = self.trunc(Size.KB)
        tot_b = self.trunc(Size.BYTE)
        tb = tot_tb
        gb = tot_gb - tot_tb
        mb = tot_mb - tot_gb
        kb = tot_kb - tot_mb
        b = tot_b - tot_kb

        v = ""
        if tb != 0:
            v += f"{tb.tb_int}{Size.TB_UNITS} "
        if gb != 0:
            v += f"{gb.gb_int}{Size.GB_UNITS} "
        if mb != 0:
            v += f"{mb.mb_int}{Size.MB_UNITS} "
        if kb != 0:
            v += f"{kb.kb_int}{Size.KB_UNITS} "
        if b != 0 or len(v) == 0:
            v += f"{b.bytes}{Size.BYTE_UNITS} "
        return v.strip()

    @property
    def tb(self) -> float:
        """:returns: The decimal number of terabytes in the Size, including
        fractional terabytes"""
        return float(self / Size.TB)

    @property
    def tb_int(self) -> int:
        """:returns: The integer number of terabytes in the Size, NOT including
        fractional terabytes"""
        return int(self / Size.TB)

    @property
    def gb(self) -> float:
        """:returns: The decimal number of gigabytes in the Size, including
        fractional gigabytes"""
        return float(self / Size.GB)

    @property
    def gb_int(self) -> int:
        """:returns: The integer number of gigabytes in the Size, NOT including
        fractional gigabytes"""
        return int(self / Size.GB)

    @property
    def mb(self) -> float:
        """:returns: The decimal number of megabytes in the Size, including
        fractional megabytes"""
        return float(self / Size.MB)

    @property
    def mb_int(self) -> int:
        """:returns: The integer number of megabytes in the Size, NOT including
        fractional megabytes"""
        return int(self / Size.MB)

    @property
    def kb(self) -> float:
        """:returns: The decimal number of kilobytes in the Size, including
        fractional kilobytes"""
        return float(self / Size.KB)

    @property
    def kb_int(self) -> int:
        """:returns: The integer number of kilobytes in the Size, NOT including
        fractional kilobytes"""
        return int(self / Size.KB)

    @property
    def bytes(self) -> int:
        """:returns: The number of bytes in the Size."""
        return int(self)

    def trunc(self, size: CrudeSize) -> Size:
        """Truncates the Size to an integer multiple of the given size, toward zero. For
        example, (Size.GB + Size.MB).trunc(Size.GB) returns Size.GB.

        :param size: The Size to truncate by.
        """
        return Size(trunc(self / size) * size)

    @override
    def __sub__(self, rhs: CrudeSize) -> Size:
        return Size(int(self) - Size(rhs))

    @override
    def __add__(self, rhs: CrudeSize) -> Size:
        return Size(int(self) + Size(rhs))

    BYTE: Size
    BYTE_UNITS: str
    KB: Size
    KB_UNITS: str
    MB: Size
    MB_UNITS: str
    GB: Size
    GB_UNITS: str
    TB: Size
    TB_UNITS: str


Size.BYTE = Size(1)
Size.BYTE_UNITS = "B"
Size.KB = Size(1000) * Size.BYTE
Size.KB_UNITS = "KB"
Size.MB = Size(1000) * Size.KB
Size.MB_UNITS = "MB"
Size.GB = Size(1000) * Size.MB
Size.GB_UNITS = "GB"
Size.TB = Size(1000) * Size.GB
Size.TB_UNITS = "TB"


CrudeSize: TypeAlias = int | float | Size
