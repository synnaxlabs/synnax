// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "x/cpp/errors/errors.h"

#include "driver/errors/errors.h"

namespace driver::logix::errors {
inline const x::errors::Error CRITICAL_ERROR = driver::errors::CRITICAL_HARDWARE_ERROR
                                                   .sub("logix");
inline const x::errors::Error TEMPORARY_ERROR = driver::errors::TEMPORARY_HARDWARE_ERROR
                                                    .sub("logix");
/// @brief the controller does not answer, or the connection to it broke.
inline const x::errors::Error UNREACHABLE = TEMPORARY_ERROR.sub("unreachable");
/// @brief a device at the address answers, but no controller is at the end of the path.
inline const x::errors::Error BAD_PATH = TEMPORARY_ERROR.sub("bad_path");
/// @brief the controller refused a request for one tag, or the Driver does not support
/// the tag. The connection works.
inline const x::errors::Error REFUSED = CRITICAL_ERROR.sub("refused");
/// @brief the type of a tag on the controller is not the one it had at its first read.
inline const x::errors::Error TYPE_CHANGED = REFUSED.sub("type_changed");
}
