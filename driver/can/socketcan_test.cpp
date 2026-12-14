// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <chrono>
#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"
#include <linux/can/raw.h>
#include <sys/socket.h>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/frame.h"
#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/can/socketcan.h"
#include "driver/can/testutil.h"
#include "driver/transport/errors.h"

namespace driver::can::socketcan {
namespace {
/// @brief VCAN is the virtual interface that the specs send and read frames on.
const std::string VCAN = "vcan0";
/// @brief TIMEOUT is the longest a spec waits for a frame.
const auto TIMEOUT = x::telem::SECOND;
/// @brief QUIET is how long a spec waits to show that no frame arrives.
const auto QUIET = 100 * x::telem::MILLISECOND;

/// @returns a classic CAN bus on port.
synnax::can::bus::Bus props(const std::string &port = VCAN) {
    synnax::can::bus::Bus p;
    p.adapter = synnax::can::bus::SocketcanAdapter{.interface = port};
    return p;
}

/// @returns a CAN FD bus on VCAN.
synnax::can::bus::Bus fd_props() {
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    return p;
}

/// @returns the filter of the identifier id, extended when extended is true.
Filter filter_of(const std::uint32_t id, const bool extended = false) {
    synnax::icd::CANIdentifier can;
    can.id = id;
    can.extended = extended;
    return filter(can);
}

/// @returns the frames that port reads within timeout, after the first read that
/// gives frames.
std::vector<Frame> read(Port &port, const x::telem::TimeSpan timeout = TIMEOUT) {
    const auto deadline = std::chrono::steady_clock::now() + timeout.chrono();
    Batch batch;
    while (std::chrono::steady_clock::now() < deadline) {
        EXPECT_NIL(port.read(batch, timeout));
        if (!batch.frames.empty()) return batch.frames;
    }
    return {};
}

/// @returns the next frame that port reads within TIMEOUT.
Frame next(Port &port) {
    const auto frames = read(port);
    EXPECT_FALSE(frames.empty());
    if (frames.empty()) return {};
    return frames[0];
}
}

/// @brief VCANTest skips its specs when the host has no VCAN that is up. Bring one up
/// with: ip link add dev vcan0 type vcan && ip link set vcan0 mtu 72 up
class VCANTest : public ::testing::Test {
protected:
    Link vcan;

    void SetUp() override {
        const auto l = ASSERT_NIL_P(link(VCAN));
        if (!l.has_value() || !l->up)
            GTEST_SKIP() << VCAN << " is missing or down on this host";
        this->vcan = *l;
    }

    /// @returns a port on VCAN with the settings of p that reads the frames that match
    /// filters.
    std::unique_ptr<Port>
    open_on(const synnax::can::bus::Bus &p, const std::vector<Filter> &filters) {
        auto port = ASSERT_NIL_P(Backend().open(p));
        EXPECT_NIL(port->set_filters(filters));
        return port;
    }
};

/// @brief it should report no link for a name that no interface has.
TEST(SocketCAN, LinkOfMissingInterfaceIsEmpty) {
    EXPECT_FALSE(ASSERT_NIL_P(link("nocan99")).has_value());
}

/// @brief it should name the interface when no interface has its name.
TEST(SocketCAN, OpenRefusesMissingInterfaceAsUnreachable) {
    ASSERT_OCCURRED_AS_P(
        Backend().open(props("nocan99")),
        transport::UNREACHABLE_ERROR
    );
}

/// @brief it should refuse an interface that the kernel does not report as CAN.
TEST(SocketCAN, OpenRefusesInterfaceThatIsNotCAN) {
    const auto [port, err] = Backend().open(props("lo"));
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "lo is not a CAN interface.");
}

/// @brief it should read a virtual CAN interface as rtnetlink reports it, with no bit
/// timing.
TEST_F(VCANTest, LinkReadsVirtualInterface) {
    EXPECT_TRUE(this->vcan.can);
    EXPECT_EQ(this->vcan.kind, "vcan");
    EXPECT_TRUE(this->vcan.is_virtual());
    EXPECT_GT(this->vcan.index, 0);
    EXPECT_FALSE(this->vcan.bitrate.has_value());
    EXPECT_FALSE(this->vcan.listen_only);
    EXPECT_FALSE(this->vcan.bus_off);
    EXPECT_TRUE(this->vcan.mtu == CLASSIC_SIZE || this->vcan.mtu == FD_SIZE);
}

/// @brief it should read a frame that another port on the interface sends.
TEST_F(VCANTest, ReadsFrameThatAnotherPortSends) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {0xAB, 0xCD}), TIMEOUT));
    const auto f = next(*reader);
    EXPECT_EQ(f.id, 0x123);
    EXPECT_FALSE(f.extended);
    EXPECT_FALSE(f.fd);
    EXPECT_EQ(
        std::vector(f.payload().begin(), f.payload().end()),
        std::vector<std::uint8_t>({0xAB, 0xCD})
    );
}

/// @brief it should read the frames that it sends, so a read task records the frames
/// of a write task that shares its port.
TEST_F(VCANTest, ReadsFrameThatItSends) {
    const auto port = this->open_on(props(), {filter_of(0x123)});
    ASSERT_NIL(port->write(testutil::data_frame(0x124, {1}), TIMEOUT));
    ASSERT_NIL(port->write(testutil::data_frame(0x123, {2}), TIMEOUT));
    const auto f = next(*port);
    EXPECT_EQ(f.id, 0x123);
    EXPECT_EQ(f.data[0], 2);
    EXPECT_TRUE(read(*port, QUIET).empty());
}

/// @brief it should give all the frames that the socket holds in one read, in order.
TEST_F(VCANTest, ReadsHeldFramesInOneBatch) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto last = this->open_on(props(), {filter_of(0x124)});
    const auto writer = this->open_on(props(), {});
    for (std::uint8_t i = 0; i < 5; i++)
        ASSERT_NIL(writer->write(testutil::data_frame(0x123, {i}), TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x124, {0}), TIMEOUT));
    next(*last);
    Batch batch;
    ASSERT_NIL(reader->read(batch, TIMEOUT));
    ASSERT_EQ(batch.frames.size(), 5U);
    for (std::uint8_t i = 0; i < 5; i++)
        EXPECT_EQ(batch.frames[i].data[0], i);
    EXPECT_EQ(batch.dropped, 0U);
}

/// @brief it should let the kernel drop the frames that match no filter, including an
/// extended frame with the bits of the standard identifier.
TEST_F(VCANTest, KernelDropsFramesThatMatchNoFilter) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(testutil::data_frame(0x124, {1}), TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {2}, {}, true), TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {3}), TIMEOUT));
    const auto f = next(*reader);
    EXPECT_EQ(f.id, 0x123);
    EXPECT_FALSE(f.extended);
    EXPECT_EQ(f.data[0], 3);
    EXPECT_TRUE(read(*reader, QUIET).empty());
}

/// @brief it should read no frames before its filters are set, or with no filters,
/// as for a bus with only write tasks.
TEST_F(VCANTest, ReadsNoFramesWithNoFilters) {
    const auto unset = ASSERT_NIL_P(Backend().open(props()));
    const auto silent = this->open_on(props(), {});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {1}), TIMEOUT));
    EXPECT_TRUE(read(*unset, QUIET).empty());
    EXPECT_TRUE(read(*silent, QUIET).empty());
}

/// @brief it should read the frames of the filters that it sets on an open port.
TEST_F(VCANTest, ReadsFramesOfFiltersSetOnOpenPort) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(reader->set_filters({filter_of(0x124)}));
    ASSERT_NIL(writer->write(testutil::data_frame(0x123, {1}), TIMEOUT));
    ASSERT_NIL(writer->write(testutil::data_frame(0x124, {2}), TIMEOUT));
    const auto f = next(*reader);
    EXPECT_EQ(f.id, 0x124);
}

/// @brief it should read every frame when it has more filters than the kernel takes.
TEST_F(VCANTest, ReadsEveryFrameWithMoreFiltersThanKernelTakes) {
    std::vector<Filter> filters;
    for (std::uint32_t id = 0; id <= CAN_RAW_FILTER_MAX; id++)
        filters.push_back(filter_of(id));
    const auto reader = this->open_on(props(), filters);
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(testutil::data_frame(0x7FF, {1}), TIMEOUT));
    EXPECT_EQ(next(*reader).id, 0x7FF);
}

/// @brief it should stamp a frame with the time the kernel received it, not the time
/// the read returned.
TEST_F(VCANTest, StampsFrameWithKernelReceiveTime) {
    const auto reader = this->open_on(props(), {filter_of(0x7FF)});
    const auto writer = this->open_on(props(), {});
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(writer->write(testutil::data_frame(0x7FF, {1}), TIMEOUT));
    const auto sent = x::telem::Timestamp::now();
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    const auto f = next(*reader);
    EXPECT_GE(f.time, before);
    EXPECT_LE(f.time, sent);
}

/// @brief it should read an extended frame through an extended filter.
TEST_F(VCANTest, ReadsExtendedFrame) {
    const auto reader = this->open_on(props(), {filter_of(0x18FEF100, true)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(testutil::data_frame(0x18FEF100, {9}, {}, true), TIMEOUT));
    const auto f = next(*reader);
    EXPECT_EQ(f.id, 0x18FEF100);
    EXPECT_TRUE(f.extended);
}

/// @brief it should send and read a CAN FD frame on an interface with the CAN FD MTU.
TEST_F(VCANTest, ReadsFDFrame) {
    if (this->vcan.mtu != FD_SIZE)
        GTEST_SKIP() << VCAN << " does not have the CAN FD MTU of " << FD_SIZE;
    const auto reader = this->open_on(fd_props(), {filter_of(0x200)});
    const auto writer = this->open_on(fd_props(), {});
    std::vector<std::uint8_t> data(12);
    for (std::size_t i = 0; i < data.size(); i++)
        data[i] = static_cast<std::uint8_t>(i);
    auto sent = testutil::data_frame(0x200, data);
    sent.fd = true;
    ASSERT_NIL(writer->write(sent, TIMEOUT));
    const auto f = next(*reader);
    EXPECT_EQ(f.id, 0x200);
    EXPECT_TRUE(f.fd);
    EXPECT_EQ(std::vector(f.payload().begin(), f.payload().end()), data);
}

/// @brief it should refuse a CAN FD bus on an interface with the classic MTU.
TEST_F(VCANTest, RefusesFDBusOnClassicInterface) {
    if (this->vcan.mtu != CLASSIC_SIZE) GTEST_SKIP() << VCAN << " has the CAN FD MTU";
    ASSERT_OCCURRED_AS_P(Backend().open(fd_props()), transport::CONFIG_ERROR);
}

/// @brief it should report filters that the kernel refuses as a config error.
TEST_F(VCANTest, ReportsFiltersThatTheKernelRefuses) {
    Calls calls;
    calls.setsockopt = [](int fd, int level, int name, const void *v, socklen_t n) {
        if (name != CAN_RAW_FILTER) return ::setsockopt(fd, level, name, v, n);
        errno = EINVAL;
        return -1;
    };
    const auto [port, err] = Backend(calls).open(props());
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_NE(err.data().find(VCAN + ": failed to set the filters"), std::string::npos);
}

/// @brief it should report an error filter that the kernel refuses as a config error.
TEST_F(VCANTest, ReportsErrorFilterThatTheKernelRefuses) {
    Calls calls;
    calls.setsockopt = [](int fd, int level, int name, const void *v, socklen_t n) {
        if (name != CAN_RAW_ERR_FILTER) return ::setsockopt(fd, level, name, v, n);
        errno = EINVAL;
        return -1;
    };
    const auto [port, err] = Backend(calls).open(props());
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_NE(
        err.data().find(VCAN + ": failed to set the error filter"),
        std::string::npos
    );
}

/// @brief it should report a bind that fails for a reason other than a missing
/// interface as a critical error.
TEST_F(VCANTest, ReportsFailedBindAsCritical) {
    Calls calls;
    calls.bind = [](int, const sockaddr *, socklen_t) {
        errno = EADDRINUSE;
        return -1;
    };
    const auto [port, err] = Backend(calls).open(props());
    EXPECT_EQ(port, nullptr);
    ASSERT_OCCURRED_AS(err, transport::CRITICAL_ERROR);
    EXPECT_NE(err.data().find(VCAN + ": failed to bind"), std::string::npos);
}

/// @brief it should report a full send queue as unreachable once the timeout passes.
TEST_F(VCANTest, ReportsFullSendQueueAsUnreachable) {
    Calls calls;
    calls.write = [](int, const void *, size_t) -> ssize_t {
        errno = EAGAIN;
        return -1;
    };
    const auto port = ASSERT_NIL_P(Backend(calls).open(props()));
    const auto err = port->write(
        testutil::data_frame(0x123, {1}),
        x::telem::TimeSpan(0)
    );
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_NE(err.data().find(VCAN + " cannot queue more frames"), std::string::npos);
}

/// @brief it should report an interface that goes down during a write as
/// unreachable.
TEST_F(VCANTest, ReportsInterfaceThatGoesDownOnWrite) {
    Calls calls;
    calls.write = [](int, const void *, size_t) -> ssize_t {
        errno = ENETDOWN;
        return -1;
    };
    const auto port = ASSERT_NIL_P(Backend(calls).open(props()));
    const auto err = port->write(testutil::data_frame(0x123, {1}), TIMEOUT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), VCAN + " went down");
}
}
