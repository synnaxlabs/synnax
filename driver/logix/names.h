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

namespace driver::logix {
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_LOGIX;
inline const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";
inline const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";
}
