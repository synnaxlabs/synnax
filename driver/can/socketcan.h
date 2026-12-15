// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <optional>
#include <string>
#include <utility>

#include <sys/socket.h>
#include <sys/types.h>
#include <unistd.h>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/link.h"
#include "driver/can/port.h"

namespace driver::can::socketcan {
/// @brief returns the state and settings of the network interface name, as rtnetlink
/// reports them to a process with no privilege.
/// @returns nothing when no interface has the name, and transport::CRITICAL_ERROR
/// when the kernel does not answer.
std::pair<std::optional<Link>, x::errors::Error> link(const std::string &name);

/// @brief Calls are the kernel calls that a Backend and its sockets make. Specs replace
/// them to reach failures that a working interface does not give.
struct Calls {
    int (*setsockopt)(int, int, int, const void *, socklen_t) = ::setsockopt;
    int (*bind)(int, const sockaddr *, socklen_t) = ::bind;
    ssize_t (*write)(int, const void *, size_t) = ::write;
};

/// @brief Backend opens a raw SocketCAN socket as the port of a bus. Each read of the
/// port gives the frames of the interface with the times at which the kernel received
/// them, and each write sends one frame. A port with more filters than the kernel takes
/// reads every frame.
class Backend final : public can::Backend {
    Calls calls;

public:
    explicit Backend(const Calls &calls = {});

    /// @brief opens a socket on the interface of bus, after check passes on the
    /// interface. The socket reads frames of the CAN FD size when bus has CAN FD, and
    /// the bus-off errors of the interface.
    /// @returns the errors of check, and transport::CONFIG_ERROR when the kernel has no
    /// CAN support. A read returns transport::UNREACHABLE_ERROR when the interface goes
    /// down, goes bus-off, or is removed.
    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus) override;
};
}
