#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from x.control import Authority, CrudeAuthority, Subject
from x.telem.alignment import Alignment, CrudeAlignment
from x.telem.bounds import Bounds
from x.telem.clock_skew import ClockSkewCalculator
from x.telem.code import code_of, data_type_of
from x.telem.data_type import JSON_SAMPLE_TYPES, CrudeDataType, DataType
from x.telem.density import CrudeDensity, Density
from x.telem.rate import CrudeRate, Rate
from x.telem.series import (
    CrudeSample,
    CrudeSeries,
    MultiSeries,
    SampleValue,
    Series,
    TypedCrudeSeries,
    elapsed_seconds,
    is_crude_series,
    to_float,
    to_int,
)
from x.telem.size import CrudeSize, Size
from x.telem.time_range import TimeRange
from x.telem.time_span import (
    CrudeTimeSpan,
    TimeSpan,
    TimeSpanUnits,
    convert_time_units,
)
from x.telem.timestamp import (
    CrudeTimestamp,
    Timestamp,
    renamed,
    seconds_linspace,
)
from x.telem.types_gen import (
    Aggregation,
    DataTypeCode,
    DataTypeName,
    DynamicWindow,
    FixedWidthDataType,
    LimitReduction,
    NumericDataType,
    Reduction,
    StaticWindow,
    StrideReduction,
    TimestampFormat,
    TimeZone,
    Window,
)

__all__ = [
    "JSON_SAMPLE_TYPES",
    "Aggregation",
    "Alignment",
    "Authority",
    "Bounds",
    "ClockSkewCalculator",
    "CrudeAlignment",
    "CrudeAuthority",
    "CrudeDataType",
    "CrudeDensity",
    "CrudeRate",
    "CrudeSample",
    "CrudeSeries",
    "CrudeSize",
    "CrudeTimeSpan",
    "CrudeTimestamp",
    "DataType",
    "DataTypeCode",
    "DataTypeName",
    "Density",
    "DynamicWindow",
    "FixedWidthDataType",
    "LimitReduction",
    "MultiSeries",
    "NumericDataType",
    "Rate",
    "Reduction",
    "SampleValue",
    "Series",
    "Size",
    "StaticWindow",
    "StrideReduction",
    "Subject",
    "TimeRange",
    "TimeSpan",
    "TimeSpanUnits",
    "TimeZone",
    "Timestamp",
    "TimestampFormat",
    "TypedCrudeSeries",
    "Window",
    "code_of",
    "convert_time_units",
    "data_type_of",
    "elapsed_seconds",
    "is_crude_series",
    "seconds_linspace",
    "to_float",
    "to_int",
]

# __getattr__ resolves the old spellings and warns that they are deprecated.
TimeStamp: type[Timestamp]
CrudeTimeStamp: object


def __getattr__(name: str) -> object:
    return renamed(__name__, name)
