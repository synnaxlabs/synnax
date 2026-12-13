// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cerrno>
#include <chrono>
#include <cstdint>
#include <cstring>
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
#include "driver/can/socketcan.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::can::socketcan {
namespace {
/// @brief VCAN is the virtual interface that the specs send and read frames on.
const std::string VCAN = "vcan0";
/// @brief TIMEOUT is the longest a spec waits for a frame.
const auto TIMEOUT = x::telem::SECOND;
/// @brief QUIET is how long a spec waits to show that no frame arrives.
const auto QUIET = 100 * x::telem::MILLISECOND;

/// @returns a classic CAN device on port.
synnax::can::bus::Bus props(const std::string &port = VCAN) {
    synnax::can::bus::Bus p;
    p.adapter = synnax::can::bus::SocketcanAdapter{.interface = port};
    return p;
}

/// @returns a CAN FD device on VCAN.
synnax::can::bus::Bus fd_props() {
    auto p = props();
    p.fd = synnax::can::bus::FD{};
    return p;
}

/// @returns a data frame of size bytes with id and data, in the layout of frame.h.
std::vector<std::uint8_t> frame(
    const std::uint32_t id,
    const std::vector<std::uint8_t> &data,
    const std::size_t size = CLASSIC_SIZE
) {
    std::vector<std::uint8_t> bytes(size, 0);
    std::memcpy(bytes.data(), &id, sizeof(id));
    bytes[LENGTH_OFFSET] = static_cast<std::uint8_t>(data.size());
    if (size == FD_SIZE) bytes[FLAGS_OFFSET] = FD_FLAG;
    std::ranges::copy(data, bytes.begin() + DATA_OFFSET);
    return bytes;
}

/// @returns the filter of the identifier id, extended when extended is true.
Filter filter_of(const std::uint32_t id, const bool extended = false) {
    synnax::icd::CANIdentifier can;
    can.id = id;
    can.extended = extended;
    return filter(can);
}

/// @returns the bytes of the next frame that t reads within TIMEOUT.
std::vector<std::uint8_t> next(transport::Transport &t) {
    const auto chunk = ASSERT_NIL_P(t.read(TIMEOUT));
    return {chunk.data.begin(), chunk.data.end()};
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

    /// @returns a socket on VCAN with the settings of p that reads the frames that
    /// match filters.
    std::unique_ptr<transport::Transport>
    open_on(const synnax::can::bus::Bus &p, const std::vector<Filter> &filters) {
        return ASSERT_NIL_P(open(p, filters));
    }
};

/// @brief it should report no link for a name that no interface has.
TEST(SocketCAN, LinkOfMissingInterfaceIsEmpty) {
    EXPECT_FALSE(ASSERT_NIL_P(link("nocan99")).has_value());
}

/// @brief it should name the interface when no interface has its name.
TEST(SocketCAN, OpenRefusesMissingInterfaceAsUnreachable) {
    ASSERT_OCCURRED_AS_P(open(props("nocan99"), {}), transport::UNREACHABLE_ERROR);
}

/// @brief it should refuse an interface that the kernel does not report as CAN.
TEST(SocketCAN, OpenRefusesInterfaceThatIsNotCAN) {
    const auto [t, err] = open(props("lo"), {});
    EXPECT_EQ(t, nullptr);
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

/// @brief it should read a frame that another socket on the interface sends.
TEST_F(VCANTest, ReadsFrameThatAnotherSocketSends) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(
        writer->write(frame(0x123, {0xAB, 0xCD}), transport::FrameKind::BINARY, TIMEOUT)
    );
    const auto bytes = next(*reader);
    ASSERT_EQ(bytes.size(), CLASSIC_SIZE);
    const auto f = ASSERT_NIL_P(parse(bytes));
    EXPECT_EQ(f.id, 0x123);
    EXPECT_FALSE(f.extended);
    EXPECT_EQ(
        std::vector(f.data.begin(), f.data.end()),
        std::vector<std::uint8_t>({0xAB, 0xCD})
    );
}

/// @brief it should let the kernel drop the frames that match no filter, including an
/// extended frame with the bits of the standard identifier.
TEST_F(VCANTest, KernelDropsFramesThatMatchNoFilter) {
    const auto reader = this->open_on(props(), {filter_of(0x123)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(frame(0x124, {1}), transport::FrameKind::BINARY, TIMEOUT));
    ASSERT_NIL(writer->write(
        frame(0x123 | EXTENDED_FLAG, {2}),
        transport::FrameKind::BINARY,
        TIMEOUT
    ));
    ASSERT_NIL(writer->write(frame(0x123, {3}), transport::FrameKind::BINARY, TIMEOUT));
    const auto bytes = next(*reader);
    const auto f = ASSERT_NIL_P(parse(bytes));
    EXPECT_EQ(f.id, 0x123);
    EXPECT_FALSE(f.extended);
    EXPECT_EQ(f.data[0], 3);
    EXPECT_TRUE(ASSERT_NIL_P(reader->read(QUIET)).data.empty());
}

/// @brief it should read no frames when it has no filters, as a write task does.
TEST_F(VCANTest, ReadsNoFramesWithNoFilters) {
    const auto silent = this->open_on(props(), {});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(frame(0x123, {1}), transport::FrameKind::BINARY, TIMEOUT));
    EXPECT_TRUE(ASSERT_NIL_P(silent->read(QUIET)).data.empty());
}

/// @brief it should stamp a frame with the time the kernel received it, not the time
/// the read returned.
TEST_F(VCANTest, StampsFrameWithKernelReceiveTime) {
    const auto reader = this->open_on(props(), {filter_of(0x7FF)});
    const auto writer = this->open_on(props(), {});
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(writer->write(frame(0x7FF, {1}), transport::FrameKind::BINARY, TIMEOUT));
    const auto sent = x::telem::Timestamp::now();
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    const auto chunk = ASSERT_NIL_P(reader->read(TIMEOUT));
    ASSERT_FALSE(chunk.data.empty());
    EXPECT_GE(chunk.time, before);
    EXPECT_LE(chunk.time, sent);
}

/// @brief it should read an extended frame through an extended filter.
TEST_F(VCANTest, ReadsExtendedFrame) {
    const auto reader = this->open_on(props(), {filter_of(0x18FEF100, true)});
    const auto writer = this->open_on(props(), {});
    ASSERT_NIL(writer->write(
        frame(0x18FEF100 | EXTENDED_FLAG, {9}),
        transport::FrameKind::BINARY,
        TIMEOUT
    ));
    const auto bytes = next(*reader);
    const auto f = ASSERT_NIL_P(parse(bytes));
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
    ASSERT_NIL(writer->write(
        frame(0x200, data, FD_SIZE),
        transport::FrameKind::BINARY,
        TIMEOUT
    ));
    const auto bytes = next(*reader);
    ASSERT_EQ(bytes.size(), FD_SIZE);
    const auto f = ASSERT_NIL_P(parse(bytes));
    EXPECT_EQ(f.id, 0x200);
    EXPECT_EQ(std::vector(f.data.begin(), f.data.end()), data);
}

/// @brief it should refuse a CAN FD device on an interface with the classic MTU.
TEST_F(VCANTest, RefusesFDDeviceOnClassicInterface) {
    if (this->vcan.mtu != CLASSIC_SIZE) GTEST_SKIP() << VCAN << " has the CAN FD MTU";
    ASSERT_OCCURRED_AS_P(open(fd_props(), {}), transport::CONFIG_ERROR);
}

/// @brief it should report a filter list that the kernel refuses as a config error.
TEST_F(VCANTest, ReportsFiltersThatTheKernelRefuses) {
    Calls calls;
    calls.setsockopt = [](int fd, int level, int name, const void *v, socklen_t n) {
        if (name != CAN_RAW_FILTER) return ::setsockopt(fd, level, name, v, n);
        errno = EINVAL;
        return -1;
    };
    const auto [t, err] = open(props(), {filter_of(0x123)}, calls);
    EXPECT_EQ(t, nullptr);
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
    const auto [t, err] = open(props(), {}, calls);
    EXPECT_EQ(t, nullptr);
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
    const auto [t, err] = open(props(), {}, calls);
    EXPECT_EQ(t, nullptr);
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
    const auto t = ASSERT_NIL_P(open(props(), {}, calls));
    const auto err = t->write(
        frame(0x123, {1}),
        transport::FrameKind::BINARY,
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
    const auto t = ASSERT_NIL_P(open(props(), {}, calls));
    const auto err = t->write(frame(0x123, {1}), transport::FrameKind::BINARY, TIMEOUT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(err.data(), VCAN + " went down");
}
}
