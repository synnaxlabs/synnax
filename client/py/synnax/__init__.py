#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# On Python 3.15 and later, each submodule below loads on first use of a name it
# exports, so `import synnax` loads only what a script uses. Older versions ignore
# this list.
__lazy_modules__ = [
    "synnax",
    "synnax.access.policy",
    "synnax.access.role",
    "synnax.arc",
    "synnax.channel",
    "synnax.control",
    "synnax.device",
    "synnax.enumeration",
    "synnax.exceptions",
    "synnax.framer",
    "synnax.icd",
    "synnax.label",
    "synnax.lineplot",
    "synnax.log",
    "synnax.options",
    "synnax.panel",
    "synnax.project",
    "synnax.rack",
    "synnax.ranger",
    "synnax.schematic",
    "synnax.status",
    "synnax.synnax",
    "synnax.table",
    "synnax.task",
    "synnax.telem",
    "synnax.timing",
    "synnax.transport",
    "synnax.user",
    "synnax.view",
    "x",
    "x.color",
    "x.exceptions",
]

from warnings import deprecated

from synnax import (
    bus,
    can,
    color,
    enumeration,
    ethercat,
    group,
    http,
    impact,
    kafka,
    label,
    labjack,
    license,
    lineplot,
    log,
    modbus,
    mqtt,
    ni,
    node,
    opcua,
    pagerduty,
    resource,
    serial,
    sift,
    status,
    tcp,
    tls,
    udp,
)
from synnax.access.policy import Policy
from synnax.access.role import Role
from synnax.arc import (
    Arc,
    Edge,
    Graph,
    GraphEdge,
    GraphNode,
    Handle,
    Position,
    Text,
)
from synnax.channel import Channel
from synnax.control import Controller
from synnax.device import Device
from synnax.exceptions import (
    AccessDenied,
    AuthError,
    ConfigurationError,
    ControlError,
    ExpiredLicense,
    ExpiredToken,
    InvalidLicense,
    InvalidToken,
    LicenseEditionMismatch,
    LicenseError,
    LicenseFingerprintMismatch,
    LicenseLimitExceeded,
    MissingLicense,
    MultipleFoundError,
    NotFoundError,
    PathError,
    QueryError,
    RouteError,
    SessionEnded,
    UnauthorizedError,
    UnexpectedError,
    ValidationError,
)
from synnax.framer import (
    AUTO_SPAN,
    CommitResult,
    Frame,
    Iterator,
    Streamer,
    Writer,
    WriterClosed,
    WriterMode,
)
from synnax.icd import ICD
from synnax.label import Label
from synnax.lineplot import LinePlot
from synnax.log import Log
from synnax.options import Options
from synnax.panel import Panel
from synnax.project import Project
from synnax.rack import Rack
from synnax.ranger import Range
from synnax.schematic import Schematic
from synnax.status import Status
from synnax.synnax import Synnax
from synnax.table import Table
from synnax.task import Task
from synnax.telem import (
    Aggregation,
    Alignment,
    Authority,
    Bounds,
    CrudeAlignment,
    CrudeAuthority,
    CrudeDataType,
    CrudeDensity,
    CrudeRate,
    CrudeSeries,
    CrudeTimeSpan,
    CrudeTimeStamp,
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
    TimeRange,
    TimeSpan,
    TimeSpanUnits,
    Timestamp,
    convert_time_units,
    elapsed_seconds,
)
from synnax.timing import Loop, Timer, poll, sleep
from synnax.transport import PostQuantumTLSWarning
from synnax.user import User
from synnax.version import VERSION
from synnax.view import View
from x import filter as filter
from x.color import Color
from x.exceptions import ContiguityError, Error
from x.telem import Renamed

__version__ = VERSION

__all__ = [
    "AUTO_SPAN",
    "ICD",
    "AccessDenied",
    "Aggregation",
    "Alignment",
    "Arc",
    "AuthError",
    "Authority",
    "Bounds",
    "Channel",
    "Color",
    "CommitResult",
    "ConfigurationError",
    "ContiguityError",
    "ControlError",
    "Controller",
    "CrudeAlignment",
    "CrudeAuthority",
    "CrudeDataType",
    "CrudeDensity",
    "CrudeRate",
    "CrudeSeries",
    "CrudeTimeSpan",
    "CrudeTimeStamp",
    "CrudeTimestamp",
    "DataType",
    "Density",
    "Device",
    "Edge",
    "Error",
    "ExpiredLicense",
    "ExpiredToken",
    "Frame",
    "Graph",
    "GraphEdge",
    "GraphNode",
    "Handle",
    "InvalidLicense",
    "InvalidToken",
    "Iterator",
    "Label",
    "LicenseEditionMismatch",
    "LicenseError",
    "LicenseFingerprintMismatch",
    "LicenseLimitExceeded",
    "LimitReduction",
    "LinePlot",
    "Log",
    "Loop",
    "MissingLicense",
    "MultiSeries",
    "MultipleFoundError",
    "NotFoundError",
    "Options",
    "Panel",
    "PathError",
    "Policy",
    "Position",
    "PostQuantumTLSWarning",
    "Project",
    "QueryError",
    "Rack",
    "Range",
    "Rate",
    "Reduction",
    "Role",
    "RouteError",
    "SampleValue",
    "Schematic",
    "Series",
    "SessionEnded",
    "Size",
    "Status",
    "Streamer",
    "StrideReduction",
    "Synnax",
    "Table",
    "Task",
    "Text",
    "TimeRange",
    "TimeSpan",
    "TimeSpanUnits",
    "TimeStamp",
    "Timer",
    "Timestamp",
    "UnauthorizedError",
    "UnexpectedError",
    "User",
    "ValidationError",
    "View",
    "Writer",
    "WriterClosed",
    "WriterMode",
    "bus",
    "can",
    "color",
    "convert_time_units",
    "elapsed_seconds",
    "enumeration",
    "ethercat",
    "group",
    "http",
    "impact",
    "kafka",
    "label",
    "labjack",
    "license",
    "lineplot",
    "log",
    "modbus",
    "mqtt",
    "ni",
    "node",
    "opcua",
    "pagerduty",
    "poll",
    "resource",
    "serial",
    "sift",
    "sleep",
    "status",
    "tcp",
    "tls",
    "udp",
]


@deprecated("synnax.TimeStamp is deprecated. Use Timestamp.")
class TimeStamp(Timestamp, metaclass=Renamed):
    """Deprecated: use Timestamp. The next minor release removes it."""
