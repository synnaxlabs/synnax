// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <string>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

namespace driver::can {
/// @returns the name of the interface of adapter in a status, such as can0. Two
/// adapters have the same name only when they open the same interface.
std::string describe(const synnax::can::bus::Adapter &adapter);

/// @returns the key of the backend that opens adapter.
const std::string &backend_of(const synnax::can::bus::Adapter &adapter);

/// @returns the error of a port that opens bus with the adapters of another backend:
/// transport::CONFIG_ERROR, which tells the user to pick an interface again.
/// @param opens what the Driver opens on its host, such as SocketCAN interfaces.
x::errors::Error
wrong_backend(const synnax::can::bus::Bus &bus, const std::string &opens);

/// @brief checks that count interfaces of the host are the one of adapter.
/// @returns MISSING_ERROR when count is 0, and transport::CONFIG_ERROR when the Driver
/// cannot tell the interfaces apart.
x::errors::Error
check_found(std::size_t count, const synnax::can::bus::Adapter &adapter);

/// @brief checks that the adapter of bus has the modes that bus uses.
/// @param fd true when the adapter has CAN FD.
/// @param listen_only true when the adapter has a listen-only mode.
/// @returns transport::CONFIG_ERROR naming the mode that the adapter does not have.
x::errors::Error
check_modes(const synnax::can::bus::Bus &bus, bool fd, bool listen_only);

/// @returns the error of an interface that another program does not share:
/// transport::UNREACHABLE_ERROR.
/// @param name the name of the interface, as describe gives it.
x::errors::Error held(const std::string &name);

/// @returns the error of an interface whose controller cannot run the CAN FD data phase
/// at bitrate, in bits/s: transport::CONFIG_ERROR.
/// @param name the name of the interface, as describe gives it.
x::errors::Error
unreachable_data_bitrate(const std::string &name, std::uint32_t bitrate);

/// @returns the error of a port whose send queue stayed full:
/// transport::UNREACHABLE_ERROR, which tells the user what to check.
/// @param name the name of the interface of the port, as describe gives it.
x::errors::Error queue_full(const std::string &name);
}
