// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/json.gen.h"
#include "client/cpp/can/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/bus/factory.h"
#include "driver/can/can.h"
#include "driver/can/frame.h"
#include "driver/can/tasks.h"
#include "driver/errors/errors.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::can {
using Device = bus::Device<synnax::can::bus::Bus>;

namespace {
/// @brief reads the legacy CAN device with key as a bus.
std::pair<Device, x::errors::Error>
retrieve_legacy(const synnax::Synnax &client, const std::string &key) {
    auto [dev, err] = bus::retrieve_device<synnax::can::Properties>(
        client.devices,
        key
    );
    if (err) return {Device{}, err};
    std::optional<synnax::can::bus::FD> fd;
    if (dev.props.fd.has_value())
        fd = synnax::can::bus::FD{.data_bitrate = dev.props.fd->data_bitrate};
    return {
        Device{
            .key = dev.key,
            .name = dev.name,
            .props =
                synnax::can::bus::Bus{
                    .rack = dev.rack,
                    .name = dev.name,
                    .backend = dev.props.backend,
                    .interface = dev.props.port,
                    .bitrate = dev.props.bitrate,
                    .fd = fd,
                    .listen_only = dev.props.listen_only,
                },
            .rack = dev.rack,
        },
        x::errors::NIL,
    };
}
}

std::unique_ptr<task::Factory> create_factory(const Open &open) {
    return std::make_unique<bus::Factory<
        synnax::can::ReadConfig,
        synnax::can::WriteConfig,
        synnax::can::bus::Bus>>(bus::FactoryConfig<synnax::can::bus::Bus>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "CAN",
        .connect = [open](const Device &dev, const transport::Report &report)
            -> std::pair<std::shared_ptr<transport::Connection>, x::errors::Error> {
            auto conn = std::make_shared<transport::Connection>(
                transport::Connection::Config{
                    .open = [open, props = dev.props] { return open(props, {}); },
                    .report = report,
                }
            );
            auto guard = conn->lock();
            if (const auto err = guard.transport().second.skip(
                    transport::UNREACHABLE_ERROR
                ))
                return {nullptr, err};
            return {std::move(conn), x::errors::NIL};
        },
        .retrieve = retrieve_legacy,
        .datagram = true,
        .connectionless = true,
        .check_send =
            [](const Device &dev) {
                if (!dev.props.listen_only) return x::errors::NIL;
                return x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "The device '" + dev.name +
                        "' is listen-only, so it cannot send frames. Turn off "
                        "listen-only on the device."
                );
            },
        .header = [](const Device &dev,
                     const synnax::icd::ICD &ic,
                     const synnax::icd::Message &msg)
            -> std::pair<bus::Encode, x::errors::Error> {
            if (const auto err = check_fd(dev, ic, msg)) return {nullptr, err};
            return header(ic, msg);
        },
        .read = [open](
                    const std::shared_ptr<task::Context> &ctx,
                    const synnax::task::Task &task,
                    const synnax::task::PersistConfig &cfg,
                    const std::vector<synnax::bus::ReadEntry> &entries,
                    const Device &dev
                ) { return configure_entries(ctx, task, cfg, entries, dev, open); },
    });
}
}
