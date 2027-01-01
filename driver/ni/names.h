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

namespace driver::ni {
inline const std::string MAKE = "NI";
inline const std::string INTEGRATION_NAME = ::synnax::rack::INTEGRATION_NI;
inline const std::string SCAN_TASK_TYPE = "ni_scanner";
inline const std::string ANALOG_READ_TASK_TYPE = "ni_analog_read";
inline const std::string ANALOG_WRITE_TASK_TYPE = "ni_analog_write";
inline const std::string COUNTER_READ_TASK_TYPE = "ni_counter_read";
inline const std::string DIGITAL_READ_TASK_TYPE = "ni_digital_read";
inline const std::string DIGITAL_WRITE_TASK_TYPE = "ni_digital_write";
inline const std::string SCAN_LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task] ";
}
