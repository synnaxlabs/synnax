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

#include "client/cpp/auth/renewer/renewer.h"

#include "driver/rack/status/status.h"

namespace driver::rack::key {
/// @brief returns an observer that raises each problem with the Driver's API key on
/// alert, which the rack status reports, and clears it when the key is renewed.
synnax::auth::renewer::Observe raise_on(std::shared_ptr<status::Alert> alert);
}
