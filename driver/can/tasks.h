// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/can/can.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/icd/reader.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief Source reads the ICD messages of the entries of a read task from the frames
/// of a CAN socket of its own.
class Source final : public common::Source {
    transport::Opener open;
    icd::Reader reader;
    /// @brief bound holds the channel of each binding.
    std::vector<synnax::channel::Channel> bound;
    bool data_saving_disabled;
    /// @brief conn is the connection to the socket while the source runs.
    std::unique_ptr<transport::Connection> conn;
    /// @brief stamp is the time of the last frame.
    x::telem::Timestamp stamp;

public:
    /// @param open opens the socket.
    /// @param reader reads the messages of the entries.
    /// @param bound the channel of each binding of the entries.
    /// @param data_saving_disabled true when the task streams its data without saving
    /// it.
    Source(
        transport::Opener open,
        icd::Reader reader,
        std::vector<synnax::channel::Channel> bound,
        bool data_saving_disabled
    );

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override;

    [[nodiscard]] std::vector<synnax::channel::Channel> channels() const override;

    /// @brief opens the socket.
    /// @returns transport::CONFIG_ERROR or transport::CRITICAL_ERROR when the socket
    /// cannot open with the settings of the device. An interface that is missing,
    /// down, or bus-off does not fail the start.
    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override;

    /// @brief closes the socket.
    x::errors::Error stop() override;

    /// @brief reads into fr the messages of up to bus::BATCH frames: the frames that
    /// arrive within bus::READ_TIMEOUT, and then the frames that the socket holds. A
    /// frame takes the time at which the kernel received it, or 1 ns after the last
    /// frame when that is later. A frame that matches no message adds nothing.
    /// @returns transport::UNREACHABLE_ERROR while the interface is missing, down, or
    /// bus-off, with the command that fixes it. An error after the first frame of a
    /// read keeps the frames, and the next read returns it.
    common::ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override;
};

/// @brief configures a read task that reads entries from the CAN device dev, through a
/// socket that open opens with the filters of the messages of entries.
/// @param cfg the options of the task.
/// @returns the error of the retrieve of the ICDs of entries or their channels, the
/// error of check_fd for each message that the task reads, and the error of
/// icd::Reader::create.
std::pair<common::ConfigureResult, x::errors::Error> configure_entries(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const synnax::task::PersistConfig &cfg,
    const std::vector<synnax::bus::ReadEntry> &entries,
    const bus::Device<synnax::can::bus::Bus> &dev,
    const Open &open
);
}
