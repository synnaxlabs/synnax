// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

namespace driver::can {
/// @returns the name of the interface of adapter in a status, such as can0. Two
/// adapters have the same name only when they open the same interface.
std::string describe(const synnax::can::bus::Adapter &adapter);

/// @returns the error of a port that opens bus with the adapters of another backend:
/// transport::CONFIG_ERROR, which tells the user to pick an interface again.
/// @param opens what the Driver opens on its host, such as SocketCAN interfaces.
x::errors::Error
wrong_backend(const synnax::can::bus::Bus &bus, const std::string &opens);

/// @returns the error of a port whose send queue stayed full:
/// transport::UNREACHABLE_ERROR, which tells the user what to check.
/// @param name the name of the interface of the port, as describe gives it.
x::errors::Error queue_full(const std::string &name);
}
