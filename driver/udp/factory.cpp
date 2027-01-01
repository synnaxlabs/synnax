// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/secret/secret.h"
#include "client/cpp/synnax.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/socket/json.gen.h"
#include "client/cpp/udp/socket/types.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/scan_task.h"
#include "driver/errors/errors.h"
#include "driver/transport/transport.h"
#include "driver/udp/socket.h"
#include "driver/udp/udp.h"

namespace driver::udp {
Properties Properties::from(const synnax::udp::socket::Socket &socket) {
    return Properties{
        .local_address = socket.local.host.value_or(""),
        .local_port = socket.local.port.value_or(0),
        .remote = socket.remote,
    };
}

x::json::json Properties::to_json() const {
    x::json::json j{
        {"local_address", this->local_address},
        {"local_port", this->local_port},
    };
    if (this->remote) j["remote"] = this->remote->to_json();
    return j;
}

std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key) {
    auto [socket_key, parse_err] = x::uuid::UUID::parse(key);
    if (parse_err) return {Device{}, parse_err};
    auto [socket, err] = client.udp.sockets.retrieve(socket_key);
    if (err) return {Device{}, err};
    return {
        Device{
            .key = key,
            .name = socket.name,
            .props = Properties::from(socket),
            .rack = socket.rack,
        },
        x::errors::NIL,
    };
}

std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const Properties &props) {
    Address addr{.local_address = props.local_address, .port = props.local_port};
    if (props.remote) {
        addr.remote_host = props.remote->host;
        addr.remote_port = props.remote->port;
    }
    auto [socket, err] = Socket::open(addr, RESOLVE_TIMEOUT);
    return {std::move(socket), err};
}

namespace {
/// @brief opens socket once and closes it, which checks its addresses and its local
/// port. It says nothing about the remote, since UDP has no connection.
x::errors::Error test(Devices &devices, const synnax::udp::socket::Socket &socket) {
    auto props = Properties::from(socket);
    // A task on the socket has the port, so the test takes a free one.
    if (const auto held = devices.open_properties(socket.key.to_string());
        held.has_value() && held->at("local_port") == props.local_port)
        props.local_port = 0;
    return open(props).second;
}
}

std::unique_ptr<task::Factory> create_factory() {
    auto devices = std::make_shared<Devices>(open);
    return std::make_unique<
        bus::Factory<synnax::udp::ReadConfig, synnax::udp::WriteConfig, Properties>>(
        bus::FactoryConfig<Properties>{
            .name = INTEGRATION_NAME,
            .read_type = READ_TASK_TYPE,
            .write_type = WRITE_TASK_TYPE,
            .kind = "UDP",
            .connect = [devices](
                           const std::shared_ptr<task::Context> &,
                           const Device &dev,
                           const transport::Report &report
                       ) { return devices->acquire(dev, report); },
            .retrieve = retrieve,
            .datagram = true,
            .connectionless = true,
            .check_send =
                [](const Device &dev) {
                    if (dev.props.remote.has_value()) return x::errors::NIL;
                    return x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        "The socket '" + dev.name +
                            "' has no remote to send to. Set a remote on the socket."
                    );
                },
            .scan =
                bus::Scan{
                    .type = SCAN_TASK_TYPE,
                    .name = SCAN_TASK_NAME,
                    .commands = {
                        {bus::TEST_CONNECTION_CMD_TYPE,
                         bus::test_connection<synnax::udp::socket::Socket>(
                             [devices](
                                 const synnax::udp::socket::Socket &socket,
                                 const std::optional<synnax::secret::Grant> &
                             ) { return test(*devices, socket); }
                         )},
                    },
                },
        }
    );
}
}
