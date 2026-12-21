// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cerrno>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <deque>
#include <filesystem>
#include <fstream>
#include <functional>
#include <future>
#include <limits>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"
#include <linux/can/raw.h>
#include <linux/errqueue.h>
#include <net/if.h>
#include <net/if_arp.h>
#include <sys/socket.h>
#include <unistd.h>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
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
TEST(SocketCAN, OpenRefusesMissingInterface) {
    ASSERT_OCCURRED_AS_P(Backend().open(props("nocan99")), MISSING_ERROR);
}

/// @brief it should return the error of the kernel when it restarts an interface that
/// the host does not have.
TEST(SocketCAN, RestartOfMissingInterfaceFails) {
    const int code = restart(std::numeric_limits<int>::max());
    EXPECT_TRUE(code == EPERM || code == ENODEV) << std::strerror(code);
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
    EXPECT_EQ(this->vcan.state, ErrorState::ACTIVE);
    EXPECT_FALSE(this->vcan.errors.has_value());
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

/// @brief it should join a J1939 broadcast and an NMEA 2000 fast packet that another
/// port sends, through the filters of the session.
TEST_F(VCANTest, SessionJoinsMessagesOfSeveralFrames) {
    Sessions sessions(Session::Config{.backend = std::make_shared<Backend>()});
    const auto session = ASSERT_NIL_P(sessions.acquire(props(), testutil::NO_REPORT));
    const auto writer = this->open_on(props(), {});
    synnax::icd::CANIdentifier faults{
        .id = 0x18FECA21,
        .extended = true,
        .transport = synnax::icd::J1939Transport{},
    };
    synnax::icd::CANIdentifier position{
        .id = 0x0DF80521,
        .extended = true,
        .transport = synnax::icd::FastPacketTransport{},
    };
    // The receive buffer of a socket holds about 222 frames, so a burst of the 256
    // frames of the largest J1939 message can overflow it.
    const auto data = testutil::bytes(MAX_FAST_PACKET_LENGTH);
    for (const auto &[can, frames]: {
             std::pair{faults, testutil::transfer(0x21, testutil::ALL, 0xFECA, data)},
             std::pair{position, testutil::fast_packet(0x0DF80521, 4, data)},
         }) {
        const auto sub = session->subscribe({selector(can)});
        const auto before = x::telem::Timestamp::now();
        for (const auto &f: frames)
            ASSERT_NIL(writer->write(f, TIMEOUT));
        const auto after = x::telem::Timestamp::now();
        std::vector<Message> got;
        const auto drops = ASSERT_NIL_P(sub->read(got, TIMEOUT, 1));
        EXPECT_EQ(drops.host, 0U);
        EXPECT_EQ(drops.transfers, 0U);
        ASSERT_EQ(got.size(), 1U);
        const auto &m = std::get<Joined>(got[0]);
        EXPECT_EQ(m.id & ~PRIORITY_MASK, can.id & ~PRIORITY_MASK);
        EXPECT_EQ(*m.data, data);
        EXPECT_GE(m.time, before);
        EXPECT_LE(m.time, after);
    }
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
    EXPECT_EQ(err.data(), VCAN + " went down.");
}

namespace {
/// @brief KernelTest opens the port of can0 on a fake kernel. The spec sets the state
/// of the interface, and writes messages to the other end of a local socket in place of
/// the bus.
class KernelTest : public ::testing::Test {
protected:
    /// @brief Control is what the kernel says about one message.
    struct Control {
        /// @brief times are the host time, an unused time, and the adapter time.
        std::array<timespec, 3> times{};
        std::uint32_t drops = 0;
    };

    std::mutex mu;
    Link link{
        .index = 3,
        .can = true,
        .kind = "can",
        .up = true,
        .mtu = CLASSIC_SIZE,
        .bitrate = 500000,
    };
    /// @brief links counts the reads of the interface.
    std::size_t links = 0;
    /// @brief on_link runs at the start of each read of the interface.
    std::function<void()> on_link = [] {};
    std::vector<int> restarts;
    int restart_code = 0;
    /// @brief pending is the error that the next read of the socket gives, as after the
    /// interface went down, or 0.
    int pending = 0;
    /// @brief write_code is the error of each write.
    int write_code = 0;
    std::chrono::steady_clock::time_point time;
    /// @brief controls holds the control of each next message. Empty gives none.
    std::deque<Control> controls;
    int bus = -1;

    void TearDown() override {
        if (this->bus >= 0) ::close(this->bus);
    }

    /// @returns the calls of the fake kernel.
    virtual Calls kernel() {
        Calls calls;
        calls.link = [this](const std::string &) {
            std::function<void()> hook;
            {
                const std::lock_guard lock(this->mu);
                this->links++;
                hook = this->on_link;
            }
            hook();
            const std::lock_guard lock(this->mu);
            return std::pair{std::optional(this->link), x::errors::NIL};
        };
        calls.restart = [this](const int index) {
            this->restarts.push_back(index);
            if (this->restart_code != EPERM) this->pending = ENETDOWN;
            return this->restart_code;
        };
        calls.now = [this] { return this->time; };
        calls.socket = [this](int, int, int) {
            std::array<int, 2> ends{};
            if (::socketpair(AF_UNIX, SOCK_DGRAM, 0, ends.data()) != 0) return -1;
            this->bus = ends[1];
            return ends[0];
        };
        calls.setsockopt = [](int, int, int, const void *, socklen_t) { return 0; };
        calls.getsockopt = [this](int, int, const int name, void *value, socklen_t *) {
            EXPECT_EQ(name, SO_ERROR);
            const int code = std::exchange(this->pending, 0);
            std::memcpy(value, &code, sizeof(code));
            return 0;
        };
        calls.bind = [](int, const sockaddr *, socklen_t) { return 0; };
        calls.write = [this](int, const void *, size_t) -> ssize_t {
            errno = this->write_code;
            return -1;
        };
        calls.recvmsg = [this](const int fd, msghdr *msg, const int flags) {
            if (this->pending != 0) {
                errno = std::exchange(this->pending, 0);
                return static_cast<ssize_t>(-1);
            }
            auto *const control = static_cast<char *>(msg->msg_control);
            const auto size = msg->msg_controllen;
            const auto n = ::recvmsg(fd, msg, flags);
            if (n < 0 || this->controls.empty()) return n;
            const auto &c = this->controls.front();
            msg->msg_control = control;
            msg->msg_controllen = size;
            auto *h = CMSG_FIRSTHDR(msg);
            h->cmsg_level = SOL_SOCKET;
            h->cmsg_type = SCM_TIMESTAMPING;
            h->cmsg_len = CMSG_LEN(sizeof(scm_timestamping));
            std::memcpy(CMSG_DATA(h), c.times.data(), sizeof(scm_timestamping));
            h = CMSG_NXTHDR(msg, h);
            h->cmsg_level = SOL_SOCKET;
            h->cmsg_type = SO_RXQ_OVFL;
            h->cmsg_len = CMSG_LEN(sizeof(c.drops));
            std::memcpy(CMSG_DATA(h), &c.drops, sizeof(c.drops));
            this->controls.pop_front();
            return n;
        };
        return calls;
    }

    /// @returns the port of can0.
    std::unique_ptr<Port> open() {
        return ASSERT_NIL_P(Backend(this->kernel()).open(props("can0")));
    }

    /// @brief puts a frame with id and data on the bus.
    void send(const std::uint32_t id, const std::vector<std::uint8_t> &data) const {
        const auto bytes = testutil::frame(id, data);
        ASSERT_EQ(
            ::send(this->bus, bytes.data(), bytes.size(), 0),
            static_cast<ssize_t>(bytes.size())
        );
    }

    /// @brief puts an error frame on the bus with the bits of classes, the controller
    /// event, and the error counters tx and rx.
    void send_error(
        const std::uint32_t classes,
        const std::uint8_t event = 0,
        const std::uint8_t tx = 0,
        const std::uint8_t rx = 0
    ) const {
        this->send(ERROR_FLAG | classes, {0, event, 0, 0, 0, 0, tx, rx});
    }

    /// @returns one read of port that waits for no message.
    static Batch read(Port &port) {
        Batch batch;
        EXPECT_NIL(port.read(batch, x::telem::TimeSpan(0)));
        return batch;
    }

    /// @returns the state that port gives after it polled the interface with frames and
    /// bus_errors more.
    ErrorState state_after(
        Port &port,
        const std::uint64_t frames,
        const std::uint32_t bus_errors
    ) {
        {
            const std::lock_guard lock(this->mu);
            this->link.frames += frames;
            this->link.bus_errors += bus_errors;
        }
        // The port starts a second poll only after it took the first.
        for (int i = 0; i < 2; i++) {
            const auto reads = this->link_reads();
            this->time += std::chrono::seconds(1);
            EXPECT_EVENTUALLY_TRUE((this->read(port), this->link_reads() > reads));
        }
        return this->read(port).health.state;
    }

    /// @returns the count of the reads of the interface.
    std::size_t link_reads() {
        const std::lock_guard lock(this->mu);
        return this->links;
    }
};
}

/// @brief it should open an interface that is bus-off, and report the state and the
/// error counters that the kernel gives for it.
TEST_F(KernelTest, OpensBusOffInterface) {
    this->link.state = ErrorState::BUS_OFF;
    this->link.errors = ErrorCounters{.tx = 256, .rx = 4};
    const auto port = this->open();
    const auto batch = this->read(*port);
    EXPECT_EQ(
        batch.health,
        (Health{
            .state = ErrorState::BUS_OFF,
            .errors = ErrorCounters{.tx = 256, .rx = 4},
        })
    );
    EXPECT_EQ(batch.error_frames, 0U);
}

/// @brief it should report the state, the counters, the bus errors, and the overruns of
/// error frames, and give none of them as a frame of the bus.
TEST_F(KernelTest, ReportsErrorFrames) {
    this->link.errors = ErrorCounters{};
    const auto port = this->open();
    this->send_error(CONTROLLER_CLASS | COUNTERS_CLASS, 0x20, 136, 2);
    this->send_error(PROTOCOL_CLASS | BUS_ERROR_CLASS);
    this->send_error(ACK_CLASS);
    this->send_error(CONTROLLER_CLASS, 0x01);
    this->send(0x123, {7});
    auto batch = this->read(*port);
    ASSERT_EQ(batch.frames.size(), 1U);
    EXPECT_EQ(batch.frames[0].id, 0x123U);
    EXPECT_EQ(
        batch.health,
        (Health{
            .state = ErrorState::PASSIVE,
            .errors = ErrorCounters{.tx = 136, .rx = 2},
        })
    );
    EXPECT_EQ(batch.error_frames, 2U);
    EXPECT_EQ(batch.overruns, 1U);
    this->send_error(BUS_OFF_CLASS);
    batch = this->read(*port);
    EXPECT_EQ(batch.health.state, ErrorState::BUS_OFF);
    EXPECT_EQ(batch.error_frames, 0U);
    EXPECT_EQ(batch.overruns, 0U);
    this->send_error(RESTARTED_CLASS);
    EXPECT_EQ(this->read(*port).health.state, ErrorState::ACTIVE);
}

/// @brief it should give no counters for an adapter that reports none, also when the
/// kernel driver puts zeros in its error frames.
TEST_F(KernelTest, GivesNoCountersWhenAdapterReportsNone) {
    const auto port = this->open();
    this->send_error(CONTROLLER_CLASS | COUNTERS_CLASS, 0x30, 0, 0);
    EXPECT_EQ(this->read(*port).health, (Health{.state = ErrorState::PASSIVE}));
}

/// @brief it should give a frame the time of the kernel and the time of the adapter,
/// and no adapter time when the kernel gives none.
TEST_F(KernelTest, GivesHostAndAdapterTimes) {
    const auto port = this->open();
    this->controls = {
        {.times =
             {timespec{.tv_sec = 100, .tv_nsec = 5}, {}, {.tv_sec = 2, .tv_nsec = 7}}},
        {.times = {timespec{.tv_sec = 101, .tv_nsec = 0}}},
    };
    this->send(0x123, {1});
    this->send(0x123, {2});
    const auto frames = this->read(*port).frames;
    ASSERT_EQ(frames.size(), 2U);
    EXPECT_EQ(frames[0].time, x::telem::Timestamp(100 * x::telem::SECOND + 5));
    EXPECT_EQ(frames[0].adapter_time, x::telem::Timestamp(2 * x::telem::SECOND + 7));
    EXPECT_EQ(frames[1].time, x::telem::Timestamp(101 * x::telem::SECOND));
    EXPECT_FALSE(frames[1].adapter_time.has_value());
}

/// @brief it should count the messages that the kernel dropped once, also when an error
/// frame brings the count, and apart from overruns.
TEST_F(KernelTest, CountsDropsOnce) {
    const auto port = this->open();
    this->controls = {{.drops = 3}, {.drops = 8}, {.drops = 8}};
    this->send(0x123, {1});
    EXPECT_EQ(this->read(*port).dropped, 3U);
    this->send_error(CONTROLLER_CLASS, 0x01);
    const auto batch = this->read(*port);
    EXPECT_EQ(batch.dropped, 5U);
    EXPECT_EQ(batch.overruns, 1U);
    this->send(0x123, {2});
    EXPECT_EQ(this->read(*port).dropped, 0U);
}

/// @brief it should take the state, the counters, and the bus errors that the kernel
/// gives for the interface, once a second.
TEST_F(KernelTest, PollsInterfaceOncePerSecond) {
    this->link.bus_errors = 40;
    const auto port = this->open();
    {
        const std::lock_guard lock(this->mu);
        this->link.state = ErrorState::WARNING;
        this->link.errors = ErrorCounters{.tx = 100, .rx = 0};
        this->link.bus_errors = 52;
    }
    this->time += std::chrono::milliseconds(999);
    EXPECT_EQ(this->read(*port).health, Health{});
    EXPECT_EQ(this->link_reads(), 1U);
    this->time += std::chrono::milliseconds(1);
    std::size_t errors = 0;
    const auto next = [&] {
        const auto batch = this->read(*port);
        errors += batch.error_frames;
        return batch.health;
    };
    ASSERT_EVENTUALLY_TRUE(next().state == ErrorState::WARNING);
    EXPECT_EQ(next().errors, (ErrorCounters{.tx = 100, .rx = 0}));
    EXPECT_EQ(errors, 12U);
    this->read(*port);
    EXPECT_EQ(this->link_reads(), 2U);
}

/// @brief it should take a controller as error active after 256 frames with no new bus
/// error, also when the kernel still gives the state of the last error.
TEST_F(KernelTest, RecoversWhenKernelKeepsState) {
    this->link.state = ErrorState::PASSIVE;
    this->link.bus_errors = 16;
    this->link.frames = 1000;
    const auto port = this->open();
    EXPECT_EQ(this->state_after(*port, 255, 0), ErrorState::PASSIVE);
    EXPECT_EQ(this->state_after(*port, 255, 1), ErrorState::PASSIVE);
    EXPECT_EQ(this->state_after(*port, 255, 0), ErrorState::PASSIVE);
    EXPECT_EQ(this->state_after(*port, 1, 0), ErrorState::ACTIVE);
    EXPECT_EQ(this->state_after(*port, 1, 1), ErrorState::PASSIVE);
}

/// @brief it should keep the state that the kernel gives when the controller is
/// bus-off, and when the kernel driver counts no bus errors or gives the error
/// counters, because it then keeps the state itself.
TEST_F(KernelTest, KeepsStateWithNoSignOfRecovery) {
    struct Case {
        ErrorState state = ErrorState::ACTIVE;
        std::uint32_t bus_errors = 0;
        std::optional<ErrorCounters> errors;
    };
    for (const auto &c: {
             Case{ErrorState::BUS_OFF, 16, std::nullopt},
             Case{ErrorState::PASSIVE, 0, std::nullopt},
             Case{ErrorState::PASSIVE, 16, ErrorCounters{.tx = 140, .rx = 0}},
         }) {
        this->link.state = c.state;
        this->link.bus_errors = c.bus_errors;
        this->link.errors = c.errors;
        const auto port = this->open();
        EXPECT_EQ(this->state_after(*port, 5000, 0), c.state);
        ::close(std::exchange(this->bus, -1));
    }
}

/// @brief it should count an error once when an error frame and the kernel both give
/// it.
TEST_F(KernelTest, CountsErrorOnce) {
    const auto port = this->open();
    this->send_error(BUS_ERROR_CLASS);
    this->send_error(BUS_ERROR_CLASS);
    EXPECT_EQ(this->read(*port).error_frames, 2U);
    {
        const std::lock_guard lock(this->mu);
        this->link.bus_errors = 3;
        this->link.errors = ErrorCounters{.tx = 24, .rx = 0};
    }
    this->time += std::chrono::seconds(1);
    std::size_t errors = 0;
    const auto next = [&] {
        const auto batch = this->read(*port);
        errors += batch.error_frames;
        return batch.health;
    };
    ASSERT_EVENTUALLY_TRUE(next().errors == (ErrorCounters{.tx = 24, .rx = 0}));
    EXPECT_EQ(errors, 1U);
}

/// @brief it should not wait for a read of the interface that hangs, and drop the state
/// that it gives when an error frame changed the state since.
TEST_F(KernelTest, DropsStateOlderThanErrorFrame) {
    const auto port = this->open();
    std::promise<void> release;
    {
        const std::lock_guard lock(this->mu);
        this->on_link = [held = release.get_future().share()] { held.wait(); };
    }
    this->time += std::chrono::seconds(1);
    this->read(*port);
    ASSERT_EVENTUALLY_EQ(this->link_reads(), 2U);
    this->send_error(BUS_OFF_CLASS);
    EXPECT_EQ(this->read(*port).health.state, ErrorState::BUS_OFF);
    {
        const std::lock_guard lock(this->mu);
        this->on_link = [] {};
        this->link.errors = ErrorCounters{.tx = 9, .rx = 0};
    }
    release.set_value();
    ASSERT_EVENTUALLY_TRUE(
        this->read(*port).health.errors == (ErrorCounters{.tx = 9, .rx = 0})
    );
    EXPECT_EQ(this->read(*port).health.state, ErrorState::BUS_OFF);
}

/// @brief it should restart the interface and keep reading its frames, and report no
/// errors until the kernel does, because some kernel drivers do not say that a
/// controller restarted.
TEST_F(KernelTest, RestartsInterface) {
    this->link.state = ErrorState::BUS_OFF;
    this->link.errors = ErrorCounters{.tx = 248, .rx = 0};
    const auto port = this->open();
    ASSERT_NIL(port->restart());
    EXPECT_EQ(this->restarts, std::vector{3});
    this->send(0x123, {1});
    const auto batch = this->read(*port);
    EXPECT_EQ(batch.frames.size(), 1U);
    EXPECT_EQ(batch.health, Health{});
    this->time += std::chrono::seconds(1);
    ASSERT_EVENTUALLY_TRUE(this->read(*port).health.state == ErrorState::BUS_OFF);
}

/// @brief it should give the command that restarts the interface when the Driver has no
/// privilege.
TEST_F(KernelTest, GivesCommandWithNoPrivilege) {
    this->link.state = ErrorState::BUS_OFF;
    const auto port = this->open();
    this->restart_code = EPERM;
    const auto err = port->restart();
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), restart_refused(props("can0")).data());
}

/// @brief it should stay bus-off with the error of the kernel when a restart leaves the
/// interface down, and bring it up at the next restart.
TEST_F(KernelTest, BringsInterfaceUpAfterFailedRestart) {
    this->link.state = ErrorState::BUS_OFF;
    const auto port = this->open();
    this->restart_code = ETIMEDOUT;
    const auto err = port->restart();
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_TRUE(err.data().starts_with("can0: failed to restart: ")) << err;
    this->link.up = false;
    this->link.state = ErrorState::ACTIVE;
    EXPECT_EQ(this->state_after(*port, 0, 0), ErrorState::BUS_OFF);
    this->restart_code = 0;
    ASSERT_NIL(port->restart());
    EXPECT_EQ(this->restarts.size(), 2U);
    EXPECT_EQ(this->read(*port).health, Health{});
}

/// @brief it should not restart an interface that is not bus-off now, because another
/// program restarted it, or took it down.
TEST_F(KernelTest, RestartsOnlyBusOffInterface) {
    this->link.state = ErrorState::BUS_OFF;
    const auto port = this->open();
    this->link.up = false;
    ASSERT_NIL(port->restart());
    this->link.up = true;
    this->link.state = ErrorState::ACTIVE;
    ASSERT_NIL(port->restart());
    EXPECT_TRUE(this->restarts.empty());
    EXPECT_EQ(this->read(*port).health.state, ErrorState::ACTIVE);
}

/// @brief it should give MISSING_ERROR when the adapter is removed before a restart.
TEST_F(KernelTest, GivesMissingAdapterOnRestart) {
    this->link.state = ErrorState::BUS_OFF;
    const auto port = this->open();
    this->restart_code = ENODEV;
    ASSERT_OCCURRED_AS(port->restart(), MISSING_ERROR);
}

/// @brief it should fail the next read once after a write took the error of an
/// interface that is down or missing, because the kernel gives it once.
TEST_F(KernelTest, FailsReadAfterWriteTookError) {
    const auto port = this->open();
    for (const auto &[code, type]: {
             std::pair{ENETDOWN, transport::UNREACHABLE_ERROR},
             std::pair{ENODEV, MISSING_ERROR},
         }) {
        this->write_code = code;
        const auto frame = testutil::data_frame(0x123, {1});
        ASSERT_OCCURRED_AS(port->write(frame, TIMEOUT), type);
        Batch batch;
        ASSERT_OCCURRED_AS(port->read(batch, x::telem::TimeSpan(0)), type);
        ASSERT_NIL(port->read(batch, x::telem::TimeSpan(0)));
    }
}

/// @brief it should leave the restart to the kernel when the interface restarts itself.
TEST_F(KernelTest, LeavesRestartToKernel) {
    this->link.restarts = true;
    const auto port = this->open();
    ASSERT_NIL(port->restart());
    EXPECT_TRUE(this->restarts.empty());
}

namespace {
/// @brief SetupTest opens can0 with one backend on a fake kernel that takes settings.
/// Nobody set up can0 since it appeared.
class SetupTest : public KernelTest {
protected:
    /// @brief changes holds each change to the interface that the kernel got, in order.
    std::vector<std::string> changes;
    /// @brief configure_code and start_code are the errors of the kernel for each
    /// message that sets up the interface or brings it up.
    int configure_code = 0;
    int start_code = 0;
    /// @brief on_configure runs before the kernel gives the interface its settings.
    std::function<void()> on_configure = [] {};
    /// @brief on_start runs after the kernel brings the interface up.
    std::function<void()> on_start = [] {};
    std::uint32_t max_bitrate = 1000000;
    bool supports_fd = true;
    bool supports_listen_only = true;
    /// @brief modes_first is true for a kernel that checks the modes before it sets the
    /// bitrate.
    bool modes_first = false;
    /// @brief drops_mode_error is true for a kernel that does not give the error of a
    /// mode that the adapter does not support.
    bool drops_mode_error = false;
    std::unique_ptr<Backend> backend;

    void SetUp() override {
        this->replug(3);
        this->backend = std::make_unique<Backend>(this->kernel());
    }

    /// @brief replaces the interface with one that nobody set up, with another index.
    void replug(const int index) {
        this->link = {.index = index, .can = true, .kind = "can", .mtu = CLASSIC_SIZE};
    }

    /// @returns the errno of the kernel for the modes of bus.
    int set_modes(const synnax::can::bus::Bus &bus) {
        if ((bus.fd.has_value() && !this->supports_fd) ||
            (bus.listen_only && !this->supports_listen_only))
            return this->drops_mode_error ? 0 : EOPNOTSUPP;
        this->link.mtu = bus.fd.has_value() ? FD_SIZE : CLASSIC_SIZE;
        this->link.listen_only = bus.listen_only;
        if (!bus.fd.has_value()) this->link.data_bitrate = std::nullopt;
        return 0;
    }

    /// @returns the errno of the kernel for the bitrate of bus.
    int set_bitrate(const synnax::can::bus::Bus &bus) {
        if (bus.bitrate > this->max_bitrate) return EINVAL;
        this->link.bitrate = bus.bitrate;
        return 0;
    }

    Calls kernel() override {
        auto calls = KernelTest::kernel();
        calls.configure =
            [this](const int index, const bool up, const synnax::can::bus::Bus &bus) {
                this->on_configure();
                if (this->configure_code != 0) return this->configure_code;
                if (this->link.index != index) return ENODEV;
                if (up) {
                    this->changes.emplace_back("down");
                    this->link.up = false;
                }
                if (this->link.up) return EBUSY;
                this->changes.emplace_back("configure");
                int code = this->modes_first ? this->set_modes(bus)
                                             : this->set_bitrate(bus);
                if (code != 0) return code;
                code = this->modes_first ? this->set_bitrate(bus)
                                         : this->set_modes(bus);
                if (code != 0 || !bus.fd.has_value()) return code;
                if (!this->supports_fd) return EOPNOTSUPP;
                this->link.data_bitrate = bus.fd->data_bitrate;
                return 0;
            };
        calls.start = [this](const int index) {
            if (this->start_code != 0) return this->start_code;
            EXPECT_EQ(index, this->link.index);
            this->changes.emplace_back(
                this->link.listen_only ? "up, listen-only" : "up"
            );
            this->link.up = true;
            this->on_start();
            return 0;
        };
        return calls;
    }

    /// @returns the error of an open of can0 with the settings of bus.
    [[nodiscard]] x::errors::Error open_bus(const synnax::can::bus::Bus &bus) const {
        const auto [port, err] = this->backend->open(bus);
        EXPECT_EQ(port == nullptr, static_cast<bool>(err));
        return err;
    }

    /// @brief expects an open with the settings of bus to fail with the message that
    /// check gives for the interface, and to change nothing.
    void assert_left_alone(const synnax::can::bus::Bus &bus) {
        const auto before = this->changes;
        const auto expected = check(this->link, bus);
        const auto err = this->open_bus(bus);
        ASSERT_OCCURRED_AS(err, expected);
        EXPECT_EQ(err.data(), expected.data());
        EXPECT_EQ(this->changes, before);
    }
};

/// @returns a bus on can0 at bitrate.
synnax::can::bus::Bus bus_at(const std::uint32_t bitrate) {
    auto p = props("can0");
    p.bitrate = bitrate;
    return p;
}
}

/// @brief it should give an interface that nobody set up the settings of the bus, and
/// bring it up once.
TEST_F(SetupTest, SetsUpUntouchedInterface) {
    ASSERT_NIL(this->open_bus(bus_at(250000)));
    EXPECT_TRUE(this->link.up);
    EXPECT_EQ(this->link.bitrate, 250000U);
    ASSERT_NIL(this->open_bus(bus_at(250000)));
    EXPECT_EQ(this->changes, (std::vector<std::string>{"configure", "up"}));
}

/// @brief it should set up an interface with CAN FD and listen-only mode, and bring it
/// up only when it has both.
TEST_F(SetupTest, SetsUpModes) {
    auto p = bus_at(500000);
    p.fd = synnax::can::bus::FD{.data_bitrate = 4000000};
    p.listen_only = true;
    ASSERT_NIL(this->open_bus(p));
    EXPECT_EQ(this->link.mtu, FD_SIZE);
    EXPECT_EQ(this->link.data_bitrate, 4000000U);
    EXPECT_EQ(
        this->changes,
        (std::vector<std::string>{"configure", "up, listen-only"})
    );
}

/// @brief it should set up an interface again that it set up itself when the bus
/// changes, and take it down first.
TEST_F(SetupTest, AppliesChangedBus) {
    ASSERT_NIL(this->open_bus(bus_at(250000)));
    this->changes.clear();
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    EXPECT_EQ(this->link.bitrate, 500000U);
    EXPECT_EQ(this->changes, (std::vector<std::string>{"down", "configure", "up"}));
}

/// @brief it should also apply a change that check accepts on the old settings: CAN FD
/// that is now off, and a bitrate close to the old one.
TEST_F(SetupTest, AppliesChangeThatCheckAccepts) {
    auto p = bus_at(500000);
    p.fd = synnax::can::bus::FD{.data_bitrate = 2000000};
    ASSERT_NIL(this->open_bus(p));
    for (const std::uint32_t bitrate: {500000, 510000}) {
        const auto bus = bus_at(bitrate);
        ASSERT_NIL(check(this->link, bus));
        this->changes.clear();
        ASSERT_NIL(this->open_bus(bus));
        ASSERT_NIL(this->open_bus(bus));
        EXPECT_EQ(this->changes, (std::vector<std::string>{"down", "configure", "up"}));
        EXPECT_EQ(this->link.mtu, CLASSIC_SIZE);
        EXPECT_EQ(this->link.bitrate, bitrate);
        EXPECT_FALSE(this->link.data_bitrate.has_value());
    }
}

/// @brief it should use an interface that someone else set up with CAN FD for a classic
/// bus, and change nothing.
TEST_F(SetupTest, UsesFDInterfaceOfSomeoneElse) {
    this->link.up = true;
    this->link.mtu = FD_SIZE;
    this->link.bitrate = 500000;
    this->link.data_bitrate = 2000000;
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    EXPECT_TRUE(this->changes.empty());
}

/// @brief it should set up an interface that appears again after an unplug.
TEST_F(SetupTest, SetsUpInterfaceAfterReplug) {
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    this->replug(4);
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    EXPECT_TRUE(this->link.up);
}

/// @brief it should leave an interface that someone else set up as it is when its
/// settings are not those of the bus.
TEST_F(SetupTest, LeavesInterfaceOfSomeoneElse) {
    this->link.bitrate = 250000;
    this->link.up = true;
    this->assert_left_alone(bus_at(500000));
    this->link.up = false;
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should leave an interface down that someone took down, also when it set up
/// the interface itself.
TEST_F(SetupTest, LeavesInterfaceThatSomeoneTookDown) {
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    this->link.up = false;
    this->assert_left_alone(bus_at(500000));
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should leave a serial adapter down that someone set up with slcand and
/// took down, although it gives no bitrate.
TEST_F(SetupTest, LeavesSerialAdapterThatSomeoneTookDown) {
    this->link.up = true;
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    this->link.up = false;
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should give the command that sets up the interface when the Driver has no
/// privilege.
TEST_F(SetupTest, GivesCommandWithNoPrivilege) {
    this->configure_code = EPERM;
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should name a setting that the adapter refuses, leave the interface down,
/// and set it up when the bus has a setting that the adapter takes.
TEST_F(SetupTest, SetsUpAfterRefusedBitrateIsCorrected) {
    ASSERT_NIL(this->open_bus(bus_at(250000)));
    const auto err = this->open_bus(bus_at(2000000));
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "can0 cannot run at 2000000 bit/s. Change the bitrate of the bus."
    );
    EXPECT_FALSE(this->link.up);
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    EXPECT_TRUE(this->link.up);
}

/// @brief it should name a mode that the adapter does not support, whether the kernel
/// checks the modes or the bitrate first.
TEST_F(SetupTest, NamesModeThatAdapterDoesNotSupport) {
    this->supports_fd = false;
    auto p = bus_at(500000);
    p.fd = synnax::can::bus::FD{};
    for (const bool first: {true, false}) {
        this->modes_first = first;
        const auto err = this->open_bus(p);
        ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
        EXPECT_EQ(
            err.data(),
            "can0 does not support CAN FD. Turn off CAN FD on the bus."
        );
        EXPECT_FALSE(this->link.up);
    }
    ASSERT_NIL(this->open_bus(bus_at(500000)));
}

/// @brief it should never bring up an interface that is not in listen-only mode for a
/// listen-only bus, also when the kernel gives no error.
TEST_F(SetupTest, KeepsInterfaceDownWithoutListenOnlyMode) {
    this->supports_listen_only = false;
    this->modes_first = true;
    this->drops_mode_error = true;
    auto p = bus_at(500000);
    p.listen_only = true;
    const auto err = this->open_bus(p);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(
        err.data(),
        "can0 does not support listen-only mode. Turn off listen-only on the bus, or "
        "use another adapter."
    );
    EXPECT_FALSE(this->link.up);
    EXPECT_EQ(this->changes, std::vector<std::string>{"configure"});
}

/// @brief it should try an adapter again that did not take its settings or did not
/// start.
TEST_F(SetupTest, TriesFailedAdapterAgain) {
    this->configure_code = EIO;
    const auto bus = bus_at(500000);
    this->on_configure = [this] { this->link.bitrate = 500000; };
    auto err = this->open_bus(bus);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().starts_with("can0: failed to set up: ")) << err;
    this->configure_code = 0;
    this->start_code = ETIMEDOUT;
    err = this->open_bus(bus);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().starts_with("can0 did not start: ")) << err;
    this->start_code = 0;
    ASSERT_NIL(this->open_bus(bus));
}

/// @brief it should give MISSING_ERROR when the adapter is removed during a set-up.
TEST_F(SetupTest, GivesMissingAdapter) {
    this->start_code = ENODEV;
    ASSERT_OCCURRED_AS(this->open_bus(bus_at(500000)), MISSING_ERROR);
    this->on_configure = [this] { this->replug(5); };
    ASSERT_OCCURRED_AS(this->open_bus(bus_at(500000)), MISSING_ERROR);
}

/// @brief it should leave an interface to another program that brings it up during the
/// set-up.
TEST_F(SetupTest, LeavesInterfaceThatSomeoneBroughtUpFirst) {
    this->on_configure = [this] {
        this->link.bitrate = 250000;
        this->link.up = true;
    };
    const auto err = this->open_bus(bus_at(500000));
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), check(this->link, bus_at(500000)).data());
    EXPECT_TRUE(this->changes.empty());
    this->on_configure = [] {};
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should refuse an interface that someone changes right after the set-up,
/// and leave it alone from then on.
TEST_F(SetupTest, LeavesInterfaceThatSomeoneChangedAfterSetup) {
    this->on_start = [this] { this->link.bitrate = 250000; };
    const auto err = this->open_bus(bus_at(500000));
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), check(this->link, bus_at(500000)).data());
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should still apply a changed bus after it restarted the controller,
/// because the restart left the interface as it was.
TEST_F(SetupTest, AppliesChangedBusAfterRestart) {
    const auto port = ASSERT_NIL_P(this->backend->open(bus_at(250000)));
    this->link.state = ErrorState::BUS_OFF;
    ASSERT_NIL(port->restart());
    this->link.state = ErrorState::ACTIVE;
    port->close();
    ::close(std::exchange(this->bus, -1));
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    EXPECT_EQ(this->link.bitrate, 500000U);
}

/// @brief it should bring an interface up at the next open when a restart left it down,
/// only when it set up the interface itself.
TEST_F(SetupTest, BringsInterfaceUpThatRestartLeftDown) {
    const auto fail_restart = [this] {
        const auto port = ASSERT_NIL_P(this->backend->open(bus_at(500000)));
        this->link.state = ErrorState::BUS_OFF;
        this->restart_code = ETIMEDOUT;
        ASSERT_OCCURRED_AS(port->restart(), transport::CONFIG_ERROR);
        this->link.up = false;
        this->link.state = ErrorState::ACTIVE;
        port->close();
        ::close(std::exchange(this->bus, -1));
    };
    fail_restart();
    ASSERT_NIL(this->open_bus(bus_at(500000)));
    this->replug(4);
    this->link.bitrate = 500000;
    this->link.up = true;
    fail_restart();
    this->assert_left_alone(bus_at(500000));
}

/// @brief it should return the error of the kernel when it sets up an interface that
/// the host does not have.
TEST(SocketCAN, SetupOfMissingInterfaceFails) {
    auto bus = props();
    for (const bool fd: {false, true}) {
        if (fd) bus.fd = synnax::can::bus::FD{};
        const int code = configure(std::numeric_limits<int>::max(), false, bus);
        EXPECT_TRUE(code == EPERM || code == ENODEV) << std::strerror(code);
    }
    const int code = start(std::numeric_limits<int>::max());
    EXPECT_TRUE(code == EPERM || code == ENODEV) << std::strerror(code);
}

namespace {
/// @returns the name of the network interface of each of interfaces.
std::vector<std::string> names(const std::vector<Interface> &interfaces) {
    std::vector<std::string> out;
    out.reserve(interfaces.size());
    for (const auto &iface: interfaces)
        out.push_back(
            std::get<synnax::can::bus::SocketcanAdapter>(iface.adapter).interface
        );
    return out;
}

/// @brief SocketCANList builds a sysfs tree in a temporary folder.
class SocketCANList : public ::testing::Test {
protected:
    std::filesystem::path sys = std::filesystem::temp_directory_path() /
                                ("synnax-can-list-" + x::uuid::create().to_string());

    void SetUp() override {
        std::filesystem::create_directories(this->sys / "class" / "net");
    }

    void TearDown() override { std::filesystem::remove_all(this->sys); }

    /// @brief writes text to the file at path, and makes its folder.
    static void write(const std::filesystem::path &path, const std::string &text) {
        std::filesystem::create_directories(path.parent_path());
        std::ofstream(path) << text << "\n";
    }

    /// @brief adds the network interface name with the ARP type and the index. A
    /// non-empty device is the folder of its device under sys/devices.
    void
    net(const std::string &name,
        const int type,
        const int index,
        const std::filesystem::path &device = {}) {
        const auto dir = this->sys / "class" / "net" / name;
        write(dir / "type", std::to_string(type));
        write(dir / "ifindex", std::to_string(index));
        if (device.empty()) return;
        std::filesystem::create_directories(this->sys / "devices" / device);
        std::filesystem::create_directory_symlink(
            this->sys / "devices" / device,
            dir / "device"
        );
    }

    /// @brief adds the USB device at the folder device under sys/devices, with product
    /// and serial when it has them.
    void
    usb(const std::filesystem::path &device,
        const std::optional<std::string> &product,
        const std::optional<std::string> &serial) {
        write(this->sys / "devices" / device / "idVendor", "0c72");
        if (product) write(this->sys / "devices" / device / "product", *product);
        if (serial) write(this->sys / "devices" / device / "serial", *serial);
    }
};
}

/// @brief it should list the CAN interfaces in the order of their indexes, and give
/// the product name and the serial number of each one on a USB adapter.
TEST_F(SocketCANList, ListsCANInterfacesByIndex) {
    this->usb("usb1/1-1", "PCAN-USB FD", std::nullopt);
    this->net("can1", ARPHRD_CAN, 7, "usb1/1-1/1-1:1.0");
    this->usb("usb1/1-2", "candleLight USB to CAN adapter", "004A00305744");
    this->net("can2", ARPHRD_CAN, 9, "usb1/1-2/1-2:1.0");
    this->net("can0", ARPHRD_CAN, 5, "pci0000:00/0000:00:1c.0/0000:03:00.0");
    this->net("vcan0", ARPHRD_CAN, 3);
    this->net("eth0", ARPHRD_ETHER, 2, "pci0000:00/0000:00:1f.6");
    this->net("lo", ARPHRD_LOOPBACK, 1);
    const auto interfaces = ASSERT_NIL_P(list(this->sys));
    ASSERT_EQ(
        names(interfaces),
        (std::vector<std::string>{"vcan0", "can0", "can1", "can2"})
    );
    EXPECT_FALSE(interfaces[0].product.has_value());
    EXPECT_FALSE(interfaces[0].serial.has_value());
    EXPECT_FALSE(interfaces[1].product.has_value());
    EXPECT_FALSE(interfaces[1].serial.has_value());
    EXPECT_EQ(interfaces[2].product, "PCAN-USB FD");
    EXPECT_FALSE(interfaces[2].serial.has_value());
    EXPECT_EQ(interfaces[3].product, "candleLight USB to CAN adapter");
    EXPECT_EQ(interfaces[3].serial, "004A00305744");
}

/// @brief it should list nothing on a host with no CAN interface.
TEST_F(SocketCANList, ListsNothingWithNoCANInterface) {
    this->net("eth0", ARPHRD_ETHER, 2);
    EXPECT_TRUE(ASSERT_NIL_P(list(this->sys)).empty());
}

/// @brief it should fail when it cannot read the network interfaces.
TEST_F(SocketCANList, FailsWithNoNetworkInterfaces) {
    std::filesystem::remove_all(this->sys / "class");
    const auto [_, err] = list(this->sys);
    ASSERT_OCCURRED_AS(err, transport::CRITICAL_ERROR);
    ASSERT_EQ(err.data(), "failed to read `/sys/class/net`: No such file or directory");
}

/// @brief it should list the virtual interface of the host, with no product name and
/// no serial number.
TEST_F(VCANTest, ListsVirtualInterface) {
    const auto interfaces = ASSERT_NIL_P(Backend().list());
    const auto found = names(interfaces);
    const auto it = std::ranges::find(found, VCAN);
    ASSERT_NE(it, found.end());
    const auto &iface = interfaces[static_cast<std::size_t>(it - found.begin())];
    EXPECT_FALSE(iface.product.has_value());
    EXPECT_FALSE(iface.serial.has_value());
}
}
