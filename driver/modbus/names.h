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

#include "client/cpp/rack/types.gen.h"

namespace driver::modbus {
/// @brief the make the Console and clients write on Modbus server devices.
inline const std::string MAKE = "Modbus";
/// @brief integration name for Modbus.
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_MODBUS;
}
