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
#include <stdexcept>
#include <string>
#include <utility>

#include "client/cpp/secret/secret.h"
#include "client/cpp/synnax.h"
#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/server/json.gen.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "client/cpp/tcp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/scan_task.h"
#include "driver/tcp/client.h"
#include "driver/tcp/tcp.h"
#include "driver/transport/transport.h"

namespace driver::tcp {
std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const x::net::Endpoint &address) {
    auto [client, err] = Client::connect(address.host, address.port, CONNECT_TIMEOUT);
    return {std::move(client), err};
}

std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key) {
    const auto [server_key, parse_err] = x::uuid::UUID::parse(key);
    if (parse_err)
        return {
            Device{},
            x::errors::Error(
                x::errors::VALIDATION,
                "the TCP server key '" + key + "' is not a valid UUID"
            ),
        };
    auto [server, err] = client.tcp.servers.retrieve(server_key);
    if (err) return {Device{}, err};
    return {
        Device{
            .key = server.key.to_string(),
            .name = std::move(server.name),
            .props = std::move(server.address),
            .rack = server.rack,
        },
        x::errors::NIL,
    };
}

transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev) {
    const auto [key, parse_err] = x::uuid::UUID::parse(dev.key);
    if (parse_err)
        throw std::invalid_argument(
            "the key of TCP server '" + dev.name + "' is not a UUID: " + dev.key
        );
    return [ctx = std::move(ctx),
            server = key](const transport::Reach reach, const x::errors::Error &err) {
        bus::set_reach_status(
            *ctx,
            synnax::tcp::server::Status{
                .details =
                    {.server = server, .connected = reach == transport::Reach::REACHED},
                .owner = synnax::tcp::server::resource_id(server),
            },
            reach,
            err
        );
    };
}

namespace {
/// @brief connects to server once and closes the connection. A connection of a task to
/// the same address passes with no other, because some servers accept only one.
x::errors::Error test(Devices &devices, const synnax::tcp::server::Server &server) {
    if (devices.open_properties(server.key.to_string()) == server.address.to_json())
        return x::errors::NIL;
    return open(server.address).second;
}
}

std::unique_ptr<task::Factory> create_factory() {
    auto devices = std::make_shared<Devices>(open);
    return std::make_unique<bus::Factory<
        synnax::tcp::ReadConfig,
        synnax::tcp::WriteConfig,
        x::net::Endpoint>>(bus::FactoryConfig<x::net::Endpoint>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "TCP",
        .connect = [devices](
                       const std::shared_ptr<task::Context> &,
                       const Device &dev,
                       const transport::Report &report
                   ) { return devices->acquire(dev, report); },
        .retrieve = retrieve,
        .report_status = report_status,
        .scan = bus::Scan{
            .type = SCAN_TASK_TYPE,
            .name = SCAN_TASK_NAME,
            .commands = {
                {bus::TEST_CONNECTION_CMD_TYPE,
                 bus::test_connection<synnax::tcp::server::Server>(
                     [devices](
                         const synnax::tcp::server::Server &server,
                         const std::optional<synnax::secret::Grant> &
                     ) { return test(*devices, server); }
                 )},
            },
        },
    });
}
}
