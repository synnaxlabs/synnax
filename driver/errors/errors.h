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

#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lib.h"

namespace driver {
/// @brief a vendor library that the Driver loads.
struct LibraryInfo {
    std::string name;
    std::string url;
    /// @brief true when the Driver loads the library on first use and tries again on
    /// each use until it loads, so an install needs no Driver restart.
    bool lazy = false;
};

namespace errors {
inline const x::errors::Error BASE_ERROR = x::errors::SY.sub("driver");
/// @brief a general hardware error for a device.
inline const x::errors::Error HARDWARE_ERROR = BASE_ERROR.sub("hardware");
/// @brief a critical hardware error for a device that should not be retried.
inline const x::errors::Error CRITICAL_HARDWARE_ERROR = HARDWARE_ERROR.sub("critical");
/// @brief a temporary hardware error for a device that should be retried.
inline const x::errors::Error TEMPORARY_HARDWARE_ERROR = HARDWARE_ERROR.sub(
    "temporary"
);
/// @brief a configuration error for a device, task, integration, etc.
inline const x::errors::Error CONFIGURATION_ERROR = BASE_ERROR.sub("configuration");
/// @brief sentinel indicating expected shutdown, not an error condition.
inline const x::errors::Error NOMINAL_SHUTDOWN_ERROR = BASE_ERROR.sub(
    "nominal_shutdown"
);

/// @brief returns the error for a vendor library that is not installed.
inline x::errors::Error missing_lib(const LibraryInfo &lib) {
    std::string message = lib.name + " library is not installed.";
    if (!lib.url.empty()) {
        message += " Download here: " + lib.url + ".";
        if (!lib.lazy) message += " Restart Driver after installation.";
    }
    return x::errors::Error(x::lib::LOAD_ERROR, message);
}

/// @brief returns the error for a vendor library that lacks a function that the Driver
/// needs.
inline x::errors::Error old_lib(const LibraryInfo &lib, const std::string &function) {
    std::string message = lib.name + " library is too old: it has no function " +
                          function + ". Install a newer version: " + lib.url + ".";
    if (!lib.lazy) message += " Restart Driver after installation.";
    return x::errors::Error(x::lib::LOAD_ERROR, message);
}

/// @brief wraps an error with channel name and hardware location context for easier
/// debugging. The hardware location is integration-specific (e.g., node_id for OPC UA,
/// port for LabJack, physical_channel for NI, address for Modbus).
inline x::errors::Error wrap_channel_error(
    const x::errors::Error &err,
    const std::string &channel_name,
    const std::string &hardware_location
) {
    return x::errors::Error(
        err,
        channel_name + " (" + hardware_location + "): " + err.data()
    );
}

}
}
