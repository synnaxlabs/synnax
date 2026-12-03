// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <span>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/types.gen.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bus/device.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
class Idle final : public transport::Transport {
public:
    std::pair<transport::Chunk, x::errors::Error> read(x::telem::TimeSpan) override {
        return {{}, x::errors::NIL};
    }

    x::errors::Error write(std::span<const std::uint8_t>, x::telem::TimeSpan) override {
        return x::errors::NIL;
    }
};

template<typename Properties>
Devices<Properties> idle_devices() {
    return Devices<Properties>(
        [](
            const Properties &
        ) -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
            return {std::make_unique<Idle>(), x::errors::NIL};
        }
    );
}

/// @brief parses the stored properties of a device, as retrieve_device does.
template<typename Properties>
Device<Properties> device(const x::json::json &stored) {
    x::json::Parser parser(stored);
    auto props = Properties::parse(parser);
    EXPECT_NIL(parser.error());
    return {.key = "oven_key", .name = "oven", .props = std::move(props)};
}

/// @brief acquires a device with stored, then again with read and write channels added
/// to it, and expects both acquires to share one connection.
template<typename Properties>
void expect_shared_across_read(x::json::json stored) {
    auto devices = idle_devices<Properties>();
    const auto conn = ASSERT_NIL_P(devices.acquire(device<Properties>(stored)));
    stored["read"] = {
        {"entry#message", {{"index", 7}, {"channels", {{"/flow", 8}}}}},
    };
    stored["write"] = {{"target#field", 9}};
    const auto shared = ASSERT_NIL_P(devices.acquire(device<Properties>(stored)));
    ASSERT_EQ(shared, conn);
}

const x::json::json SERVER = {{"host", "localhost"}, {"port", 4000}};
}

/// @brief it should let two tasks share the connection of a TCP device after a deploy
/// changes the channels that the device stores.
TEST(DevicesTest, SharesTCPConnectionAcrossStoredChannels) {
    expect_shared_across_read<synnax::tcp::Properties>(SERVER);
}

/// @brief it should let two tasks share the socket of a UDP device after a deploy
/// changes the channels that the device stores.
TEST(DevicesTest, SharesUDPSocketAcrossStoredChannels) {
    expect_shared_across_read<synnax::udp::Properties>(
        {{"local_address", "127.0.0.1"}, {"local_port", 5032}}
    );
}

/// @brief it should refuse a second task that opens the device with other settings.
TEST(DevicesTest, RefusesOtherSettings) {
    auto devices = idle_devices<synnax::tcp::Properties>();
    const auto conn = ASSERT_NIL_P(
        devices.acquire(device<synnax::tcp::Properties>(SERVER))
    );
    auto moved = SERVER;
    moved["port"] = 4001;
    const auto [none, err] = devices.acquire(device<synnax::tcp::Properties>(moved));
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(err.data(), "another task has device oven_key open with other settings");
}
}
