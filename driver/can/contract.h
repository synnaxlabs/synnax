// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/adapter.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/testutil.h"
#include "driver/transport/errors.h"

namespace driver::can::contract {
/// @brief TIMEOUT is the longest that a spec waits for a frame.
inline constexpr auto TIMEOUT = x::telem::SECOND;
/// @brief QUIET is how long a spec waits to show that no frame arrives.
inline constexpr auto QUIET = 100 * x::telem::MILLISECOND;

/// @returns the filter of the identifier id, extended when extended is true.
inline Filter filter_of(const std::uint32_t id, const bool extended = false) {
    synnax::icd::CANIdentifier can;
    can.id = id;
    can.extended = extended;
    return filter(can);
}

/// @returns the frames that port reads within timeout, up to count.
inline std::vector<Frame> read(
    Port &port,
    const std::size_t count = 1,
    const x::telem::TimeSpan timeout = TIMEOUT
) {
    const auto deadline = std::chrono::steady_clock::now() + timeout.chrono();
    std::vector<Frame> frames;
    Batch batch;
    while (frames.size() < count && std::chrono::steady_clock::now() < deadline) {
        EXPECT_NIL(port.read(batch, 10 * x::telem::MILLISECOND));
        frames.insert(frames.end(), batch.frames.begin(), batch.frames.end());
    }
    return frames;
}

/// @returns the first count frames that port reads within TIMEOUT, and any frame that
/// comes within QUIET after them.
inline std::vector<Frame> read_until_quiet(Port &port, const std::size_t count = 1) {
    auto frames = read(port, count);
    const auto extra = read(port, 1, QUIET);
    frames.insert(frames.end(), extra.begin(), extra.end());
    return frames;
}

/// @returns the payloads of frames, in order.
inline std::vector<std::vector<std::uint8_t>>
payloads(const std::vector<Frame> &frames) {
    std::vector<std::vector<std::uint8_t>> out;
    out.reserve(frames.size());
    for (const auto &f: frames)
        out.emplace_back(f.payload().begin(), f.payload().end());
    return out;
}

/// @brief the behavior that every Backend shares. Rig wraps one backend and provides:
/// - `can::Backend &backend()`.
/// - `std::optional<std::string> skip()`: why the host cannot run the specs, or
///   nothing.
/// - `synnax::can::bus::Bus bus()`: a classic bus on an interface of the host.
/// - `synnax::can::bus::Bus peer()`: the same bus, whose port is another node beside a
///   port of `bus()`. It has the interface of `bus()` when two ports can share one.
/// - `synnax::can::bus::Bus missing()`: a bus on an interface that the host does not
///   have.
/// - `synnax::can::bus::Bus foreign()`: a bus whose adapter another backend opens.
/// - `bool fd()`: true when the interface carries CAN FD frames.
template<typename Rig>
class Contract : public ::testing::Test {
protected:
    Rig rig;

    void SetUp() override {
        if (const auto why = this->rig.skip(); why.has_value()) GTEST_SKIP() << *why;
    }

    /// @returns a port on bus that reads the frames that match filters.
    std::unique_ptr<Port>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) {
        return ASSERT_NIL_P(this->rig.backend().open(bus, filters));
    }

    /// @returns a port on the bus of the rig that reads the frames that match filters.
    std::unique_ptr<Port> open(const std::vector<Filter> &filters) {
        return this->open(this->rig.bus(), filters);
    }

    /// @returns a port that is another node of the bus, and that reads no frames.
    std::unique_ptr<Port> open_peer() { return this->open(this->rig.peer(), {}); }
};

TYPED_TEST_SUITE_P(Contract);

/// @brief it should list the interface of the bus.
TYPED_TEST_P(Contract, ListsInterface) {
    const auto found = this->rig.backend().list().interfaces;
    const auto name = describe(this->rig.bus().adapter);
    EXPECT_TRUE(std::ranges::any_of(found, [&name](const Interface &i) {
        return describe(i.adapter) == name;
    }));
}

/// @brief it should say that an adapter is missing when the host does not have it.
TYPED_TEST_P(Contract, OpenReportsMissingAdapter) {
    ASSERT_OCCURRED_AS_P(
        this->rig.backend().open(this->rig.missing(), {}),
        MISSING_ERROR
    );
}

/// @brief it should refuse a bus whose adapter another backend opens.
TYPED_TEST_P(Contract, OpenRefusesAdapterOfAnotherBackend) {
    const auto bus = this->rig.foreign();
    const auto [port, err] = this->rig.backend().open(bus, {});
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_NE(
        err.data().find("but the bus uses " + describe(bus.adapter)),
        std::string::npos
    ) << err.data();
}

/// @brief it should verify a bus on an interface of the host, also while a port has it
/// open, and leave the port open.
TYPED_TEST_P(Contract, VerifiesBus) {
    const auto bus = this->rig.bus();
    ASSERT_NIL(this->rig.backend().verify(bus));
    const auto reader = this->open({filter_of(0x123)});
    ASSERT_NIL(this->rig.backend().verify(bus));
    const auto writer = this->open_peer();
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {1}), TIMEOUT));
    EXPECT_EQ(read(*reader).size(), 1U);
}

/// @brief it should refuse to verify a bus that it cannot open, with the error of the
/// open.
TYPED_TEST_P(Contract, VerifyGivesErrorOfOpen) {
    ASSERT_OCCURRED_AS(this->rig.backend().verify(this->rig.missing()), MISSING_ERROR);
    const auto bus = this->rig.foreign();
    const auto err = this->rig.backend().verify(bus);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), this->rig.backend().open(bus, {}).second.data());
}

/// @brief it should read the frames that another node sends, in order, each with the
/// host time at which it arrived.
TYPED_TEST_P(Contract, ReadsFramesOfAnotherNode) {
    const auto reader = this->open({filter_of(0x123)});
    const auto writer = this->open_peer();
    std::vector<std::vector<std::uint8_t>> sent;
    const auto before = x::telem::Timestamp::now();
    for (std::uint8_t i = 0; i < 5; i++) {
        sent.emplace_back(i, i);
        ASSERT_NIL(writer->write(testutil::data_frame(0x123, sent.back()), TIMEOUT));
    }
    const auto frames = read(*reader, sent.size());
    const auto after = x::telem::Timestamp::now();
    ASSERT_EQ(payloads(frames), sent);
    for (const auto &f: frames) {
        EXPECT_EQ(f.id, 0x123U);
        EXPECT_FALSE(f.extended);
        EXPECT_FALSE(f.fd);
        EXPECT_FALSE(f.bitrate_switched);
        EXPECT_FALSE(f.remote);
        EXPECT_GE(f.time, before);
        EXPECT_LE(f.time, after);
    }
}

/// @brief it should read each frame that it sends once, so a read task records the
/// frames of a write task that shares its port.
TYPED_TEST_P(Contract, ReadsFrameThatItSendsOnce) {
    const auto port = this->open({filter_of(0x123)});
    ASSERT_NIL(port->write(testutil::data_frame(0x124, {1}), TIMEOUT));
    ASSERT_NIL(port->write(testutil::data_frame(0x123, {2}), TIMEOUT));
    EXPECT_EQ(
        payloads(read_until_quiet(*port)),
        (std::vector<std::vector<std::uint8_t>>{{2}})
    );
}

/// @brief it should read only the frames that match one of its filters, whatever bits
/// their identifiers share, and tell 11-bit and 29-bit identifiers apart.
TYPED_TEST_P(Contract, ReadsOnlyFramesOfItsFilters) {
    const auto reader = this->open({
        filter_of(0x120),
        filter_of(0x12F),
        filter_of(0x18FEF100, true),
    });
    const auto writer = this->open_peer();
    const auto send = [&writer](const std::uint32_t id, const bool extended) {
        ASSERT_NIL(writer->write(testutil::data_frame(id, {1}, {}, extended), TIMEOUT));
    };
    for (const std::uint32_t id: {0x120, 0x121, 0x12E, 0x12F, 0x7FF})
        send(id, false);
    for (const std::uint32_t id: {0x120, 0x18FEF100, 0x18FEF101})
        send(id, true);
    std::vector<std::pair<std::uint32_t, bool>> got;
    for (const auto &f: read_until_quiet(*reader, 3))
        got.emplace_back(f.id, f.extended);
    EXPECT_EQ(
        got,
        (std::vector<std::pair<std::uint32_t, bool>>{
            {0x120, false},
            {0x12F, false},
            {0x18FEF100, true},
        })
    );
}

/// @brief it should leave out a remote frame with the identifier of a filter, because
/// it carries no data.
TYPED_TEST_P(Contract, LeavesOutRemoteFrames) {
    const auto reader = this->open({filter_of(0x123)});
    const auto writer = this->open_peer();
    auto remote = testutil::data_frame(0x123, {});
    remote.remote = true;
    ASSERT_NIL(writer->write(remote, TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {3}), TIMEOUT));
    EXPECT_EQ(
        payloads(read_until_quiet(*reader)),
        (std::vector<std::vector<std::uint8_t>>{{3}})
    );
}

/// @brief it should read no frames with no filters, as for a bus with only write tasks.
TYPED_TEST_P(Contract, ReadsNoFramesWithNoFilters) {
    const auto reader = this->open({});
    const auto writer = this->open_peer();
    const auto send = [&writer] {
        for (const std::uint32_t id: {0x0, 0x123, 0x7FF})
            ASSERT_NIL(writer->write(testutil::data_frame(id, {1}), TIMEOUT));
    };
    send();
    EXPECT_TRUE(read(*reader, 1, QUIET).empty());
    ASSERT_NIL(reader->set_filters({}));
    send();
    EXPECT_TRUE(read(*reader, 1, QUIET).empty());
}

/// @brief it should read the frames of the filters that it sets on an open port.
TYPED_TEST_P(Contract, ReadsFramesOfFiltersSetOnOpenPort) {
    const auto reader = this->open({filter_of(0x123)});
    const auto writer = this->open_peer();
    ASSERT_NIL(reader->set_filters({filter_of(0x124)}));
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {1}), TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x124, {2}), TIMEOUT));
    EXPECT_EQ(
        payloads(read_until_quiet(*reader)),
        (std::vector<std::vector<std::uint8_t>>{{2}})
    );
}

/// @brief it should carry the longest CAN FD payload, with and without the data
/// bitrate.
TYPED_TEST_P(Contract, CarriesFDFrames) {
    if (!this->rig.fd()) GTEST_SKIP() << "the interface carries no CAN FD frames";
    const auto fd = [](synnax::can::bus::Bus bus) {
        bus.fd = synnax::can::bus::FD{};
        return bus;
    };
    const auto reader = this->open(fd(this->rig.bus()), {filter_of(0x200)});
    const auto writer = this->open(fd(this->rig.peer()), {});
    auto sent = testutil::data_frame(0x200, testutil::bytes(MAX_FD_LENGTH));
    sent.fd = true;
    ASSERT_NIL(writer->write(sent, TIMEOUT));
    sent.bitrate_switched = true;
    ASSERT_NIL(writer->write(sent, TIMEOUT));
    const auto frames = read(*reader, 2);
    ASSERT_EQ(frames.size(), 2U);
    for (const auto &f: frames) {
        EXPECT_TRUE(f.fd);
        EXPECT_EQ(f.data, sent.data);
        EXPECT_EQ(f.length, MAX_FD_LENGTH);
    }
    EXPECT_FALSE(frames[0].bitrate_switched);
    EXPECT_TRUE(frames[1].bitrate_switched);
}

/// @brief it should wait for its timeout on a quiet bus, then report a healthy
/// controller and no frames.
TYPED_TEST_P(Contract, WaitsForTimeoutOnQuietBus) {
    const auto port = this->open({filter_of(0x123)});
    Batch batch;
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(port->read(batch, QUIET));
    // The timers of an operating system can fire a little early.
    EXPECT_GE(std::chrono::steady_clock::now() - start, QUIET.chrono() * 8 / 10);
    EXPECT_TRUE(batch.frames.empty());
    EXPECT_EQ(batch.dropped, 0U);
    EXPECT_EQ(batch.overruns, 0U);
    EXPECT_EQ(batch.error_frames, 0U);
    EXPECT_EQ(batch.health.state, ErrorState::ACTIVE);
}

/// @brief it should open an interface again after its port closes.
TYPED_TEST_P(Contract, OpensAgainAfterClose) {
    const auto reader = this->open({filter_of(0x123)});
    this->open_peer()->close();
    const auto writer = this->open_peer();
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {1}), TIMEOUT));
    EXPECT_EQ(read(*reader).size(), 1U);
}

REGISTER_TYPED_TEST_SUITE_P(
    Contract,
    ListsInterface,
    OpenReportsMissingAdapter,
    OpenRefusesAdapterOfAnotherBackend,
    VerifiesBus,
    VerifyGivesErrorOfOpen,
    ReadsFramesOfAnotherNode,
    ReadsFrameThatItSendsOnce,
    ReadsOnlyFramesOfItsFilters,
    LeavesOutRemoteFrames,
    ReadsNoFramesWithNoFilters,
    ReadsFramesOfFiltersSetOnOpenPort,
    CarriesFDFrames,
    WaitsForTimeoutOnQuietBus,
    OpensAgainAfterClose
);
}
