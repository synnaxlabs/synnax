// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <stdexcept>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/serial/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/serial/pty.h"
#include "driver/serial/serial.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
/// @brief SerialFactory runs serial tasks on a serial port of a live Core, which a
/// pseudo-terminal plays.
class SerialFactory : public PtyTest {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory = create_factory();
    synnax::serial::port::Port port;

    void SetUp() override {
        PtyTest::SetUp();
        const auto rack = ASSERT_NIL_P(this->client->racks.create("serial_factory"));
        this->port = synnax::serial::port::Port{
            .rack = rack.key,
            .name = "serial port",
            .path = this->path(),
        };
        ASSERT_NIL(this->client->serial.ports.create(this->port));
    }

    /// @returns a read task that reads lines of one text field into a virtual channel.
    std::unique_ptr<task::Task> configure_read() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("serial_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        synnax::icd::DelimitedTextField v;
        v.key = x::uuid::create();
        v.name = "v";
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "reading";
        m.payload = synnax::icd::TextPayload{.fields = {v}};
        synnax::icd::ICD ic;
        ic.key = x::uuid::create();
        ic.name = "sensor";
        ic.framing = synnax::icd::DelimitedFraming{};
        ic.messages = {m};
        EXPECT_NIL(this->client->icds.create(ic));
        synnax::serial::ReadConfig cfg;
        cfg.device = this->port.key;
        cfg.entries = {{
            .icd = ic.key,
            .messages = {{
                .message = m.key,
                .bindings = {{.field = v.key, .channel = ch.key}},
            }},
        }};
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "serial read",
                .type = READ_TASK_TYPE,
                .config = cfg.to_json(),
            },
            "configure",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns the last status that the tasks set on the serial port.
    synnax::serial::port::Status status() {
        EXPECT_TRUE(this->ctx->device_snapshot().empty());
        const auto statuses = this->ctx->resource_snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return synnax::serial::port::Status{};
        EXPECT_EQ(
            statuses.back().owner,
            synnax::serial::port::resource_id(this->port.key)
        );
        auto status = synnax::serial::port::Status::parse(
            x::json::Parser(statuses.back().to_json())
        );
        EXPECT_EQ(status.details.port, this->port.key);
        EXPECT_EQ(status.details.rack, this->port.rack);
        return status;
    }
};
}

/// @brief it should mark the serial port connected while its read task reads, and not
/// connected once the task stops.
TEST_F(SerialFactory, MarksPortConnectedWhileReadTaskReads) {
    const auto tsk = this->configure_read();
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

namespace {
/// @returns the one status that report set on ctx for reach and err.
synnax::serial::port::Status
reported(const transport::Reach reach, const x::errors::Error &err = x::errors::NIL) {
    const auto ctx = std::make_shared<task::MockContext>(
        std::make_shared<synnax::Synnax>(new_test_client())
    );
    const auto key = x::uuid::create();
    report_status(ctx, Device{.key = key.to_string(), .name = "oven", .rack = 7})(
        reach,
        err
    );
    const auto statuses = ctx->resource_snapshot();
    EXPECT_EQ(statuses.size(), 1);
    if (statuses.empty()) return synnax::serial::port::Status{};
    EXPECT_EQ(statuses[0].owner, synnax::serial::port::resource_id(key));
    auto status = synnax::serial::port::Status::parse(
        x::json::Parser(statuses[0].to_json())
    );
    EXPECT_EQ(status.details.port, key);
    EXPECT_EQ(status.details.rack, 7);
    return status;
}
}

/// @brief it should report a reached port as connected.
TEST(ReportStatus, ReportsReachedPortConnected) {
    const auto status = reported(transport::Reach::REACHED);
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
}

/// @brief it should warn, with the error, when the tasks cannot reach the port.
TEST(ReportStatus, WarnsWhenPortUnreached) {
    const auto status = reported(
        transport::Reach::UNREACHED,
        x::errors::Error(transport::UNREACHABLE_ERROR, "port is busy")
    );
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach device");
    EXPECT_EQ(status.description, "port is busy");
}

/// @brief it should report a released port as not connected.
TEST(ReportStatus, ReportsReleasedPortNotConnected) {
    const auto status = reported(transport::Reach::RELEASED);
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should refuse a port whose key is not a UUID.
TEST(ReportStatus, ThrowsOnInvalidKey) {
    const auto ctx = std::make_shared<task::MockContext>(
        std::make_shared<synnax::Synnax>(new_test_client())
    );
    EXPECT_THROW(
        report_status(ctx, Device{.key = "oven", .name = "oven"}),
        std::invalid_argument
    );
}
}
