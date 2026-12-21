// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <variant>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/adapter.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
std::string name_of(const synnax::can::bus::SocketcanAdapter &a) {
    return a.interface;
}

std::string name_of(const synnax::can::bus::KvaserAdapter &a) {
    std::string name = "Kvaser " + a.ean;
    if (a.serial != 0) name += " SN " + std::to_string(a.serial);
    // The labels of Kvaser adapters count from 1.
    return name + " CH " + std::to_string(a.interface + 1);
}
}

std::string describe(const synnax::can::bus::Adapter &adapter) {
    return std::visit([](const auto &a) { return name_of(a); }, adapter);
}

x::errors::Error
wrong_backend(const synnax::can::bus::Bus &bus, const std::string &opens) {
    return x::errors::Error(
        transport::CONFIG_ERROR,
        "This Driver opens " + opens + ", but the bus uses " + describe(bus.adapter) +
            ". Edit the bus, and pick an interface that this Driver finds."
    );
}

x::errors::Error queue_full(const std::string &name) {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        name + " cannot queue more frames. Check that another node on the bus "
               "acknowledges frames, and that its bitrate matches the bus."
    );
}
}
