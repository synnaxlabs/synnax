// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/json/json.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/receiver.h"
#include "driver/bus/scan_task.h"
#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/common/common.h"
#include "driver/common/holders.h"
#include "driver/common/read_task.h"
#include "driver/common/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"

namespace driver::bus::testutil {
/// @returns a virtual channel of dt with key.
inline synnax::channel::Channel
channel(const synnax::channel::Key key, const x::telem::DataType &dt) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.data_type = dt;
    ch.is_virtual = true;
    return ch;
}

/// @returns a text field named name with a new key, at position in its line.
inline synnax::icd::DelimitedTextField
text_field(const std::string &name, const std::uint32_t position = 0) {
    synnax::icd::DelimitedTextField v;
    v.key = x::uuid::create();
    v.name = name;
    v.position = position;
    return v;
}

/// @brief Text names the parts of an ICD with one text message.
struct Text {
    /// @brief the name of the ICD.
    std::string icd = "sensor";
    /// @brief the name of the message.
    std::string message = "reading";
    /// @brief the text before the fields of each line.
    std::string prefix;
    /// @brief the framing of the ICD.
    std::optional<synnax::icd::Framing> framing = synnax::icd::DelimitedFraming{};
};

/// @returns an ICD with a new key and one text message, whose only field is v.
inline synnax::icd::ICD
text_icd(const synnax::icd::DelimitedTextField &v, const Text &text = {}) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = text.message;
    m.payload = synnax::icd::TextPayload{.prefix = text.prefix, .fields = {v}};
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = text.icd;
    ic.framing = text.framing;
    ic.messages = {m};
    return ic;
}

/// @brief adds to ic a text message whose lines hold only text, and which names no
/// replies.
/// @returns the write of the message, which a request or a start request sends.
inline synnax::icd::WriteMessage
add_line(synnax::icd::ICD &ic, const std::string &text) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "request " + std::to_string(ic.messages.size());
    m.payload = synnax::icd::TextPayload{.prefix = text};
    ic.messages.push_back(m);
    return {.message = m.key};
}

/// @brief adds to ic a binary message of values, one unsigned byte field with a
/// default each, which names no replies.
/// @returns the write of the message, which a request or a start request sends.
inline synnax::icd::WriteMessage
add_bytes(synnax::icd::ICD &ic, const std::vector<std::uint8_t> &values) {
    synnax::icd::BinaryPayload p;
    for (std::size_t i = 0; i < values.size(); i++) {
        synnax::icd::UnsignedBinaryField f;
        f.key = x::uuid::create();
        f.name = "byte " + std::to_string(i);
        f.start_bit = static_cast<std::uint16_t>(i * 8);
        f.default_ = x::payload::Unsigned(values[i]);
        p.fields.emplace_back(f);
    }
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "request " + std::to_string(ic.messages.size());
    m.payload = p;
    ic.messages.push_back(m);
    return {.message = m.key};
}

/// @returns an entry that reads the field v of the message of ic into the channel
/// with key.
inline synnax::bus::ReadEntry read_entry(
    const synnax::icd::ICD &ic,
    const synnax::icd::DelimitedTextField &v,
    const synnax::channel::Key key
) {
    return {
        .icd = ic.key,
        .messages = {{
            .message = ic.messages[0].key,
            .bindings = {{.field = v.key, .channel = key}},
        }},
    };
}

/// @returns a target that writes the channel with key to the field v of the message
/// of ic.
inline synnax::bus::WriteTarget write_target(
    const synnax::icd::ICD &ic,
    const synnax::icd::DelimitedTextField &v,
    const synnax::channel::Key key
) {
    synnax::icd::ChannelWriteBinding b;
    b.field = v.key;
    b.channel = key;
    return {.icd = ic.key, .message = {.message = ic.messages[0].key, .bindings = {b}}};
}

/// @returns an entry that reads lines of one text field into the channel with key,
/// on an ICD with framing that it creates in the Core of client.
inline synnax::bus::ReadEntry create_lines(
    const synnax::Synnax &client,
    const synnax::channel::Key key,
    std::optional<synnax::icd::Framing> framing = synnax::icd::DelimitedFraming{}
) {
    const auto v = text_field("v");
    auto ic = text_icd(v, {.framing = std::move(framing)});
    ic.name += " " + ic.key.to_string();
    EXPECT_NIL(client.icds.create(ic));
    return read_entry(ic, v, key);
}

/// @returns a target that sends lines such as "SET,12.5" of the channel with key, on
/// an ICD that it creates in the Core of client.
inline synnax::bus::WriteTarget
create_setpoints(const synnax::Synnax &client, const synnax::channel::Key key) {
    const auto v = text_field("setpoint", 1);
    auto ic = text_icd(
        v,
        {.icd = "controller", .message = "setpoint", .prefix = "SET"}
    );
    ic.name += " " + ic.key.to_string();
    EXPECT_NIL(client.icds.create(ic));
    return write_target(ic, v, key);
}

/// @returns a write task named name that sends commands, the frames of channel, through
/// sender to the device that acquire opens.
inline std::unique_ptr<common::WriteTask> write_task(
    const std::shared_ptr<task::Context> &ctx,
    const std::string &name,
    Acquire acquire,
    Sender sender,
    const synnax::channel::Channel &channel,
    std::vector<x::telem::Frame> commands
) {
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = name;
    return std::make_unique<common::WriteTask>(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        std::make_unique<Sink>(
            std::move(acquire),
            std::move(sender),
            std::vector{channel}
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory(
            {channel.key},
            std::make_shared<std::vector<x::telem::Frame>>(std::move(commands))
        )
    );
}

/// @brief Lines is an ICD of lines such as "T,12.5" whose second item reads into
/// channel 2.
struct Lines {
    /// @brief the ICD of the lines.
    synnax::icd::ICD ic;
    /// @brief the entry that reads the second item of each line into channel 2.
    synnax::bus::ReadEntry entry;

    Lines() {
        const auto v = text_field("v", 1);
        this->ic = text_icd(v, {.prefix = "T"});
        this->entry = read_entry(this->ic, v, 2);
    }
};

/// @returns a read task named name that reads entry on ic into the stored float64
/// channel 2 from device, which acquire opens, and writes the frames to writes.
/// @param claims holds the claim of the task on device.
/// @param datagram is true when each read of the device holds whole messages.
inline std::unique_ptr<common::ReadTask> read_task(
    const std::shared_ptr<task::Context> &ctx,
    const std::string &name,
    Acquire acquire,
    common::ReadClaims &claims,
    const std::string &device,
    const synnax::bus::ReadEntry &entry,
    const synnax::icd::ICD &ic,
    const bool datagram,
    const std::shared_ptr<pipeline::testutil::WriterFactory> &writes
) {
    auto stored = channel(2, x::telem::FLOAT64_T);
    stored.is_virtual = false;
    const std::map<synnax::channel::Key, synnax::channel::Channel> channels{
        {stored.key, stored},
    };
    auto receiver = ASSERT_NIL_P(
        Receiver::create({entry}, {ic}, channels, {}, datagram)
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = name;
    return std::make_unique<common::ReadTask>(
        t,
        ctx,
        common::unlimited_retry_config(t.name),
        std::make_unique<Source>(
            std::move(acquire),
            ASSERT_NIL_P(claims.claim(device, t)),
            std::move(receiver),
            std::vector{common::Input{.ch = stored}},
            true
        ),
        writes
    );
}

/// @returns a write task named name that sends the command 4.5 of virtual float64
/// channel 2 to the device that acquire opens, as a line of one text field on an ICD
/// with framing.
/// @param datagram is true when each write to the device holds whole messages.
inline std::unique_ptr<common::WriteTask> setpoint_task(
    const std::shared_ptr<task::Context> &ctx,
    const std::string &name,
    Acquire acquire,
    const bool datagram,
    std::optional<synnax::icd::Framing> framing = synnax::icd::DelimitedFraming{}
) {
    const auto v = text_field("v");
    const auto ic = text_icd(
        v,
        {.icd = "valve", .message = "setpoint", .framing = std::move(framing)}
    );
    auto sender = ASSERT_NIL_P(
        Sender::create(
            {write_target(ic, v, 2)},
            {ic},
            {{2, channel(2, x::telem::FLOAT64_T)}},
            {},
            datagram
        )
    );
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    return write_task(
        ctx,
        name,
        std::move(acquire),
        std::move(sender),
        channel(2, x::telem::FLOAT64_T),
        std::move(commands)
    );
}

/// @returns the task that factory configures from t for the command with cmd_key, or
/// nullptr when the configure fails.
inline std::unique_ptr<task::Task> configure(
    task::Factory &factory,
    const std::shared_ptr<task::Context> &ctx,
    x::breaker::Breaker &cancel,
    const synnax::task::Task &t,
    const std::string &cmd_key = "start-cmd"
) {
    cancel.start();
    auto [tsk, handled] = factory.configure_task(ctx, t, cmd_key, cancel);
    cancel.stop();
    EXPECT_TRUE(handled);
    return std::move(tsk);
}

/// @brief expects factory to refuse an empty read task of read_type and an empty write
/// task of write_type, with a status that names each missing field.
inline void expect_missing_fields(
    task::Factory &factory,
    const std::string &read_type,
    const std::string &write_type
) {
    x::breaker::Breaker cancel;
    for (const auto &[type, description]:
         std::vector<std::pair<std::string, std::string>>{
             {read_type,
              "device: this field is required\nentries: at least one entry must be "
              "enabled"},
             {write_type,
              "device: this field is required\ntargets: at least one target must be "
              "enabled"},
         }) {
        const auto ctx = std::make_shared<task::MockContext>(nullptr);
        ASSERT_EQ(
            configure(
                factory,
                ctx,
                cancel,
                synnax::task::Task{.name = "t", .type = type}
            ),
            nullptr
        );
        const auto statuses = ctx->snapshot();
        ASSERT_EQ(statuses.size(), 1);
        ASSERT_EQ(statuses[0].message, "Failed to configure task");
        ASSERT_EQ(statuses[0].description, description);
    }
}

/// @brief configures a scan task of type with factory, and makes it run cmd.
/// @returns the reply.
[[nodiscard]] inline synnax::task::Status
exec_scan(task::Factory &factory, const std::string &type, synnax::task::Command cmd) {
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const synnax::task::Task task{
        .key = x::uuid::create(),
        .name = "Scanner",
        .type = type,
    };
    const auto scan = configure(factory, ctx, cancel, task);
    EXPECT_NE(scan, nullptr);
    if (scan == nullptr) return synnax::task::Status{};
    cmd.task = task.key;
    cmd.key = "cmd";
    scan->exec(cmd, cancel);
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses.size(), 1);
    return statuses.empty() ? synnax::task::Status{} : statuses.back();
}

/// @brief makes a scan task of type that factory configures test the connection of
/// device, the JSON of its record.
/// @returns the reply.
[[nodiscard]] inline synnax::task::Status test_connection(
    task::Factory &factory,
    const std::string &type,
    const x::json::json &device
) {
    return exec_scan(
        factory,
        type,
        synnax::task::Command{
            .type = TEST_CONNECTION_CMD_TYPE,
            .args = {{"device", device}},
        }
    );
}

/// @brief expects reply to say that a connection test passed.
inline void expect_passed(const synnax::task::Status &reply) {
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_SUCCESS) << reply.description;
    EXPECT_EQ(reply.message, "Connection test passed");
}

/// @brief expects reply to say that a connection test failed, with a description that
/// starts with description.
inline void
expect_failed(const synnax::task::Status &reply, const std::string &description) {
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(reply.message, "Connection test failed");
    EXPECT_TRUE(reply.description.starts_with(description)) << reply.description;
}
}
