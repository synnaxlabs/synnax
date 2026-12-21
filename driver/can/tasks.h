// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <string>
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
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/requester.h"
#include "driver/can/session.h"
#include "driver/can/status.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/icd/reader.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief returns the report that sets the status of a CAN bus through ctx, for the
/// next flush of its device statuses.
Report report_status(std::shared_ptr<task::Context> ctx);

/// @brief Acquire returns the session of the bus of a read task.
/// @returns transport::CONFIG_ERROR or transport::CRITICAL_ERROR when the bus cannot
/// open with its settings, as Sessions::acquire does.
using Acquire = std::function<std::pair<std::shared_ptr<Session>, x::errors::Error>()>;

/// @brief Source reads the ICD messages of the entries of a read task from its
/// subscription to the session of its bus, and sends the requests of the entries.
class Source final : public common::Source {
    Acquire acquire;
    std::vector<Selector> selected;
    icd::Reader reader;
    Requester requester;
    std::vector<synnax::channel::Channel> bound;
    bool data_saving_disabled;
    /// @brief session is the session of the bus while the source runs, and sub is the
    /// subscription to it.
    std::shared_ptr<Session> session;
    std::unique_ptr<Subscription> sub;
    /// @brief messages holds the messages of the last read.
    std::vector<Message> messages;
    /// @brief stamp is the time of the last message.
    x::telem::Timestamp stamp;

public:
    /// @param acquire returns the session of the bus.
    /// @param selected the selector of each message of the entries.
    /// @param reader reads the messages of the entries.
    /// @param requester sends the requests of the entries.
    /// @param bound the channel of each binding of the entries.
    /// @param data_saving_disabled true when the task streams its data without saving
    /// it.
    Source(
        Acquire acquire,
        std::vector<Selector> selected,
        icd::Reader reader,
        Requester requester,
        std::vector<synnax::channel::Channel> bound,
        bool data_saving_disabled
    );

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override;

    [[nodiscard]] std::vector<synnax::channel::Channel> channels() const override;

    /// @brief subscribes to the session of the bus, and makes each request due.
    /// @returns transport::CONFIG_ERROR or transport::CRITICAL_ERROR when the bus
    /// cannot open with its settings. An interface that is missing, down, or bus-off
    /// does not fail the start.
    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override;

    /// @brief ends the subscription, which closes the session when no other task holds
    /// it.
    x::errors::Error stop() override;

    /// @brief reads into fr up to bus::BATCH messages, and then sends the requests that
    /// are due. It reads the messages that arrive within bus::READ_TIMEOUT or before
    /// the next request is due, and then the messages that the subscription holds. A
    /// message takes the time that the session gives its last frame, or 1 ns after the
    /// last message when that is later. A read after a loss warns that the task or the
    /// host dropped frames, or that a message of several frames did not arrive whole. A
    /// read with no other warning warns of a request that did not go out, until one
    /// does.
    /// @returns transport::UNREACHABLE_ERROR while the interface is missing, down, or
    /// bus-off, with what to check or the command that fixes it. A read returns the
    /// frames that arrived before the port failed, and the next read returns the error.
    common::ReadResult read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override;
};

/// @brief configures a read task that reads entries from the CAN bus dev, through a
/// subscription to the session of dev in sessions that selects the messages of
/// entries.
/// @param cfg the options of the task.
/// @returns the error of the retrieve of the ICDs of entries or their channels, the
/// error of check_fd for each message that the task reads, and the errors of
/// icd::Reader::create and Requester::create.
std::pair<common::ConfigureResult, x::errors::Error> configure_entries(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const synnax::task::PersistConfig &cfg,
    const std::vector<synnax::bus::ReadEntry> &entries,
    const bus::Device<synnax::can::bus::Bus> &dev,
    const std::shared_ptr<Sessions> &sessions
);

/// @brief returns the opener of the transports of a write task on session, as
/// transport::Connection takes it. The opener holds session, so a transport that
/// closes after a failed send leaves the port of the session open. A write sends the
/// one frame in its bytes, in the layout that parse reads, through session, and a read
/// gets no bytes.
/// @returns from a write the error of Session::send, or VALIDATION when its bytes are
/// not one frame.
transport::Opener write_opener(std::shared_ptr<Session> session);
}
