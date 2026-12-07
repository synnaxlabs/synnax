#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# Re-exports from x.telem. Canonical definitions live in x/py/x/telem/.
from x.telem import (
    Aggregation,
    Alignment,
    Authority,
    Bounds,
    CrudeAlignment,
    CrudeAuthority,
    CrudeDataType,
    CrudeDensity,
    CrudeRate,
    CrudeSample,
    CrudeSeries,
    CrudeSize,
    CrudeTimeSpan,
    CrudeTimestamp,
    DataType,
    Density,
    LimitReduction,
    MultiSeries,
    Rate,
    Reduction,
    SampleValue,
    Series,
    Size,
    StrideReduction,
    Subject,
    TimeRange,
    TimeSpan,
    TimeSpanUnits,
    Timestamp,
    TypedCrudeSeries,
    convert_time_units,
    elapsed_seconds,
    seconds_linspace,
)
from x.telem.timestamp import renamed

__all__ = [
    "Aggregation",
    "Alignment",
    "Authority",
    "Bounds",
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
    "Density",
    "LimitReduction",
    "MultiSeries",
    "Rate",
    "Reduction",
    "SampleValue",
    "Series",
    "Size",
    "StrideReduction",
    "Subject",
    "TimeRange",
    "TimeSpan",
    "TimeSpanUnits",
    "Timestamp",
    "TypedCrudeSeries",
    "convert_time_units",
    "elapsed_seconds",
    "seconds_linspace",
]

# __getattr__ resolves the old spellings and warns that they are deprecated.
TimeStamp: type[Timestamp]
CrudeTimeStamp: object


def __getattr__(name: str) -> object:
    return renamed(__name__, name)
