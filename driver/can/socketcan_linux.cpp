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
#include <ctime>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <system_error>
#include <thread>
#include <utility>
#include <vector>

#include <linux/can.h>
#include <linux/can/error.h>
#include <linux/can/netlink.h>
#include <linux/can/raw.h>
#include <linux/netlink.h>
#include <linux/rtnetlink.h>
#include <net/if.h>
#include <net/if_arp.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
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

/// @returns an error of type whose message is context, then the message of code.
x::errors::Error
os(const x::errors::Error &type, const std::string &context, const int code = errno) {
    return transport::error(
        type,
        context,
        std::error_code(code, std::system_category())
    );
}

x::telem::Timestamp time_of(const timespec &ts) {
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

/// @brief sets the CAN settings of l from the IFLA_INFO_DATA attribute data.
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
                l.bus_off = value<std::uint32_t>(a) == CAN_STATE_BUS_OFF;
                break;
            default:
                break;
        }
}

/// @brief sets the kind and the CAN settings of l from the IFLA_LINKINFO attribute
/// info.
void parse_info(rtattr *info, Link &l) {
    auto len = static_cast<int>(RTA_PAYLOAD(info));
    for (auto *a = static_cast<rtattr *>(RTA_DATA(info)); RTA_OK(a, len);
         a = RTA_NEXT(a, len)) {
        if (a->rta_type == IFLA_INFO_KIND)
            l.kind = std::string(static_cast<const char *>(RTA_DATA(a)));
        else if (a->rta_type == IFLA_INFO_DATA)
            parse_can(a, l);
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
    return os(transport::CONFIG_ERROR, port + ": failed to set the filters");
}

/// @brief Socket is a raw SocketCAN socket bound to one interface.
class Socket final : public Port {
    Fd fd;
    synnax::can::bus::Bus props;
    Calls calls;
    alignas(canfd_frame) std::array<std::uint8_t, FD_SIZE> buf{};
    /// @brief dropped is the count of frames that the socket dropped at the last
    /// read.
    std::uint32_t dropped = 0;

    /// @returns the error of the interface after a read or a write failed with code.
    [[nodiscard]] x::errors::Error failed(const std::string &op, const int code) const {
        const auto &port = interface_name(this->props);
        if (code == ENETDOWN)
            return x::errors::Error(transport::UNREACHABLE_ERROR, port + " went down");
        if (code == ENODEV || code == ENXIO) return check(std::nullopt, this->props);
        return os(transport::UNREACHABLE_ERROR, port + ": failed to " + op, code);
    }

public:
    Socket(Fd fd, synnax::can::bus::Bus props, const Calls &calls):
        fd(std::move(fd)), props(std::move(props)), calls(calls) {}

    x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
        batch.frames.clear();
        batch.dropped = 0;
        const auto wait = wait_of(timeout);
        pollfd pfd{.fd = this->fd.get(), .events = POLLIN, .revents = 0};
        const int ready = ::ppoll(&pfd, 1, &wait, nullptr);
        if (ready < 0 && errno != EINTR) return this->failed("wait for a frame", errno);
        if (ready <= 0) return x::errors::NIL;
        while (batch.frames.size() < BATCH_SIZE) {
            iovec iov{.iov_base = this->buf.data(), .iov_len = this->buf.size()};
            alignas(cmsghdr) std::array<
                char,
                CMSG_SPACE(sizeof(timespec)) + CMSG_SPACE(sizeof(std::uint32_t))>
                control{};
            msghdr msg{};
            msg.msg_iov = &iov;
            msg.msg_iovlen = 1;
            msg.msg_control = control.data();
            msg.msg_controllen = control.size();
            const auto size = ::recvmsg(this->fd.get(), &msg, MSG_DONTWAIT);
            if (size < 0) {
                if (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR)
                    return x::errors::NIL;
                return this->failed("read a frame", errno);
            }
            std::uint32_t word = 0;
            std::memcpy(&word, this->buf.data(), sizeof(word));
            if ((word & CAN_ERR_FLAG) != 0) {
                if ((word & CAN_ERR_BUSOFF) != 0) return bus_off(this->props);
                continue;
            }
            auto [f, err] = parse(
                std::span(this->buf.data(), static_cast<std::size_t>(size))
            );
            if (err)
                return x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    interface_name(this->props) + ": " + err.data()
                );
            f.time = x::telem::Timestamp::now();
            for (auto *c = CMSG_FIRSTHDR(&msg); c != nullptr;
                 c = CMSG_NXTHDR(&msg, c)) {
                if (c->cmsg_level != SOL_SOCKET) continue;
                if (c->cmsg_type == SCM_TIMESTAMPNS) {
                    timespec ts{};
                    std::memcpy(&ts, CMSG_DATA(c), sizeof(ts));
                    f.time = time_of(ts);
                } else if (c->cmsg_type == SO_RXQ_OVFL) {
                    std::uint32_t count = 0;
                    std::memcpy(&count, CMSG_DATA(c), sizeof(count));
                    batch.dropped += count - this->dropped;
                    this->dropped = count;
                }
            }
            batch.frames.push_back(f);
        }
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
            if (code != EAGAIN && code != EWOULDBLOCK && code != ENOBUFS)
                return this->failed("send a frame", code);
            const auto left = std::chrono::duration_cast<std::chrono::nanoseconds>(
                deadline - std::chrono::steady_clock::now()
            );
            if (left <= std::chrono::nanoseconds::zero())
                return x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    interface_name(this->props) +
                        " cannot queue more frames. Check that another node on the "
                        "bus acknowledges frames, and that its bitrate matches the "
                        "device."
                );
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

/// @brief sets the int option name of fd at level to 1.
/// @returns the error of the kernel, with context.
x::errors::Error enable(
    const Fd &fd,
    const Calls &calls,
    const int level,
    const int name,
    const std::string &context
) {
    const int on = 1;
    if (calls.setsockopt(fd.get(), level, name, &on, sizeof(on)) == 0)
        return x::errors::NIL;
    return os(transport::CONFIG_ERROR, context);
}
}

std::pair<std::optional<Link>, x::errors::Error> link(const std::string &name) {
    const unsigned index = ::if_nametoindex(name.c_str());
    if (index == 0) {
        if (errno == ENODEV || errno == ENXIO) return {std::nullopt, x::errors::NIL};
        return {std::nullopt, os(transport::CRITICAL_ERROR, "failed to find " + name)};
    }
    const Fd fd(::socket(AF_NETLINK, SOCK_RAW | SOCK_CLOEXEC, NETLINK_ROUTE));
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

Backend::Backend(const Calls &calls): calls(calls) {}

std::pair<std::unique_ptr<Port>, x::errors::Error>
Backend::open(const synnax::can::bus::Bus &props) {
    const auto &port = interface_name(props);
    const auto [l, link_err] = link(port);
    if (link_err) return {nullptr, link_err};
    if (!l.has_value()) return {nullptr, check(std::nullopt, props)};
    if (const auto err = check(l, props)) return {nullptr, err};
    Fd fd(::socket(PF_CAN, SOCK_RAW | SOCK_NONBLOCK | SOCK_CLOEXEC, CAN_RAW));
    if (fd.get() < 0) {
        if (errno == EAFNOSUPPORT || errno == EPROTONOSUPPORT)
            return {
                nullptr,
                x::errors::Error(
                    transport::CONFIG_ERROR,
                    "the kernel of this host has no CAN support. Load it with: "
                    "modprobe can_raw"
                ),
            };
        return {nullptr, os(transport::CRITICAL_ERROR, "failed to open a CAN socket")};
    }
    if (props.fd.has_value())
        if (const auto err = enable(
                fd,
                this->calls,
                SOL_CAN_RAW,
                CAN_RAW_FD_FRAMES,
                port + ": failed to turn on CAN FD frames"
            ))
            return {nullptr, err};
    if (const auto err = enable(
            fd,
            this->calls,
            SOL_CAN_RAW,
            CAN_RAW_RECV_OWN_MSGS,
            port + ": failed to turn on the copies of sent frames"
        ))
        return {nullptr, err};
    if (const auto err = filter_socket(fd, this->calls, port, {}))
        return {nullptr, err};
    const can_err_mask_t errors = CAN_ERR_BUSOFF;
    if (this->calls.setsockopt(
            fd.get(),
            SOL_CAN_RAW,
            CAN_RAW_ERR_FILTER,
            &errors,
            sizeof(errors)
        ) < 0)
        return {
            nullptr,
            os(transport::CONFIG_ERROR, port + ": failed to set the error filter"),
        };
    if (const auto err = enable(
            fd,
            this->calls,
            SOL_SOCKET,
            SO_TIMESTAMPNS,
            port + ": failed to turn on receive times"
        ))
        return {nullptr, err};
    if (const auto err = enable(
            fd,
            this->calls,
            SOL_SOCKET,
            SO_RXQ_OVFL,
            port + ": failed to turn on the count of dropped frames"
        ))
        return {nullptr, err};
    sockaddr_can addr{};
    addr.can_family = AF_CAN;
    addr.can_ifindex = l->index;
    if (this->calls
            .bind(fd.get(), reinterpret_cast<const sockaddr *>(&addr), sizeof(addr)) <
        0) {
        if (errno == ENODEV) return {nullptr, check(std::nullopt, props)};
        return {nullptr, os(transport::CRITICAL_ERROR, port + ": failed to bind")};
    }
    return {
        std::make_unique<Socket>(std::move(fd), props, this->calls),
        x::errors::NIL,
    };
}
}
