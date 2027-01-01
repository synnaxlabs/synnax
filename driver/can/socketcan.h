// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <filesystem>
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include <sys/socket.h>
#include <sys/types.h>
#include <unistd.h>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/link.h"
#include "driver/can/port.h"
#include "driver/transport/connection.h"

namespace driver::can::socketcan {
/// @brief returns the state and settings of the network interface name, as rtnetlink
/// reports them to a process with no privilege.
/// @returns nothing when no interface has the name, and transport::CRITICAL_ERROR
/// when the kernel does not answer.
std::pair<std::optional<Link>, x::errors::Error> link(const std::string &name);

/// @brief restarts the controller of the network interface with index: takes the
/// interface down and up with its settings. The sockets of the interface stay bound,
/// each gets one ENETDOWN, and the frames that wait to be sent are lost. It does not
/// use the restart of the CAN netlink API, because gs_usb refuses it and kvaser_usb
/// leaves the controller stopped after it. The kernel lets only a process with
/// CAP_NET_ADMIN do it.
/// @returns 0, or the errno of the kernel, such as EPERM with no privilege. The
/// interface stays down when the adapter does not start again.
int restart(int index);

/// @brief gives the network interface with index the bitrate, the data bitrate, CAN FD,
/// and the listen-only mode of bus, and leaves it down. Other settings keep their
/// values. The kernel lets only a process with CAP_NET_ADMIN do it.
/// @param up true when the interface is up, so that it must go down first.
/// @returns 0, or the errno of the kernel. Some kernels report no error for a mode that
/// the adapter does not support, and an error can leave some of the settings in place.
/// Read the interface again to know its settings.
int configure(int index, bool up, const synnax::can::bus::Bus &bus);

/// @brief brings the network interface with index up.
/// @returns 0, or the errno of the kernel.
int start(int index);

/// @brief lists the CAN network interfaces in the sysfs tree at sys, in the order of
/// their indexes. It gives the product name and the serial number of each interface on
/// a USB adapter.
/// @returns transport::CRITICAL_ERROR when it cannot read the network interfaces.
std::pair<std::vector<Interface>, x::errors::Error>
list(const std::filesystem::path &sys);

/// @brief LINK_PERIOD is how often a port reads the state and the error counters of its
/// interface.
inline constexpr x::telem::TimeSpan LINK_PERIOD = x::telem::SECOND;

/// @brief Calls are the kernel calls that a Backend and its sockets make. Specs replace
/// them to reach failures that a working interface does not give.
struct Calls {
    /// @brief link must be safe for concurrent use.
    std::function<std::pair<std::optional<Link>, x::errors::Error>(const std::string &)>
        link = socketcan::link;
    std::function<int(int)> restart = socketcan::restart;
    std::function<int(int, bool, const synnax::can::bus::Bus &)>
        configure = socketcan::configure;
    std::function<int(int)> start = socketcan::start;
    std::function<ssize_t(int, msghdr *, int)> recvmsg = ::recvmsg;
    transport::Clock now = std::chrono::steady_clock::now;
    std::function<int(int, int, int)> socket = ::socket;
    std::function<int(int, int, int, const void *, socklen_t)>
        setsockopt = ::setsockopt;
    std::function<int(int, int, int, void *, socklen_t *)> getsockopt = ::getsockopt;
    std::function<int(int, const sockaddr *, socklen_t)> bind = ::bind;
    std::function<ssize_t(int, const void *, size_t)> write = ::write;
};

/// @brief Backend opens a raw SocketCAN socket as the port of a bus. Each read of the
/// port gives the frames of the interface with the times at which the kernel received
/// them, and the hardware times of an adapter that has a clock. Each write sends one
/// frame. A port with more filters than the kernel takes reads every frame. The health
/// of a port comes from the error frames of its interface as they arrive, and from
/// rtnetlink each LINK_PERIOD.
class Backend final : public can::Backend {
    Calls calls;
    /// @brief setups is shared with the open ports, because a restart takes an
    /// interface down too.
    std::shared_ptr<Setups> setups = std::make_shared<Setups>();

    /// @brief reads the interface of bus, and sets it up when the Driver may.
    /// @returns the interface, or the error that open gives.
    std::pair<Link, x::errors::Error> prepare(const synnax::can::bus::Bus &bus);

public:
    explicit Backend(Calls calls = {});

    /// @brief lists the CAN network interfaces of the host, up or down, as list does
    /// on /sys.
    Listing list() override;

    /// @brief passes an interface that Setups allows, whatever its settings, since
    /// open sets it up.
    /// @returns the errors of check.
    x::errors::Error verify(const synnax::can::bus::Bus &bus) override;

    /// @brief opens a socket on the interface of bus, after check passes on the
    /// interface. First gives an interface that Setups allows the settings of bus and
    /// brings it up, unless it has them. An interface stays up after its port closes.
    /// The socket reads frames of the CAN FD size when bus has CAN FD.
    /// @returns the errors of check, the errors of refused,
    /// transport::UNREACHABLE_ERROR when the adapter does not start, and
    /// transport::CONFIG_ERROR when the kernel has no CAN support. With no
    /// CAP_NET_ADMIN, the error of check gives the command that sets up the interface.
    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) override;
};
}
