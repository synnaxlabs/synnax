// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <map>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/port.h"

namespace driver::can {
/// @brief Backends opens each bus with the backend of its adapter, on a host that has
/// more than one. A backend that cannot list its interfaces does not hide the
/// interfaces of the others.
class Backends final : public Backend {
    std::map<std::string, std::shared_ptr<Backend>> backends;
    std::string opens;

    /// @returns the backend of the adapter of bus, or transport::CONFIG_ERROR when no
    /// backend opens it.
    [[nodiscard]] std::pair<std::shared_ptr<Backend>, x::errors::Error>
    find(const synnax::can::bus::Bus &bus) const;

public:
    /// @param backends each backend by its key, as the adapter of a bus names it.
    /// @param opens the adapters that they open, such as Kvaser and gs_usb adapters.
    Backends(
        std::map<std::string, std::shared_ptr<Backend>> backends,
        std::string opens
    );

    Listing list() override;

    x::errors::Error verify(const synnax::can::bus::Bus &bus) override;

    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) override;
};
}
