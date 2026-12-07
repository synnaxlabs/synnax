// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>

#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"

#include "driver/bus/factory.h"
#include "driver/errors/errors.h"
#include "driver/transport/transport.h"
#include "driver/udp/socket.h"
#include "driver/udp/udp.h"

namespace driver::udp {
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const synnax::udp::Properties &props) {
    Address addr{.local_address = props.local_address, .port = props.local_port};
    if (props.remote) {
        addr.remote_host = props.remote->host;
        addr.remote_port = props.remote->port;
    }
    auto [socket, err] = Socket::open(addr, RESOLVE_TIMEOUT);
    return {std::move(socket), err};
}

std::unique_ptr<task::Factory> create_factory() {
    auto devices = std::make_shared<Devices>(open);
    return std::make_unique<bus::Factory<
        synnax::udp::ReadConfig,
        synnax::udp::WriteConfig,
        synnax::udp::Properties>>(bus::FactoryConfig<synnax::udp::Properties>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "UDP",
        .connect =
            [devices](const Device &dev, const transport::Report &report) {
                return devices->acquire(dev, report);
            },
        .datagram = true,
        .connectionless = true,
        .check_send =
            [](const Device &dev) {
                if (dev.props.remote.has_value()) return x::errors::NIL;
                return x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "The device '" + dev.name +
                        "' has no remote to send to. Set a remote on the device."
                );
            },
    });
}
}
