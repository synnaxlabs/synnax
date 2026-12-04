// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/device/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/serial/pty.h"
#include "driver/serial/serial.h"
#include "driver/task/task.h"

namespace driver::serial {
namespace {
/// @brief SerialFactory runs serial tasks on a device of a live Core, which a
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
    synnax::device::Device dev;

    void SetUp() override {
        PtyTest::SetUp();
        const auto rack = ASSERT_NIL_P(this->client->racks.create("serial_factory"));
        this->dev = synnax::device::Device{
            .key = make_unique_channel_name("serial_device"),
            .rack = rack.key,
            .location = this->path(),
            .make = "serial",
            .model = "serial",
            .name = "serial device",
        };
        this->dev.properties = this->props().to_json();
        ASSERT_NIL(this->client->devices.create(this->dev));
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
        cfg.device = this->dev.key;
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

    /// @returns the status of the device that the Core holds.
    synnax::device::Status status() {
        const auto stored = ASSERT_NIL_P(this->client->devices.retrieve(
            this->dev.key,
            synnax::device::RetrieveOptions{.include_status = true}
        ));
        EXPECT_TRUE(stored.status.has_value());
        return stored.status.value_or(synnax::device::Status{});
    }
};
}

/// @brief it should mark the device connected while its read task reads, and not
/// connected once the task stops.
TEST_F(SerialFactory, MarksDeviceConnectedWhileReadTaskReads) {
    const auto tsk = this->configure_read();
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    EXPECT_EQ(status.details.rack, this->dev.rack);
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}
}
