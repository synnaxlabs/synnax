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
#include <atomic>
#include <cerrno>
#include <charconv>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <ctime>
#include <filesystem>
#include <fstream>
#include <future>
#include <limits>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <system_error>
#include <thread>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"
#include <linux/can.h>
#include <linux/can/error.h>
#include <linux/can/netlink.h>
#include <linux/can/raw.h>
#include <linux/errqueue.h>
#include <linux/net_tstamp.h>
#include <linux/netlink.h>
#include <linux/rtnetlink.h>
#include <net/if.h>
#include <net/if_arp.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/adapter.h"
#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/can/socketcan.h"
#include "driver/transport/errors.h"

namespace driver::can::socketcan {
namespace {
static_assert(CAN_MTU == CLASSIC_SIZE);
static_assert(CANFD_MTU == FD_SIZE);
static_assert(offsetof(canfd_frame, len) == LENGTH_OFFSET);
static_assert(offsetof(canfd_frame, flags) == FLAGS_OFFSET);
static_assert(offsetof(canfd_frame, data) == DATA_OFFSET);
static_assert(CAN_EFF_FLAG == EXTENDED_FLAG);
static_assert(CAN_RTR_FLAG == REMOTE_FLAG);
static_assert(CAN_ERR_FLAG == ERROR_FLAG);
static_assert(CANFD_BRS == BITRATE_SWITCH_FLAG);
static_assert(CAN_ERR_CRTL == CONTROLLER_CLASS);
static_assert(CAN_ERR_PROT == PROTOCOL_CLASS);
static_assert(CAN_ERR_ACK == ACK_CLASS);
static_assert(CAN_ERR_BUSOFF == BUS_OFF_CLASS);
static_assert(CAN_ERR_BUSERROR == BUS_ERROR_CLASS);
static_assert(CAN_ERR_RESTARTED == RESTARTED_CLASS);
static_assert(CAN_ERR_CRTL_RX_OVERFLOW == OVERRUN_EVENT);
static_assert((CAN_ERR_CRTL_RX_WARNING | CAN_ERR_CRTL_TX_WARNING) == WARNING_EVENT);
static_assert((CAN_ERR_CRTL_RX_PASSIVE | CAN_ERR_CRTL_TX_PASSIVE) == PASSIVE_EVENT);
static_assert(CAN_ERR_CRTL_ACTIVE == ACTIVE_EVENT);

/// @returns an error of type whose message is context, then the message of code.
x::errors::Error
os(const x::errors::Error &type, const std::string &context, const int code = errno) {
    return transport::error(
        type,
        context,
        std::error_code(code, std::system_category())
    );
}

/// @returns ts as a time, or nothing when the kernel left it empty.
std::optional<x::telem::Timestamp> time_of(const timespec &ts) {
    if (ts.tv_sec == 0 && ts.tv_nsec == 0) return std::nullopt;
    return x::telem::Timestamp(
        static_cast<std::int64_t>(ts.tv_sec) * 1000000000 + ts.tv_nsec
    );
}

/// @returns span as the timespec that ppoll waits for.
timespec wait_of(const x::telem::TimeSpan span) {
    const auto ns = std::max<std::int64_t>(span.nanoseconds(), 0);
    return {
        .tv_sec = static_cast<time_t>(ns / 1000000000),
        .tv_nsec = static_cast<long>(ns % 1000000000),
    };
}

/// @brief Fd closes a file descriptor when it goes out of scope.
class Fd {
    int fd;

public:
    explicit Fd(const int fd): fd(fd) {}
    Fd(Fd &&other) noexcept: fd(std::exchange(other.fd, -1)) {}
    Fd(const Fd &) = delete;
    Fd &operator=(const Fd &) = delete;
    Fd &operator=(Fd &&) = delete;
    ~Fd() { this->reset(); }

    [[nodiscard]] int get() const { return this->fd; }

    /// @brief closes the file descriptor.
    void reset() {
        if (this->fd >= 0) ::close(std::exchange(this->fd, -1));
    }
};

/// @returns the payload of a as a T.
template<typename T>
T value(const rtattr *a) {
    T v{};
    std::memcpy(&v, RTA_DATA(a), std::min<std::size_t>(sizeof(T), RTA_PAYLOAD(a)));
    return v;
}

/// @returns the state of a controller whose can_state is state. A controller that is
/// stopped or asleep has no errors.
ErrorState state_of(const std::uint32_t state) {
    switch (state) {
        case CAN_STATE_ERROR_WARNING:
            return ErrorState::WARNING;
        case CAN_STATE_ERROR_PASSIVE:
            return ErrorState::PASSIVE;
        case CAN_STATE_BUS_OFF:
            return ErrorState::BUS_OFF;
        default:
            return ErrorState::ACTIVE;
    }
}

/// @brief sets the CAN settings and the health of l from the IFLA_INFO_DATA attribute
/// data.
void parse_can(rtattr *data, Link &l) {
    auto len = static_cast<int>(RTA_PAYLOAD(data));
    for (auto *a = static_cast<rtattr *>(RTA_DATA(data)); RTA_OK(a, len);
         a = RTA_NEXT(a, len))
        switch (a->rta_type) {
            case IFLA_CAN_BITTIMING:
                if (const auto bt = value<can_bittiming>(a); bt.bitrate != 0)
                    l.bitrate = bt.bitrate;
                break;
            case IFLA_CAN_DATA_BITTIMING:
                if (const auto bt = value<can_bittiming>(a); bt.bitrate != 0)
                    l.data_bitrate = bt.bitrate;
                break;
            case IFLA_CAN_CTRLMODE:
                l.listen_only = (value<can_ctrlmode>(a).flags &
                                 CAN_CTRLMODE_LISTENONLY) != 0;
                break;
            case IFLA_CAN_STATE:
                l.state = state_of(value<std::uint32_t>(a));
                break;
            case IFLA_CAN_BERR_COUNTER: {
                const auto counter = value<can_berr_counter>(a);
                l.errors = {.tx = counter.txerr, .rx = counter.rxerr};
                break;
            }
            case IFLA_CAN_RESTART_MS:
                l.restarts = value<std::uint32_t>(a) != 0;
                break;
            default:
                break;
        }
}

/// @brief sets the kind, the CAN settings, and the health of l from the IFLA_LINKINFO
/// attribute info.
void parse_info(rtattr *info, Link &l) {
    auto len = static_cast<int>(RTA_PAYLOAD(info));
    for (auto *a = static_cast<rtattr *>(RTA_DATA(info)); RTA_OK(a, len);
         a = RTA_NEXT(a, len)) {
        if (a->rta_type == IFLA_INFO_KIND)
            l.kind = std::string(static_cast<const char *>(RTA_DATA(a)));
        else if (a->rta_type == IFLA_INFO_DATA)
            parse_can(a, l);
        else if (a->rta_type == IFLA_INFO_XSTATS && l.kind == "can")
            l.bus_errors = value<can_device_stats>(a).bus_error;
    }
}

/// @brief sets the CAN_RAW_FILTER of fd to filters, or to one filter that reads
/// every frame when filters holds more than the kernel takes.
/// @returns transport::CONFIG_ERROR naming port when the kernel refuses them.
x::errors::Error filter_socket(
    const Fd &fd,
    const Calls &calls,
    const std::string &port,
    const std::vector<Filter> &filters
) {
    std::vector<can_filter> raw;
    if (filters.size() > CAN_RAW_FILTER_MAX)
        raw.push_back({.can_id = 0, .can_mask = 0});
    else {
        raw.reserve(filters.size());
        for (const auto &f: filters)
            raw.push_back({.can_id = f.id, .can_mask = f.mask});
    }
    if (calls.setsockopt(
            fd.get(),
            SOL_CAN_RAW,
            CAN_RAW_FILTER,
            raw.data(),
            static_cast<socklen_t>(raw.size() * sizeof(can_filter))
        ) == 0)
        return x::errors::NIL;
    return os(
        transport::CONFIG_ERROR,
        "Interface " + port + ": failed to set the filters"
    );
}

/// @brief RECOVERY_FRAMES is the number of frames with no bus error after which the
/// errors of a bus are over. An error counter holds at most 255. Each frame that the
/// controller sends takes 1 off its transmit counter, and each one that it receives
/// takes 1 off its receive counter. So a controller that only receives can still be
/// error passive from its sends, and its next error gives the state of the kernel
/// again.
constexpr std::uint64_t RECOVERY_FRAMES = 256;

/// @brief Received is one message of a CAN socket.
struct Received {
    alignas(canfd_frame) std::array<std::uint8_t, FD_SIZE> bytes{};
    /// @brief size is the size of the message, or less than 0 when the read failed.
    ssize_t size = 0;
    /// @brief host and adapter are the times at which the kernel and the adapter
    /// received the message, or nothing when the message has none.
    std::optional<x::telem::Timestamp> host;
    std::optional<x::telem::Timestamp> adapter;
    /// @brief drops is the count of messages that the socket dropped, or nothing when
    /// it dropped none.
    std::optional<std::uint32_t> drops;
};

/// @brief reads the next message of fd into r, and does not wait for one.
void receive(const Fd &fd, const Calls &calls, Received &r) {
    iovec iov{.iov_base = r.bytes.data(), .iov_len = r.bytes.size()};
    alignas(cmsghdr) std::array<
        char,
        CMSG_SPACE(sizeof(scm_timestamping)) + CMSG_SPACE(sizeof(std::uint32_t))>
        control{};
    msghdr msg{};
    msg.msg_iov = &iov;
    msg.msg_iovlen = 1;
    msg.msg_control = control.data();
    msg.msg_controllen = control.size();
    r.size = calls.recvmsg(fd.get(), &msg, MSG_DONTWAIT);
    r.host.reset();
    r.adapter.reset();
    r.drops.reset();
    if (r.size < 0) return;
    for (auto *c = CMSG_FIRSTHDR(&msg); c != nullptr; c = CMSG_NXTHDR(&msg, c)) {
        if (c->cmsg_level != SOL_SOCKET) continue;
        if (c->cmsg_type == SCM_TIMESTAMPING) {
            scm_timestamping times{};
            std::memcpy(&times, CMSG_DATA(c), sizeof(times));
            r.host = time_of(times.ts[0]);
            r.adapter = time_of(times.ts[2]);
        } else if (c->cmsg_type == SO_RXQ_OVFL) {
            std::uint32_t count = 0;
            std::memcpy(&count, CMSG_DATA(c), sizeof(count));
            r.drops = count;
        }
    }
}

/// @brief Socket is a raw SocketCAN socket bound to one interface.
class Socket final : public Port {
    Fd fd;
    synnax::can::bus::Bus props;
    Calls calls;
    std::shared_ptr<Setups> setups;
    /// @brief opened is the interface as it was at the open.
    Link opened;
    /// @brief failing is the interface at the last poll that gave another state or more
    /// bus errors than the poll before it.
    Link failing;
    Received received;
    /// @brief dropped is the count of messages that the socket dropped at the last
    /// read.
    std::uint32_t dropped = 0;
    Health health;
    /// @brief bus_errors counts the error frames that the socket read. Some kernel
    /// drivers count errors only in their error frames, and some only in rtnetlink.
    std::uint64_t bus_errors = 0;
    /// @brief counted is the count of error frames that the reads gave.
    std::uint64_t counted = 0;

    /// @brief polled is the read of the interface that runs, if any.
    std::future<std::pair<std::optional<Link>, x::errors::Error>> polled;
    std::chrono::steady_clock::time_point next_poll;
    /// @brief changed is true when the state changed since polled started, so the state
    /// that polled gives may be older.
    bool changed = false;
    /// @brief downed is true when the last restart did not bring the interface up
    /// again.
    bool downed = false;
    /// @brief taken is the error of an interface that is down or missing, after a write
    /// failed with it, or 0. The kernel gives it once, to the first read or write.
    std::atomic<int> taken = 0;

    /// @returns the error of the interface after a read or a write failed with code.
    [[nodiscard]] x::errors::Error failed(const std::string &op, const int code) const {
        const auto &port = interface_name(this->props);
        if (code == ENETDOWN)
            return x::errors::Error(
                transport::UNREACHABLE_ERROR,
                "Interface " + port + " went down."
            );
        if (code == ENODEV || code == ENXIO) return check(std::nullopt, this->props);
        return os(
            transport::UNREACHABLE_ERROR,
            "Interface " + port + ": failed to " + op,
            code
        );
    }

    /// @returns the state of the controller when a poll gives l. A kernel driver that
    /// gives no error counters, such as kvaser_usb for a Leaf v3, changes the state
    /// only when an error occurs, so it stays at a warning after the bus recovers. Its
    /// count of bus errors tells that, if it has one. Drivers that give the counters
    /// keep the state, and many count bus errors only when an option is on.
    ErrorState state_at(const Link &l) {
        if (l.state != this->failing.state || l.bus_errors != this->failing.bus_errors)
            this->failing = l;
        const bool recovered = !l.errors.has_value() && l.bus_errors != 0 &&
                               l.frames - this->failing.frames >= RECOVERY_FRAMES;
        if (l.state == ErrorState::BUS_OFF || !recovered) return l.state;
        return ErrorState::ACTIVE;
    }

    /// @brief reads the interface from the kernel each LINK_PERIOD, and takes its
    /// health. The read runs beside the socket, because it waits for a kernel lock that
    /// another process can hold for longer than the socket can buffer frames.
    void poll_link() {
        if (this->opened.is_virtual()) return;
        if (this->polled.valid()) {
            if (this->polled.wait_for(std::chrono::seconds(0)) !=
                std::future_status::ready)
                return;
            const auto [l, err] = this->polled.get();
            // The socket gives the error of an interface that is missing or down.
            if (err || !l.has_value() || !l->up) return;
            this->bus_errors = std::max<std::uint64_t>(
                this->bus_errors,
                l->bus_errors - this->opened.bus_errors
            );
            const auto state = this->state_at(*l);
            if (!this->changed) this->health.state = state;
            if (l->errors.has_value()) this->health.errors = l->errors;
            return;
        }
        const auto now = this->calls.now();
        if (now < this->next_poll) return;
        this->next_poll = now + LINK_PERIOD.chrono();
        this->changed = false;
        this->polled = std::async(
            std::launch::async,
            this->calls.link,
            interface_name(this->props)
        );
    }

    /// @brief takes the health and the overrun that the error frame f reports.
    void observe(const ErrorFrame &f, Batch &batch) {
        if (f.state.has_value()) {
            this->health.state = *f.state;
            this->changed = true;
        }
        // kvaser_usb puts zeros in the error frames of an adapter with no counters.
        if (this->opened.errors.has_value() && f.errors.has_value())
            this->health.errors = f.errors;
        if (f.bus_error) this->bus_errors++;
        if (f.overrun) batch.overruns++;
    }

    /// @brief reads the messages of the socket into batch.
    x::errors::Error fill(Batch &batch, const x::telem::TimeSpan timeout) {
        const auto wait = wait_of(timeout);
        pollfd pfd{.fd = this->fd.get(), .events = POLLIN, .revents = 0};
        const int ready = ::ppoll(&pfd, 1, &wait, nullptr);
        if (ready < 0 && errno != EINTR) return this->failed("wait for a frame", errno);
        if (ready <= 0) return x::errors::NIL;
        auto &r = this->received;
        for (std::size_t i = 0; i < BATCH_SIZE; i++) {
            receive(this->fd, this->calls, r);
            if (r.size < 0) {
                if (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR)
                    return x::errors::NIL;
                return this->failed("read a frame", errno);
            }
            if (r.drops.has_value()) {
                batch.dropped += *r.drops - this->dropped;
                this->dropped = *r.drops;
            }
            const std::span bytes(r.bytes.data(), static_cast<std::size_t>(r.size));
            std::uint32_t word = 0;
            std::memcpy(&word, r.bytes.data(), sizeof(word));
            if ((word & CAN_ERR_FLAG) != 0) {
                this->observe(
                    parse_error(std::span(r.bytes).first<CLASSIC_SIZE>()),
                    batch
                );
                continue;
            }
            auto [f, err] = parse(bytes);
            if (err)
                return x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    "Interface " + interface_name(this->props) + ": " + err.data()
                );
            f.time = r.host.value_or(x::telem::Timestamp::now());
            f.adapter_time = r.adapter;
            batch.frames.push_back(f);
        }
        return x::errors::NIL;
    }

public:
    Socket(
        Fd fd,
        synnax::can::bus::Bus props,
        Calls calls,
        Link opened,
        std::shared_ptr<Setups> setups
    ):
        fd(std::move(fd)),
        props(std::move(props)),
        calls(std::move(calls)),
        setups(std::move(setups)),
        opened(std::move(opened)),
        failing(this->opened),
        health{
            .state = this->opened.state,
            .errors = this->opened.errors,
        },
        next_poll(this->calls.now() + LINK_PERIOD.chrono()) {}

    x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
        batch.frames.clear();
        batch.dropped = 0;
        batch.overruns = 0;
        this->poll_link();
        const int code = this->taken.exchange(0);
        auto err = code != 0 ? this->failed("read a frame", code)
                             : this->fill(batch, timeout);
        batch.error_frames = this->bus_errors -
                             std::exchange(this->counted, this->bus_errors);
        batch.health = this->health;
        return err;
    }

    x::errors::Error restart() override {
        if (this->opened.restarts) return x::errors::NIL;
        const auto &port = interface_name(this->props);
        const auto lock = this->setups->lock();
        // Another program can restart the controller first, or take the interface down
        // to keep it down. Only a bus-off interface has no traffic to lose.
        const auto [l, link_err] = this->calls.link(port);
        if (!link_err && l.has_value() &&
            !(l->up ? l->state == ErrorState::BUS_OFF : this->downed)) {
            if (l->up) this->health.state = this->state_at(*l);
            this->changed = true;
            return x::errors::NIL;
        }
        const bool allowed = l.has_value() && this->setups->allows(*l);
        const int code = this->calls.restart(this->opened.index);
        if (code == EPERM) return restart_refused(this->props);
        // The Driver took the interface down, so the next open may bring it up.
        if (allowed) {
            auto left = *l;
            left.up = code == 0;
            this->setups->leave(left, this->props);
        }
        // Takes the ENETDOWN of the restart, so that the next read does not fail.
        int down = 0;
        socklen_t size = sizeof(down);
        this->calls.getsockopt(this->fd.get(), SOL_SOCKET, SO_ERROR, &down, &size);
        this->taken = 0;
        if (code == ENODEV || down == ENODEV) return this->failed("restart", ENODEV);
        this->downed = code != 0;
        if (code != 0)
            return os(
                transport::CONFIG_ERROR,
                "Interface " + port + ": failed to restart",
                code
            );
        this->health = {};
        this->changed = true;
        return x::errors::NIL;
    }

    x::errors::Error
    write(const Frame &frame, const x::telem::TimeSpan timeout) override {
        std::array<std::uint8_t, FD_SIZE> bytes{};
        const auto size = encode(frame, bytes);
        const auto deadline = std::chrono::steady_clock::now() + timeout.chrono();
        while (true) {
            if (this->calls.write(this->fd.get(), bytes.data(), size) ==
                static_cast<ssize_t>(size))
                return x::errors::NIL;
            const int code = errno;
            if (code == ENETDOWN || code == ENODEV || code == ENXIO) this->taken = code;
            if (code != EAGAIN && code != EWOULDBLOCK && code != ENOBUFS)
                return this->failed("send a frame", code);
            const auto left = std::chrono::duration_cast<std::chrono::nanoseconds>(
                deadline - std::chrono::steady_clock::now()
            );
            if (left <= std::chrono::nanoseconds::zero())
                return queue_full(interface_name(this->props));
            if (code == ENOBUFS) {
                std::this_thread::sleep_for(
                    std::min<std::chrono::nanoseconds>(
                        left,
                        std::chrono::milliseconds(1)
                    )
                );
                continue;
            }
            const auto wait = wait_of(x::telem::TimeSpan(left.count()));
            pollfd pfd{.fd = this->fd.get(), .events = POLLOUT, .revents = 0};
            if (::ppoll(&pfd, 1, &wait, nullptr) < 0 && errno != EINTR)
                return this->failed("wait to send a frame", errno);
        }
    }

    x::errors::Error set_filters(const std::vector<Filter> &filters) override {
        return filter_socket(
            this->fd,
            this->calls,
            interface_name(this->props),
            filters
        );
    }

    void close() override { this->fd.reset(); }
};

/// @brief sets the 4-byte option name of fd at level to value.
/// @returns the error of the kernel, with context.
x::errors::Error set_option(
    const Fd &fd,
    const Calls &calls,
    const int level,
    const int name,
    const std::uint32_t value,
    const std::string &context
) {
    if (calls.setsockopt(fd.get(), level, name, &value, sizeof(value)) == 0)
        return x::errors::NIL;
    return os(transport::CONFIG_ERROR, context);
}

/// @returns a socket for changes to network interfaces.
Fd open_netlink() {
    return Fd(::socket(AF_NETLINK, SOCK_RAW | SOCK_CLOEXEC, NETLINK_ROUTE));
}

/// @brief sends the size bytes of req, a message that asks for an acknowledgment,
/// through the netlink socket fd.
/// @returns 0, or the errno of the kernel.
int request(const Fd &fd, const void *req, const std::size_t size) {
    if (::send(fd.get(), req, size, 0) < 0) return errno;
    alignas(nlmsghdr) std::array<char, 1024> reply{};
    const auto n = ::recv(fd.get(), reply.data(), reply.size(), 0);
    if (n < 0) return errno;
    const auto *h = reinterpret_cast<const nlmsghdr *>(reply.data());
    if (NLMSG_OK(h, static_cast<int>(n)) && h->nlmsg_type == NLMSG_ERROR)
        return -static_cast<const nlmsgerr *>(NLMSG_DATA(h))->error;
    return EBADMSG;
}

/// @returns the header of a message of size bytes that changes a network interface.
nlmsghdr change_header(const std::size_t size) {
    return {
        .nlmsg_len = static_cast<std::uint32_t>(size),
        .nlmsg_type = RTM_NEWLINK,
        .nlmsg_flags = NLM_F_REQUEST | NLM_F_ACK,
        .nlmsg_seq = 1,
    };
}

/// @brief brings the network interface with index up, or takes it down, through the
/// netlink socket fd.
/// @returns 0, or the errno of the kernel.
int set_up(const Fd &fd, const int index, const bool up) {
    struct {
        nlmsghdr header;
        ifinfomsg link;
    } req{
        .header = change_header(sizeof(req)),
        .link = {
            .ifi_family = AF_UNSPEC,
            .ifi_index = index,
            .ifi_flags = up ? static_cast<unsigned>(IFF_UP) : 0U,
            .ifi_change = IFF_UP,
        },
    };
    return request(fd, &req, sizeof(req));
}

/// @brief Settings is the message that gives a CAN interface its settings. The kernel
/// wants each attribute on a multiple of 4 bytes, with the length of what it holds.
struct Settings {
    nlmsghdr header;
    ifinfomsg link;
    rtattr info;
    rtattr kind;
    std::array<char, 4> kind_value;
    rtattr data;
    rtattr bittiming;
    can_bittiming bittiming_value;
    rtattr modes;
    can_ctrlmode modes_value;
    /// @brief data_bittiming and the rest are only in the message of a bus with CAN FD,
    /// because the kernel refuses them with no CAN FD.
    rtattr data_bittiming;
    can_bittiming data_bittiming_value;
};
static_assert(RTA_LENGTH(0) == sizeof(rtattr));
static_assert(offsetof(Settings, info) == NLMSG_LENGTH(sizeof(ifinfomsg)));
static_assert(
    sizeof(Settings) ==
    offsetof(Settings, data_bittiming) + sizeof(rtattr) + sizeof(can_bittiming)
);

/// @returns the header of an attribute of type that holds size bytes.
rtattr attribute(const int type, const std::size_t size) {
    return {
        .rta_len = static_cast<std::uint16_t>(RTA_LENGTH(size)),
        .rta_type = static_cast<std::uint16_t>(type),
    };
}

/// @returns the first line of the file at path, or nothing when it is missing or empty.
std::optional<std::string> first_line(const std::filesystem::path &path) {
    std::ifstream in(path);
    std::string line;
    if (!std::getline(in, line) || line.empty()) return std::nullopt;
    return line;
}

/// @returns the number that the file at path holds, or nothing when it holds none.
std::optional<int> number(const std::filesystem::path &path) {
    const auto line = first_line(path);
    if (!line.has_value()) return std::nullopt;
    int value = 0;
    const auto *end = line->data() + line->size();
    const auto [ptr, ec] = std::from_chars(line->data(), end, value);
    if (ec != std::errc{} || ptr != end) return std::nullopt;
    return value;
}

/// @brief sets the product name and the serial number of iface from the USB device
/// under root that holds device. It leaves them absent when no USB device holds it.
void describe(
    const std::filesystem::path &root,
    std::filesystem::path device,
    Interface &iface
) {
    std::error_code ec;
    for (; device != root && device.has_relative_path();
         device = device.parent_path()) {
        if (!std::filesystem::exists(device / "idVendor", ec)) continue;
        iface.product = first_line(device / "product");
        iface.serial = first_line(device / "serial");
        return;
    }
}
}

std::pair<std::optional<Link>, x::errors::Error> link(const std::string &name) {
    const unsigned index = ::if_nametoindex(name.c_str());
    if (index == 0) {
        if (errno == ENODEV || errno == ENXIO) return {std::nullopt, x::errors::NIL};
        return {std::nullopt, os(transport::CRITICAL_ERROR, "failed to find " + name)};
    }
    const auto fd = open_netlink();
    if (fd.get() < 0)
        return {
            std::nullopt,
            os(transport::CRITICAL_ERROR, "failed to open a netlink socket"),
        };
    struct {
        nlmsghdr header;
        ifinfomsg info;
    } req{};
    req.header.nlmsg_len = NLMSG_LENGTH(sizeof(ifinfomsg));
    req.header.nlmsg_type = RTM_GETLINK;
    req.header.nlmsg_flags = NLM_F_REQUEST;
    req.header.nlmsg_seq = 1;
    req.info.ifi_family = AF_UNSPEC;
    req.info.ifi_index = static_cast<int>(index);
    if (::send(fd.get(), &req, req.header.nlmsg_len, 0) < 0)
        return {
            std::nullopt,
            os(transport::CRITICAL_ERROR, "failed to ask the kernel for " + name),
        };
    alignas(nlmsghdr) std::array<char, 32768> reply{};
    const auto n = ::recv(fd.get(), reply.data(), reply.size(), 0);
    if (n < 0)
        return {
            std::nullopt,
            os(transport::CRITICAL_ERROR, "failed to read the state of " + name),
        };
    auto len = static_cast<int>(n);
    for (auto *h = reinterpret_cast<nlmsghdr *>(reply.data()); NLMSG_OK(h, len);
         h = NLMSG_NEXT(h, len)) {
        if (h->nlmsg_type == NLMSG_ERROR) {
            const auto *e = static_cast<const nlmsgerr *>(NLMSG_DATA(h));
            if (e->error == -ENODEV) return {std::nullopt, x::errors::NIL};
            return {
                std::nullopt,
                os(transport::CRITICAL_ERROR,
                   "failed to read the state of " + name,
                   -e->error),
            };
        }
        if (h->nlmsg_type != RTM_NEWLINK) continue;
        auto *info = static_cast<ifinfomsg *>(NLMSG_DATA(h));
        Link l;
        l.index = info->ifi_index;
        l.can = info->ifi_type == ARPHRD_CAN;
        l.up = (info->ifi_flags & IFF_UP) != 0;
        auto attrs = static_cast<int>(IFLA_PAYLOAD(h));
        for (auto *a = IFLA_RTA(info); RTA_OK(a, attrs); a = RTA_NEXT(a, attrs)) {
            if (a->rta_type == IFLA_MTU)
                l.mtu = value<std::uint32_t>(a);
            else if (a->rta_type == IFLA_LINKINFO)
                parse_info(a, l);
            else if (a->rta_type == IFLA_STATS64) {
                const auto stats = value<rtnl_link_stats64>(a);
                l.frames = stats.rx_packets + stats.tx_packets;
            }
        }
        return {l, x::errors::NIL};
    }
    return {
        std::nullopt,
        x::errors::Error(
            transport::CRITICAL_ERROR,
            "the kernel gave no state for " + name
        ),
    };
}

int restart(const int index) {
    // One socket for both, so that a process with no free file leaves the interface up.
    const auto fd = open_netlink();
    if (fd.get() < 0) return errno;
    if (const int code = set_up(fd, index, false); code != 0) return code;
    return set_up(fd, index, true);
}

int configure(const int index, const bool up, const synnax::can::bus::Bus &bus) {
    const bool fd_mode = bus.fd.has_value();
    const std::size_t size = fd_mode ? sizeof(Settings)
                                     : offsetof(Settings, data_bittiming);
    Settings req{
        .header = change_header(size),
        .link = {.ifi_family = AF_UNSPEC, .ifi_index = index},
        .info = attribute(IFLA_LINKINFO, size - offsetof(Settings, kind)),
        .kind = attribute(IFLA_INFO_KIND, sizeof(Settings::kind_value)),
        .kind_value = {'c', 'a', 'n', '\0'},
        .data = attribute(IFLA_INFO_DATA, size - offsetof(Settings, bittiming)),
        .bittiming = attribute(IFLA_CAN_BITTIMING, sizeof(can_bittiming)),
        .bittiming_value = {.bitrate = bus.bitrate},
        .modes = attribute(IFLA_CAN_CTRLMODE, sizeof(can_ctrlmode)),
        // The mask holds both modes, so that a mode of an earlier set-up goes off.
        .modes_value =
            {
                .mask = CAN_CTRLMODE_FD | CAN_CTRLMODE_LISTENONLY,
                .flags = (fd_mode ? CAN_CTRLMODE_FD : 0U) |
                         (bus.listen_only ? CAN_CTRLMODE_LISTENONLY : 0U),
            },
        .data_bittiming = attribute(IFLA_CAN_DATA_BITTIMING, sizeof(can_bittiming)),
        .data_bittiming_value = {
            .bitrate = bus.fd.has_value() ? bus.fd->data_bitrate : 0
        },
    };
    const auto fd = open_netlink();
    if (fd.get() < 0) return errno;
    if (up)
        if (const int code = set_up(fd, index, false); code != 0) return code;
    return request(fd, &req, size);
}

int start(const int index) {
    const auto fd = open_netlink();
    if (fd.get() < 0) return errno;
    return set_up(fd, index, true);
}

std::pair<std::vector<Interface>, x::errors::Error>
list(const std::filesystem::path &sys) {
    namespace fs = std::filesystem;
    const auto failed = [](const std::error_code &ec) {
        return transport::error(
            transport::CRITICAL_ERROR,
            "failed to read `/sys/class/net`",
            ec
        );
    };
    std::error_code ec;
    const auto root = fs::canonical(sys, ec);
    if (ec) return {{}, failed(ec)};
    std::vector<std::pair<int, Interface>> found;
    fs::directory_iterator it(root / "class" / "net", ec);
    for (; !ec && it != fs::directory_iterator(); it.increment(ec)) {
        const auto &dir = it->path();
        if (number(dir / "type") != ARPHRD_CAN) continue;
        Interface iface{
            .adapter = synnax::can::bus::SocketcanAdapter{
                .interface = dir.filename().string(),
            },
        };
        std::error_code device_ec;
        if (const auto device = fs::canonical(dir / "device", device_ec); !device_ec)
            describe(root, device, iface);
        const auto index = number(dir / "ifindex");
        found.emplace_back(
            index.value_or(std::numeric_limits<int>::max()),
            std::move(iface)
        );
    }
    if (ec) return {{}, failed(ec)};
    std::ranges::stable_sort(found, {}, &std::pair<int, Interface>::first);
    std::vector<Interface> interfaces;
    interfaces.reserve(found.size());
    for (auto &[_, iface]: found)
        interfaces.push_back(std::move(iface));
    return {std::move(interfaces), x::errors::NIL};
}

Backend::Backend(Calls calls): calls(std::move(calls)) {}

Listing Backend::list() {
    auto [interfaces, err] = socketcan::list("/sys");
    if (err)
        return {
            .failures = {{
                .backend = synnax::can::bus::BACKEND_SOCKETCAN,
                .error = err,
            }},
        };
    return {.interfaces = std::move(interfaces)};
}

x::errors::Error Backend::verify(const synnax::can::bus::Bus &props) {
    if (!std::holds_alternative<synnax::can::bus::SocketcanAdapter>(props.adapter))
        return wrong_backend(props, "SocketCAN interfaces");
    const auto lock = this->setups->lock();
    const auto [found, link_err] = this->calls.link(interface_name(props));
    if (link_err) return link_err;
    const auto err = check(found, props);
    return found.has_value() && this->setups->allows(*found) ? x::errors::NIL : err;
}

std::pair<Link, x::errors::Error> Backend::prepare(const synnax::can::bus::Bus &props) {
    const auto &port = interface_name(props);
    const auto lock = this->setups->lock();
    const auto [found, link_err] = this->calls.link(port);
    if (link_err) return {{}, link_err};
    const auto err = check(found, props);
    if (!found.has_value()) return {{}, err};
    const bool allowed = this->setups->allows(*found);
    if (!allowed || (!err && this->setups->gave(*found, props))) return {*found, err};
    auto l = found;
    const int index = found->index;
    // Reads the interface again. One with another index is a new one, which appeared
    // after the first was unplugged.
    const auto reread = [&]() -> x::errors::Error {
        x::errors::Error read_err;
        std::tie(l, read_err) = this->calls.link(port);
        if (read_err) return read_err;
        if (l.has_value() && l->index != index) l.reset();
        return l.has_value() ? x::errors::NIL : check(l, props);
    };
    const int code = this->calls.configure(index, found->up, props);
    if (code == EPERM) return {*found, err};
    if (const auto read_err = reread()) return {{}, read_err};
    // An interface that is up now is one that another program brought up first.
    if (!l->up) {
        this->setups->leave(*l, props);
        if (const auto refusal = refused(*l, props, code == EOPNOTSUPP))
            return {*l, refusal};
        if (code != 0)
            return {
                *l,
                os(transport::UNREACHABLE_ERROR,
                   "Interface " + port + ": failed to set up",
                   code)
            };
        // The interface comes up only here, after the kernel gave back each setting, so
        // that a listen-only bus never acknowledges a frame.
        const int start_code = this->calls.start(index);
        if (start_code == ENODEV) return {{}, check(std::nullopt, props)};
        if (start_code != 0)
            return {
                *l,
                os(transport::UNREACHABLE_ERROR,
                   "Interface " + port + " did not start",
                   start_code),
            };
        l->up = true;
        this->setups->leave(*l, props);
        LOG(INFO) << "[can] set up " << port << " at " << props.bitrate << " bit/s"
                  << (props.fd.has_value() ? ", CAN FD" : "")
                  << (props.listen_only ? ", listen-only" : "");
        if (const auto read_err = reread()) return {{}, read_err};
    }
    return {*l, check(l, props)};
}

std::pair<std::unique_ptr<Port>, x::errors::Error>
Backend::open(const synnax::can::bus::Bus &props, const std::vector<Filter> &filters) {
    if (!std::holds_alternative<synnax::can::bus::SocketcanAdapter>(props.adapter))
        return {nullptr, wrong_backend(props, "SocketCAN interfaces")};
    const auto &port = interface_name(props);
    const auto [l, link_err] = this->prepare(props);
    if (link_err) return {nullptr, link_err};
    Fd fd(this->calls.socket(PF_CAN, SOCK_RAW | SOCK_NONBLOCK | SOCK_CLOEXEC, CAN_RAW));
    if (fd.get() < 0) {
        if (errno == EAFNOSUPPORT || errno == EPROTONOSUPPORT)
            return {
                nullptr,
                x::errors::Error(
                    transport::CONFIG_ERROR,
                    "The kernel of this host has no CAN support. Run `modprobe "
                    "can_raw` as root."
                ),
            };
        return {nullptr, os(transport::CRITICAL_ERROR, "failed to open a CAN socket")};
    }
    if (props.fd.has_value())
        if (const auto err = set_option(
                fd,
                this->calls,
                SOL_CAN_RAW,
                CAN_RAW_FD_FRAMES,
                1,
                "Interface " + port + ": failed to turn on CAN FD frames"
            ))
            return {nullptr, err};
    if (const auto err = set_option(
            fd,
            this->calls,
            SOL_CAN_RAW,
            CAN_RAW_RECV_OWN_MSGS,
            1,
            "Interface " + port + ": failed to turn on the copies of sent frames"
        ))
        return {nullptr, err};
    if (const auto err = filter_socket(fd, this->calls, port, filters))
        return {nullptr, err};
    if (const auto err = set_option(
            fd,
            this->calls,
            SOL_CAN_RAW,
            CAN_RAW_ERR_FILTER,
            ERROR_CLASSES,
            "Interface " + port + ": failed to set the error filter"
        ))
        return {nullptr, err};
    if (const auto err = set_option(
            fd,
            this->calls,
            SOL_SOCKET,
            SO_TIMESTAMPING,
            SOF_TIMESTAMPING_RX_SOFTWARE | SOF_TIMESTAMPING_SOFTWARE |
                SOF_TIMESTAMPING_RX_HARDWARE | SOF_TIMESTAMPING_RAW_HARDWARE,
            "Interface " + port + ": failed to turn on receive times"
        ))
        return {nullptr, err};
    if (const auto err = set_option(
            fd,
            this->calls,
            SOL_SOCKET,
            SO_RXQ_OVFL,
            1,
            "Interface " + port + ": failed to turn on the count of dropped frames"
        ))
        return {nullptr, err};
    sockaddr_can addr{};
    addr.can_family = AF_CAN;
    addr.can_ifindex = l.index;
    if (this->calls
            .bind(fd.get(), reinterpret_cast<const sockaddr *>(&addr), sizeof(addr)) <
        0) {
        if (errno == ENODEV) return {nullptr, check(std::nullopt, props)};
        return {
            nullptr,
            os(transport::CRITICAL_ERROR, "Interface " + port + ": failed to bind")
        };
    }
    return {
        std::make_unique<Socket>(std::move(fd), props, this->calls, l, this->setups),
        x::errors::NIL,
    };
}
}
