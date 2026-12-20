// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/json.gen.h"
#include "client/cpp/can/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/can.h"
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/scan_task.h"
#include "driver/can/testutil.h"
#include "driver/task/task.h"

namespace driver::can {
namespace {
/// @brief CANConfigure configures CAN tasks on a bus of a live Core, with a fake
/// bus in place of the interface.
class CANConfigure : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory = create_factory(this->backend);
    synnax::rack::Key rack = 0;
    synnax::can::bus::Bus dev;

    void SetUp() override {
        this->rack = ASSERT_NIL_P(this->client->racks.create("can_configure")).key;
        this->set(
            synnax::can::bus::Bus{
                .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"},
            }
        );
    }

    /// @brief creates the bus b on the rack of the test, and makes it the bus of the
    /// tasks that the test configures.
    void set(synnax::can::bus::Bus b) {
        b.rack = this->rack;
        b.name = make_unique_channel_name("can_bus");
        ASSERT_NIL(this->client->can.buses.create(b));
        this->dev = std::move(b);
    }

    /// @returns the task of a commanded configure of a task of type with cfg, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure(const std::string &type, const x::json::json &cfg) {
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "can task",
                .type = type,
                .config = cfg,
            },
            "start-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns the description of the last status, after a configure that fails.
    std::string failure() {
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return "";
        EXPECT_EQ(statuses.back().message, "Failed to configure task");
        return statuses.back().description;
    }

    /// @returns a binary ICD with one message per entry of ids, each with an unsigned
    /// byte field, which it creates. An empty identifier gives a message with none.
    synnax::icd::ICD create_icd(
        const std::vector<std::optional<synnax::icd::CANIdentifier>> &ids,
        const std::optional<std::uint64_t> default_ = std::nullopt
    ) {
        synnax::icd::ICD ic;
        ic.key = x::uuid::create();
        ic.name = make_unique_channel_name("can_icd");
        for (const auto &id: ids) {
            synnax::icd::UnsignedBinaryField v;
            v.key = x::uuid::create();
            v.name = "v";
            if (default_.has_value()) v.default_ = x::payload::Unsigned{*default_};
            synnax::icd::BinaryPayload payload{.fields = {v}};
            if (id.has_value()) payload.identifier = *id;
            synnax::icd::Message m;
            m.key = x::uuid::create();
            m.name = "m" + std::to_string(ic.messages.size());
            m.payload = payload;
            ic.messages.push_back(m);
        }
        EXPECT_NIL(this->client->icds.create(ic));
        return ic;
    }

    /// @returns the key of a virtual float64 channel that it creates.
    synnax::channel::Key create_channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("can_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch.key;
    }

    /// @returns the config of a read task that reads message m of ic into a new
    /// channel.
    synnax::can::ReadConfig
    read(const synnax::icd::ICD &ic, const synnax::icd::Message &m) {
        const auto &f = std::get<synnax::icd::BinaryPayload>(m.payload);
        synnax::can::ReadConfig cfg;
        cfg.device = this->dev.key;
        cfg.entries = {{{
            .icd = ic.key,
            .messages = {{
                .message = m.key,
                .bindings =
                    {{.field = synnax::icd::base(f.fields[0]).key,
                      .channel = this->create_channel()}},
            }},
        }}};
        return cfg;
    }

    /// @returns the config of a write task that sends message m of ic from a
    /// command channel, every period when it has one.
    synnax::can::WriteConfig write(
        const synnax::icd::ICD &ic,
        const synnax::icd::Message &m,
        const std::optional<x::telem::TimeSpan> period = std::nullopt
    ) {
        synnax::icd::ChannelWriteBinding b;
        b.field = synnax::icd::base(
                      std::get<synnax::icd::BinaryPayload>(m.payload).fields[0]
        )
                      .key;
        b.channel = this->create_channel();
        synnax::can::WriteConfig cfg;
        cfg.device = this->dev.key;
        cfg.targets = {{
            .icd = ic.key,
            .message = {.message = m.key, .bindings = {b}},
            .period = period,
        }};
        return cfg;
    }
};
}

/// @brief it should open the socket of a read task with a filter for the identifier of
/// each message that the task reads.
TEST_F(CANConfigure, OpensReadSocketWithFilterOfEachMessage) {
    const auto ic = this->create_icd({
        synnax::icd::CANIdentifier{.id = 0x123},
        synnax::icd::CANIdentifier{
            .id = 0x18FF0000,
            .extended = true,
            .mask = 0xFFFF0000
        },
        synnax::icd::CANIdentifier{.id = 0x200},
    });
    std::vector<synnax::icd::ReadMessage> reads;
    for (std::size_t i = 0; i < 2; i++) {
        const auto &f = std::get<synnax::icd::BinaryPayload>(ic.messages[i].payload);
        reads.push_back({
            .message = ic.messages[i].key,
            .bindings = {
                {.field = synnax::icd::base(f.fields[0]).key,
                 .channel = this->create_channel()}
            },
        });
    }
    synnax::can::ReadConfig cfg;
    cfg.device = this->dev.key;
    cfg.entries = {{{.icd = ic.key, .messages = reads}}};
    const auto tsk = this->configure(READ_TASK_TYPE, cfg.to_json());
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    tsk->stop(false);
    const std::vector expected{
        filter(synnax::icd::CANIdentifier{.id = 0x123}),
        filter(
            synnax::icd::CANIdentifier{
                .id = 0x18FF0000,
                .extended = true,
                .mask = 0xFFFF0000,
            }
        ),
    };
    const auto filters = this->backend->filters();
    ASSERT_NE(std::ranges::find(filters, expected), filters.end());
}

/// @brief it should open the bus with the interface, bitrate, CAN FD, and listen-only
/// settings of the stored bus.
TEST_F(CANConfigure, OpensBusWithSettingsOfStoredBus) {
    this->set(
        synnax::can::bus::Bus{
            .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can1"},
            .bitrate = 250000,
            .fd = synnax::can::bus::FD{.data_bitrate = 4000000},
            .listen_only = true,
        }
    );
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x123}});
    const auto tsk = this->configure(
        READ_TASK_TYPE,
        this->read(ic, ic.messages[0]).to_json()
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    tsk->stop(false);
    const auto buses = this->backend->buses();
    ASSERT_FALSE(buses.empty());
    const auto &b = buses.back();
    ASSERT_EQ(b.name, this->dev.name);
    ASSERT_EQ(b.rack, this->dev.rack);
    ASSERT_EQ(
        std::get<synnax::can::bus::SocketcanAdapter>(b.adapter).interface,
        "can1"
    );
    ASSERT_EQ(b.bitrate, 250000);
    ASSERT_EQ(b.fd.value_or(synnax::can::bus::FD{}).data_bitrate, 4000000);
    ASSERT_TRUE(b.listen_only);
}

/// @brief it should refuse a write task whose message has no CAN identifier.
TEST_F(CANConfigure, RefusesWriteOfMessageWithNoCANIdentifier) {
    const auto ic = this->create_icd({std::nullopt});
    ASSERT_EQ(
        this->configure(WRITE_TASK_TYPE, this->write(ic, ic.messages[0]).to_json()),
        nullptr
    );
    ASSERT_EQ(
        this->failure(),
        "message m0 of ICD " + ic.name +
            " has no CAN identifier, so a CAN task cannot match or send its frames"
    );
}

/// @brief it should refuse a read task whose message has no CAN identifier, since its
/// filter would take every frame on the bus.
TEST_F(CANConfigure, RefusesReadOfMessageWithNoCANIdentifier) {
    const auto ic = this->create_icd({std::nullopt});
    ASSERT_EQ(
        this->configure(READ_TASK_TYPE, this->read(ic, ic.messages[0]).to_json()),
        nullptr
    );
    ASSERT_EQ(
        this->failure(),
        "message m0 of ICD " + ic.name +
            " has no CAN identifier, so a CAN task cannot match or send its frames"
    );
}

/// @brief it should open the socket of a read task of a J1939 message with the filters
/// of the message and of the J1939 transport protocol.
TEST_F(CANConfigure, OpensReadSocketWithFiltersOfJ1939) {
    const synnax::icd::CANIdentifier can{
        .id = 0x18FECA00,
        .extended = true,
        .transport = synnax::icd::J1939Transport{},
    };
    const auto ic = this->create_icd({can});
    const auto tsk = this->configure(
        READ_TASK_TYPE,
        this->read(ic, ic.messages[0]).to_json()
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    tsk->stop(false);
    const auto filters = this->backend->filters();
    ASSERT_NE(std::ranges::find(filters, port_filters({selector(can)})), filters.end());
}

/// @brief it should send the frame of a target with a period, with the identifier of
/// its message and the default of its field.
TEST_F(CANConfigure, SendsFrameOfTargetWithPeriod) {
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x321}}, 9);
    const auto tsk = this->configure(
        WRITE_TASK_TYPE,
        this->write(ic, ic.messages[0], 50 * x::telem::MILLISECOND).to_json()
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    ASSERT_EVENTUALLY_GE(this->backend->sent().size(), 2U);
    tsk->stop(false);
    ASSERT_EQ(this->backend->sent()[0], testutil::data_frame(0x321, {9}));
}

/// @brief it should set the status of the bus while a read or a write task holds it
/// open, and after the task stops.
TEST_F(CANConfigure, SetsStatusOfBus) {
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x123}}, 9);
    const auto &m = ic.messages[0];
    for (const auto &[type, cfg]: std::vector<std::pair<std::string, x::json::json>>{
             {READ_TASK_TYPE, this->read(ic, m).to_json()},
             {WRITE_TASK_TYPE, this->write(ic, m).to_json()},
         }) {
        this->ctx->clear();
        auto tsk = this->configure(type, cfg);
        ASSERT_NE(tsk, nullptr);
        synnax::task::Command start{.type = "start", .key = "start"};
        tsk->exec(start, this->cancel);
        const auto message = [this] {
            const auto all = this->ctx->device_snapshot();
            return all.empty() ? "" : all.back().message;
        };
        ASSERT_EVENTUALLY_EQ(message(), "Connected");
        const auto status = this->ctx->device_snapshot().back();
        ASSERT_EQ(status.owner, synnax::can::bus::resource_id(this->dev.key));
        ASSERT_EQ(status.details["bus"], this->dev.key.to_string());
        ASSERT_EQ(status.details["state"], synnax::can::bus::STATE_ERROR_ACTIVE);
        tsk->stop(false);
        tsk.reset();
        ASSERT_EVENTUALLY_EQ(message(), "Bus not connected");
    }
}

/// @brief it should refuse a write task on a listen-only bus, and name the bus.
TEST_F(CANConfigure, RefusesWriteOnListenOnlyBus) {
    this->set(
        synnax::can::bus::Bus{
            .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"},
            .listen_only = true,
        }
    );
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x123}});
    ASSERT_EQ(
        this->configure(WRITE_TASK_TYPE, this->write(ic, ic.messages[0]).to_json()),
        nullptr
    );
    ASSERT_EQ(
        this->failure(),
        "The CAN bus '" + this->dev.name +
            "' is listen-only, so it cannot send frames. Turn off listen-only on the "
            "bus."
    );
}

/// @brief it should send the requests of the enabled entries, and none of a disabled
/// one.
TEST_F(CANConfigure, SendsRequestsOfEnabledEntries) {
    const auto ic = this->create_icd({
        synnax::icd::CANIdentifier{.id = 0x7E8},
        synnax::icd::CANIdentifier{.id = 0x7E9},
    });
    auto cfg = this->read(ic, ic.messages[0]);
    cfg.entries.push_back(this->read(ic, ic.messages[1]).entries[0]);
    const auto engine = testutil::request(0x7E0, {1}, x::telem::Rate(100));
    cfg.entries[0].requests = {engine};
    cfg.entries[1].requests = {testutil::request(0x7E1, {2}, x::telem::Rate(100))};
    cfg.entries[1].disabled = true;
    const auto tsk = this->configure(READ_TASK_TYPE, cfg.to_json());
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    ASSERT_EVENTUALLY_GE(this->backend->sent().size(), 2U);
    tsk->stop(false);
    for (const auto &f: this->backend->sent())
        ASSERT_EQ(f, testutil::data_frame(0x7E0, {1}));
}

/// @brief it should refuse a read task with a request on a listen-only bus, and accept
/// one with none.
TEST_F(CANConfigure, RefusesRequestOnListenOnlyBus) {
    this->set(
        synnax::can::bus::Bus{
            .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"},
            .listen_only = true,
        }
    );
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x7E8}});
    auto cfg = this->read(ic, ic.messages[0]);
    ASSERT_NE(this->configure(READ_TASK_TYPE, cfg.to_json()), nullptr);
    cfg.entries[0].requests = {testutil::request(0x7E0, {1}, x::telem::Rate(1))};
    ASSERT_EQ(this->configure(READ_TASK_TYPE, cfg.to_json()), nullptr);
    ASSERT_EQ(
        this->failure(),
        "The CAN bus '" + this->dev.name +
            "' is listen-only, so it cannot send frames. Turn off listen-only on the "
            "bus."
    );
}

/// @brief it should refuse a read task with a CAN FD request on a bus with no CAN FD,
/// as when CAN FD is turned off on the bus after the task was saved.
TEST_F(CANConfigure, RefusesFDRequestOnBusWithNoFD) {
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 0x7E8}});
    auto cfg = this->read(ic, ic.messages[0]);
    auto request = testutil::request(0x7E0, {1}, x::telem::Rate(1));
    request.fd = true;
    cfg.entries[0].requests = {request};
    ASSERT_EQ(this->configure(READ_TASK_TYPE, cfg.to_json()), nullptr);
    ASSERT_EQ(
        this->failure(),
        "the request with CAN ID 0x7E0 is a CAN FD frame, but CAN bus " +
            this->dev.name + " has no CAN FD"
    );
}

/// @brief it should refuse a write task that sends a CAN FD message on a bus with no
/// CAN FD, as when CAN FD is turned off on the bus after the task was saved.
TEST_F(CANConfigure, RefusesWriteOfFDMessageOnBusWithNoFD) {
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 1, .fd = true}});
    ASSERT_EQ(
        this->configure(WRITE_TASK_TYPE, this->write(ic, ic.messages[0]).to_json()),
        nullptr
    );
    ASSERT_EQ(
        this->failure(),
        "message m0 of ICD " + ic.name + " is a CAN FD frame, but CAN bus " +
            this->dev.name + " has no CAN FD"
    );
}

/// @brief it should refuse a read task that reads a CAN FD message on a bus with no
/// CAN FD, as when CAN FD is turned off on the bus after the task was saved.
TEST_F(CANConfigure, RefusesReadOfFDMessageOnBusWithNoFD) {
    const auto ic = this->create_icd({synnax::icd::CANIdentifier{.id = 1, .fd = true}});
    ASSERT_EQ(
        this->configure(READ_TASK_TYPE, this->read(ic, ic.messages[0]).to_json()),
        nullptr
    );
    ASSERT_EQ(
        this->failure(),
        "message m0 of ICD " + ic.name + " is a CAN FD frame, but CAN bus " +
            this->dev.name + " has no CAN FD"
    );
}

/// @brief it should put one internal scan task on the rack, and no second one when the
/// Driver starts again.
TEST_F(CANConfigure, CreatesOneScanTask) {
    const auto host = ASSERT_NIL_P(this->client->racks.retrieve(this->rack));
    this->cancel.start();
    const auto first = this->factory
                           ->configure_initial_tasks(this->ctx, host, this->cancel);
    const auto second = this->factory
                            ->configure_initial_tasks(this->ctx, host, this->cancel);
    this->cancel.stop();
    ASSERT_EQ(first.size(), 1);
    EXPECT_NE(first.front().second, nullptr);
    EXPECT_TRUE(second.empty());
    const auto tasks = ASSERT_NIL_P(
        host.tasks.retrieve(synnax::task::Where{.type = SCAN_TASK_TYPE})
    );
    ASSERT_EQ(tasks.size(), 1);
    EXPECT_EQ(tasks.front().name, SCAN_TASK_NAME);
    EXPECT_TRUE(tasks.front().internal);
}
}
