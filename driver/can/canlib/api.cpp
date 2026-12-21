// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <functional>
#include <memory>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lib.h"

#include "driver/can/canlib/api.h"
#include "driver/errors/errors.h"

namespace driver::can::canlib {
namespace {
/// @brief Loaded is an API that keeps its library loaded.
struct Loaded {
    x::lib::Shared library;
    API api;

    explicit Loaded(const std::string &name): library(name) {}

    /// @brief points out at the function name of the library.
    /// @returns false when the library has no such function.
    template<typename Function>
    bool take(std::function<Function> &out, const std::string &name) {
        const auto *found = this->library.get_func_ptr(name);
        if (found == nullptr) return false;
        out = reinterpret_cast<Function *>(const_cast<void *>(found));
        return true;
    }
};
}

std::pair<std::shared_ptr<API>, x::errors::Error> load(const std::string &library) {
    auto loaded = std::make_shared<Loaded>(library);
    if (!loaded->library.load()) return {nullptr, errors::missing_lib(LIBRARY_INFO)};
    auto &api = loaded->api;
    std::function<void()> initialize;
    if (!(loaded->take(initialize, "canInitializeLibrary") &&
          loaded->take(api.enumerate, "canEnumHardwareEx") &&
          loaded->take(api.channel_data, "canGetChannelData") &&
          loaded->take(api.handle_data, "canGetHandleData") &&
          loaded->take(api.open, "canOpenChannel") &&
          loaded->take(api.close, "canClose") &&
          loaded->take(api.control, "canIoCtl") &&
          loaded->take(api.bus_on, "canBusOn") &&
          loaded->take(api.bus_off, "canBusOff") &&
          loaded->take(api.set_bus_params, "canSetBusParams") &&
          loaded->take(api.set_bus_params_fd, "canSetBusParamsFd") &&
          loaded->take(api.set_bitrate, "canSetBitrate") &&
          loaded->take(api.get_bus_params, "canGetBusParams") &&
          loaded->take(api.get_bus_params_fd, "canGetBusParamsFd") &&
          loaded->take(api.set_mode, "canSetBusOutputControl") &&
          loaded->take(api.get_mode, "canGetBusOutputControl") &&
          loaded->take(api.set_filter, "canSetAcceptanceFilter") &&
          loaded->take(api.read_wait, "canReadWait") &&
          loaded->take(api.read, "canRead") && loaded->take(api.write, "canWrite") &&
          loaded->take(api.request_chip_status, "canRequestChipStatus") &&
          loaded->take(api.read_status, "canReadStatus") &&
          loaded->take(api.read_error_counters, "canReadErrorCounters") &&
          loaded->take(api.request_statistics, "canRequestBusStatistics") &&
          loaded->take(api.get_statistics, "canGetBusStatistics") &&
          loaded->take(api.error_text, "canGetErrorText") &&
          loaded->take(api.set_notify, "kvSetNotifyCallback")))
        return {
            nullptr,
            x::errors::Error(
                x::lib::LOAD_ERROR,
                "The " + LIBRARY_INFO.name +
                    " library on this host is too old. Download the latest Kvaser "
                    "driver here: " +
                    LIBRARY_INFO.url + "."
            ),
        };
    initialize();
    return {std::shared_ptr<API>(loaded, &loaded->api), x::errors::NIL};
}
}
