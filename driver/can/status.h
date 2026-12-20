// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <functional>
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/port.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief TimeSource is the clock that the times of the frames of a bus come from.
enum class TimeSource {
    /// @brief HOST is the clock of the host, which stamps each frame as it arrives.
    HOST,
    /// @brief ADAPTER is the clock of the adapter, in host time.
    ADAPTER,
};

/// @returns the error of the tasks on bus while its controller is bus-off.
/// @param restart the error of the last restart of the controller, or NIL.
x::errors::Error
bus_off(const synnax::can::bus::Bus &bus, const x::errors::Error &restart);

/// @returns the status of bus while its port is open and its controller is in state,
/// with no counts.
/// @param source where the times of its frames come from, or nothing before the first
/// frame.
/// @param restart the error of the last restart of a controller that is bus-off, or
/// NIL.
synnax::can::bus::Status open_status(
    const synnax::can::bus::Bus &bus,
    ErrorState state,
    std::optional<TimeSource> source,
    const x::errors::Error &restart
);

/// @returns the status of bus while its port does not open or failed with err, with no
/// counts. When err is MISSING_ERROR, the description also names the interfaces of
/// found, the result of a list of the backend.
synnax::can::bus::Status failed_status(
    const synnax::can::bus::Bus &bus,
    const x::errors::Error &err,
    const std::pair<std::vector<Interface>, x::errors::Error> &found
);

/// @returns the status of bus once no task holds it, with no counts.
synnax::can::bus::Status closed_status(const synnax::can::bus::Bus &bus);

/// @brief Report sets the status of a bus. It must not wait for the Core.
using Report = std::function<void(const synnax::can::bus::Status &status)>;

/// @brief COUNTS_PERIOD is the least time between two reports of a status whose counts
/// alone change.
const x::telem::TimeSpan COUNTS_PERIOD = x::telem::SECOND;
/// @brief LOAD_STEP is the least change of the bus load, in percent of the bus time,
/// that makes a report of its own. The load of a bus changes all the time.
constexpr int LOAD_STEP = 5;

/// @brief Reporter reports the status of one bus when it changes. It is not safe for
/// concurrent use.
class Reporter {
    Report report;
    transport::Clock now;
    /// @brief last is the last status that it reported, at the time reported.
    std::optional<synnax::can::bus::Status> last;
    std::chrono::steady_clock::time_point reported;

public:
    Reporter(Report report, transport::Clock now);

    /// @brief reports status, stamped now, when its state or its text differs from the
    /// last report. When only its counts differ, or its bus load differs by LOAD_STEP
    /// or more, it reports status once COUNTS_PERIOD has passed since the last report,
    /// so call it again until then.
    void update(const synnax::can::bus::Status &status);
};
}
