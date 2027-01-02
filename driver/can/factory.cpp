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
#include <vector>

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/json.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/json.gen.h"
#include "client/cpp/can/types.gen.h"
#include "client/cpp/secret/secret.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/scan_task.h"
#include "driver/can/can.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/status.h"
#include "driver/can/tasks.h"
#include "driver/errors/errors.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::can {
using Device = bus::Device<synnax::can::bus::Bus>;

namespace {
/// @brief reads the CAN bus with key.
std::pair<Device, x::errors::Error>
retrieve(const synnax::Synnax &client, const std::string &key) {
    const auto [bus_key, parse_err] = x::uuid::UUID::parse(key);
    if (parse_err) return {Device{}, parse_err};
    auto [b, err] = client.can.buses.retrieve(bus_key);
    if (err) return {Device{}, err};
    auto dev_key = b.key.to_string();
    auto name = b.name;
    const auto rack = b.rack;
    return {
        Device{
            .key = std::move(dev_key),
            .name = std::move(name),
            .props = std::move(b),
            .rack = rack,
        },
        x::errors::NIL,
    };
}

x::json::json to_json(const Interface &iface) {
    x::json::json j{{"adapter", synnax::can::bus::to_json(iface.adapter)}};
    if (iface.product.has_value()) j["product"] = *iface.product;
    if (iface.serial.has_value()) j["serial"] = *iface.serial;
    return j;
}

x::json::json to_json(const ListFailure &failure) {
    return {{"backend", failure.backend}, {"message", failure.error.data()}};
}

/// @returns a JSON array of the JSON of each of items.
x::json::json to_list(const auto &items) {
    auto list = x::json::json::array();
    for (const auto &item: items)
        list.push_back(to_json(item));
    return list;
}

/// @brief returns the command that answers with the interfaces that backend finds.
bus::Command list_interfaces(std::shared_ptr<Backend> backend) {
    return [backend = std::move(backend)](
               const synnax::task::Command &,
               const std::optional<synnax::secret::Grant> &,
               synnax::task::Status &reply
           ) {
        const auto found = backend->list();
        reply.variant = synnax::status::VARIANT_SUCCESS;
        reply.message = "Listed CAN interfaces";
        if (!found.failures.empty()) {
            reply.variant = synnax::status::VARIANT_WARNING;
            reply.message = "Failed to list all CAN interfaces";
            for (const auto &f: found.failures) {
                if (!reply.description.empty()) reply.description += '\n';
                reply.description += f.error.data();
            }
        }
        reply.details.data = x::json::json::object_t{
            {"interfaces", to_list(found.interfaces)},
            {"failures", to_list(found.failures)},
        };
    };
}
}

Report report_status(std::shared_ptr<task::Context> ctx) {
    return [ctx = std::move(ctx)](const synnax::can::bus::Status &status) {
        ctx->set_device_status(
            synnax::status::Status<x::json::json>::parse(
                x::json::Parser(status.to_json())
            )
        );
    };
}

std::unique_ptr<task::Factory> create_factory(std::shared_ptr<Backend> backend) {
    auto sessions = std::make_shared<Sessions>(Session::Config{.backend = backend});
    return std::make_unique<bus::Factory<
        synnax::can::ReadConfig,
        synnax::can::WriteConfig,
        synnax::can::bus::Bus>>(bus::FactoryConfig<synnax::can::bus::Bus>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "CAN",
        .connect =
            [sessions](
                const std::shared_ptr<task::Context> &ctx,
                const Device &dev,
                const transport::Report &report
            ) -> std::pair<std::shared_ptr<transport::Connection>, x::errors::Error> {
            auto [session, err] = sessions->acquire(dev.props, report_status(ctx));
            if (err) return {nullptr, err};
            return {
                std::make_shared<transport::Connection>(transport::Connection::Config{
                    .open = write_opener(std::move(session)),
                    .report = report,
                }),
                x::errors::NIL,
            };
        },
        .retrieve = retrieve,
        .datagram = true,
        // The session of the bus sets its status.
        .connectionless = true,
        .check_send =
            [](const Device &dev) {
                if (!dev.props.listen_only) return x::errors::NIL;
                return x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "The CAN bus '" + dev.name +
                        "' is listen-only, so it cannot send frames. Turn off "
                        "listen-only on the bus."
                );
            },
        .header = [](const Device &dev,
                     const synnax::icd::ICD &ic,
                     const synnax::icd::Message &msg)
            -> std::pair<bus::Encode, x::errors::Error> {
            if (const auto err = check_fd(dev, ic, msg)) return {nullptr, err};
            return header(ic, msg);
        },
        .read = [sessions](
                    const std::shared_ptr<task::Context> &ctx,
                    const synnax::task::Task &task,
                    const synnax::task::PersistConfig &cfg,
                    const std::vector<synnax::bus::ReadEntry> &entries,
                    const Device &dev
                ) { return configure_entries(ctx, task, cfg, entries, dev, sessions); },
        .scan =
            bus::Scan{
                .type = SCAN_TASK_TYPE,
                .name = SCAN_TASK_NAME,
                .commands = {
                    {LIST_INTERFACES_CMD_TYPE, list_interfaces(std::move(backend))},
                    {bus::TEST_CONNECTION_CMD_TYPE,
                     bus::test_connection<synnax::can::bus::Bus>(
                         [sessions](
                             const synnax::can::bus::Bus &b,
                             const std::optional<synnax::secret::Grant> &
                         ) { return sessions->verify(b); }
                     )},
                },
            },
    });
}
}
