// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "x/cpp/json/json.h"

namespace driver::serial {
/// @brief Settings are the path and the line settings that open a serial port.
struct Settings {
    /// @brief path is the path of the port, such as /dev/ttyUSB0 or COM3.
    std::string path;
    /// @brief line is the framing and speed of the characters on the port.
    synnax::serial::port::Line line;

    /// @returns the settings as JSON, which the tasks on one port compare.
    [[nodiscard]] x::json::json to_json() const {
        return {{"path", this->path}, {"line", this->line.to_json()}};
    }
};
}
