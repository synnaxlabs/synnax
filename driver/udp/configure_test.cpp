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

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/device/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/task/task.h"
#include "driver/udp/udp.h"

namespace driver::udp {
namespace {
/// @brief UDPConfigure configures UDP tasks on a device of a live Core.
class UDPConfigure : public ::testing::Test {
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
        const auto rack = ASSERT_NIL_P(this->client->racks.create("udp_configure"));
        synnax::udp::Properties props;
        props.local_address = "127.0.0.1";
        props.local_port = 5031;
        this->dev = synnax::device::Device{
            .key = make_unique_channel_name("udp_device"),
            .rack = rack.key,
            .location = "127.0.0.1",
            .make = "udp",
            .model = "udp",
            .name = "udp device",
        };
        this->dev.properties = props.to_json();
        ASSERT_NIL(this->client->devices.create(this->dev));
    }

    /// @returns the task of a commanded configure of a read task named name with
    /// entries, or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::string &name = "udp read"
    ) {
        synnax::udp::ReadConfig cfg;
        cfg.device = this->dev.key;
        cfg.entries = entries;
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = name,
                .type = READ_TASK_TYPE,
                .config = cfg.to_json(),
            },
            "start-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const synnax::bus::ReadEntry &entry,
        const std::string &name = "udp read"
    ) {
        return this->configure_task(std::vector{entry}, name);
    }

    /// @returns the status of a commanded configure of a read task with entry that
    /// fails.
    synnax::task::Status configure(const synnax::bus::ReadEntry &entry) {
        EXPECT_EQ(this->configure_task(entry), nullptr);
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    /// @returns the task of a commanded configure of a write task with cfg, or nullptr
    /// when the configure fails.
    std::unique_ptr<task::Task> configure_write(const synnax::udp::WriteConfig &cfg) {
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "udp write",
                .type = WRITE_TASK_TYPE,
                .config = cfg.to_json(),
            },
            "start-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns an ICD of one text message with field v, which it creates.
    synnax::icd::ICD text(
        const synnax::icd::DelimitedTextField &v,
        std::optional<synnax::icd::Framing> framing
    ) {
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "reading";
        m.payload = synnax::icd::TextPayload{.fields = {v}};
        synnax::icd::ICD ic;
        ic.key = x::uuid::create();
        ic.name = "sensor";
        ic.framing = std::move(framing);
        ic.messages = {m};
        EXPECT_NIL(this->client->icds.create(ic));
        return ic;
    }

    /// @returns an entry that reads one text field into the channel with key, on an ICD
    /// with framing that it creates.
    synnax::bus::ReadEntry lines(
        const synnax::channel::Key key,
        std::optional<synnax::icd::Framing> framing = synnax::icd::DelimitedFraming{}
    ) {
        synnax::icd::DelimitedTextField v;
        v.key = x::uuid::create();
        v.name = "v";
        const auto ic = this->text(v, std::move(framing));
        return {
            .icd = ic.key,
            .messages = {{
                .message = ic.messages[0].key,
                .bindings = {{.field = v.key, .channel = key}},
            }},
        };
    }

    /// @returns a virtual float64 channel that it creates.
    synnax::channel::Channel channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("udp_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }
};
}

/// @brief it should refuse a write task on a device with no remote, and name the
/// device.
TEST_F(UDPConfigure, RefusesWriteTaskOnDeviceWithNoRemote) {
    synnax::udp::WriteConfig cfg;
    cfg.device = this->dev.key;
    cfg.targets = {
        {.icd = x::uuid::create(), .message = {.message = x::uuid::create()}}
    };
    ASSERT_EQ(this->configure_write(cfg), nullptr);
    const auto statuses = this->ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    EXPECT_EQ(
        statuses[0].description,
        "The device 'udp device' has no remote to send to. Set a remote on the device."
    );
}

/// @brief it should refuse a read task that polls on a device with no remote, and name
/// the device.
TEST_F(UDPConfigure, RefusesPolledReadTaskOnDeviceWithNoRemote) {
    auto entry = this->lines(this->channel().key);
    entry.poll = synnax::bus::Poll{.query = {'?'}, .rate = x::telem::Rate(1)};
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "The device 'udp device' has no remote to send to. Set a remote on the device."
    );
}

/// @brief it should configure a read task on a device with no remote when only a
/// disabled entry polls.
TEST_F(UDPConfigure, ConfiguresReadTaskWhosePolledEntryIsDisabled) {
    auto polled = this->lines(this->channel().key);
    polled.disabled = true;
    polled.poll = synnax::bus::Poll{.query = {'?'}, .rate = x::telem::Rate(1)};
    EXPECT_NE(
        this->configure_task(std::vector{this->lines(this->channel().key), polled}),
        nullptr
    );
}

/// @brief it should refuse a second read task on a device and name the first, and
/// configure the second once the first is gone.
TEST_F(UDPConfigure, RefusesSecondReadTaskOnDevice) {
    const auto entry = this->lines(this->channel().key);
    auto first = this->configure_task(entry, "oven");
    ASSERT_NE(first, nullptr);
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "A UDP device runs one read task at a time, and the task 'oven' reads from "
        "this device. Add these entries to that task."
    );
    first.reset();
    EXPECT_NE(this->configure_task(entry), nullptr);
}

/// @brief it should configure a read task of an ICD with no framing, since each
/// datagram holds one message.
TEST_F(UDPConfigure, ConfiguresReadTaskOfUnframedICD) {
    EXPECT_NE(
        this->configure_task(this->lines(this->channel().key, std::nullopt)),
        nullptr
    );
}

/// @brief it should configure a write task of an ICD with no framing, since each
/// datagram holds one message.
TEST_F(UDPConfigure, ConfiguresWriteTaskOfUnframedICD) {
    synnax::udp::Properties props;
    props.local_address = "127.0.0.1";
    props.local_port = 5031;
    props.remote = synnax::udp::Remote{.host = "127.0.0.1", .port = 5032};
    this->dev.key = make_unique_channel_name("udp_device");
    this->dev.properties = props.to_json();
    ASSERT_NIL(this->client->devices.create(this->dev));
    synnax::icd::DelimitedTextField v;
    v.key = x::uuid::create();
    v.name = "v";
    const auto ic = this->text(v, std::nullopt);
    synnax::icd::ChannelWriteBinding b;
    b.field = v.key;
    b.channel = this->channel().key;
    synnax::udp::WriteConfig cfg;
    cfg.device = this->dev.key;
    cfg.targets = {
        {.icd = ic.key, .message = {.message = ic.messages[0].key, .bindings = {b}}}
    };
    EXPECT_NE(this->configure_write(cfg), nullptr);
}

/// @brief it should leave the status of the device alone while its read task reads,
/// since an open socket says nothing about whether the device answers.
TEST_F(UDPConfigure, LeavesDeviceStatusWhileReadTaskReads) {
    synnax::udp::Properties props;
    props.local_address = "127.0.0.1";
    props.remote = synnax::udp::Remote{.host = "127.0.0.1", .port = 9};
    this->dev.key = make_unique_channel_name("udp_device");
    this->dev.properties = props.to_json();
    ASSERT_NIL(this->client->devices.create(this->dev));
    const auto tsk = this->configure_task(this->lines(this->channel().key));
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    const auto stored = ASSERT_NIL_P(this->client->devices.retrieve(
        this->dev.key,
        synnax::device::RetrieveOptions{.include_status = true}
    ));
    tsk->stop(false);
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status.value().message, "Device status unknown");
    EXPECT_FALSE(stored.status.value().details.connected);
}
}
