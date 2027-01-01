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
#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/serial/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/scan_task.h"
#include "driver/serial/list.h"
#include "driver/serial/ports.h"
#include "driver/serial/serial.h"

namespace driver::serial {
namespace {
/// @returns the device of port, whose properties open it.
Device to_device(synnax::serial::port::Port port) {
    return {
        .key = port.key.to_string(),
        .name = std::move(port.name),
        .props = Settings{.path = std::move(port.path), .line = port.line},
        .rack = port.rack,
    };
}

/// @brief returns the command that answers with the ports that lister finds.
bus::Command list_ports(Lister lister) {
    return [lister = std::move(lister)](
               const synnax::task::Command &,
               const std::optional<synnax::secret::Grant> &,
               synnax::task::Status &reply
           ) {
        const auto [found, err] = lister();
        if (err) {
            reply.message = "Failed to list serial ports";
            reply.description = err.data();
            return;
        }
        auto ports = x::json::json::array();
        for (const auto &port: found) {
            x::json::json j{{"path", port.path}};
            if (port.description.has_value()) j["description"] = *port.description;
            ports.push_back(std::move(j));
        }
        reply.variant = synnax::status::VARIANT_SUCCESS;
        reply.message = "Listed serial ports";
        reply.details.data = x::json::json::object_t{{"ports", std::move(ports)}};
    };
}
}

std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key) {
    const auto [port_key, parse_err] = x::uuid::UUID::parse(key);
    if (parse_err)
        return {
            Device{},
            x::errors::Error(
                x::errors::VALIDATION,
                "the serial port key '" + key + "' is not a valid UUID"
            ),
        };
    auto [port, err] = client.serial.ports.retrieve(port_key);
    if (err) return {Device{}, err};
    return {to_device(std::move(port)), x::errors::NIL};
}

transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev) {
    const auto [key, parse_err] = x::uuid::UUID::parse(dev.key);
    if (parse_err)
        throw std::invalid_argument(
            "the key of serial port '" + dev.name + "' is not a UUID: " + dev.key
        );
    return
        [ctx = std::move(ctx),
         port = key,
         rack = dev.rack](const transport::Reach reach, const x::errors::Error &err) {
            bus::set_reach_status(
                *ctx,
                synnax::serial::port::Status{
                    .details =
                        {
                            .rack = rack,
                            .port = port,
                            .connected = reach == transport::Reach::REACHED,
                        },
                    .owner = synnax::serial::port::resource_id(port),
                },
                reach,
                err
            );
        };
}

std::unique_ptr<task::Factory> create_factory(Lister lister) {
    auto ports = std::make_shared<Ports>();
    return std::make_unique<
        bus::
            Factory<synnax::serial::ReadConfig, synnax::serial::WriteConfig, Settings>>(
        bus::FactoryConfig<Settings>{
            .name = INTEGRATION_NAME,
            .read_type = READ_TASK_TYPE,
            .write_type = WRITE_TASK_TYPE,
            .kind = INTEGRATION_NAME,
            .connect = [ports](
                           const std::shared_ptr<task::Context> &,
                           const Device &dev,
                           const transport::Report &report
                       ) { return ports->acquire(dev, report); },
            .retrieve = retrieve,
            .report_status = report_status,
            .scan = bus::Scan{
                .type = SCAN_TASK_TYPE,
                .name = SCAN_TASK_NAME,
                .commands = {
                    {LIST_PORTS_CMD_TYPE, list_ports(std::move(lister))},
                    {bus::TEST_CONNECTION_CMD_TYPE,
                     bus::test_connection<synnax::serial::port::Port>(
                         [ports](
                             const synnax::serial::port::Port &port,
                             const std::optional<synnax::secret::Grant> &
                         ) { return ports->test(to_device(port)); }
                     )},
                },
            },
        }
    );
}
}
