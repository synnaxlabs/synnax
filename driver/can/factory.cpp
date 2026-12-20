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
#include <vector>

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/json.gen.h"
#include "client/cpp/can/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/can/can.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/scan_task.h"
#include "driver/can/session.h"
#include "driver/can/status.h"
#include "driver/can/tasks.h"
#include "driver/common/factory.h"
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

namespace {
/// @returns the factory of the tasks that read and send ICD messages on CAN buses.
std::unique_ptr<task::Factory> create_buses(const std::shared_ptr<Sessions> &sessions) {
    using Config = bus::FactoryConfig<synnax::can::bus::Bus, synnax::can::ReadEntry>;
    return std::make_unique<bus::Factory<
        synnax::can::ReadConfig,
        synnax::can::WriteConfig,
        synnax::can::bus::Bus>>(Config{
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
        .sends =
            [](const synnax::can::ReadEntry &entry) { return !entry.requests.empty(); },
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
                    const std::vector<synnax::can::ReadEntry> &entries,
                    const Device &dev
                ) { return configure_entries(ctx, task, cfg, entries, dev, sessions); },
    });
}

/// @brief Factory configures the scan task, and passes each other task to buses.
class Factory final : public task::Factory {
    std::unique_ptr<task::Factory> buses;
    std::shared_ptr<Backend> backend;

public:
    Factory(std::unique_ptr<task::Factory> buses, std::shared_ptr<Backend> backend):
        buses(std::move(buses)), backend(std::move(backend)) {}

    std::string name() override { return INTEGRATION_NAME; }

    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        if (task.type != SCAN_TASK_TYPE)
            return this->buses->configure_task(ctx, task, cmd_key, cancel);
        return {std::make_unique<ScanTask>(ctx, task, this->backend), true};
    }

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        return common::configure_initial_factory_tasks(
            this,
            ctx,
            rack,
            SCAN_TASK_NAME,
            SCAN_TASK_TYPE,
            INTEGRATION_NAME,
            cancel
        );
    }
};
}

std::unique_ptr<task::Factory> create_factory(std::shared_ptr<Backend> backend) {
    auto sessions = std::make_shared<Sessions>(Session::Config{.backend = backend});
    return std::make_unique<Factory>(create_buses(sessions), std::move(backend));
}
}
