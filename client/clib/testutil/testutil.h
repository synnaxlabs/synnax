// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>

#include "client/clib/synnax.h"
#include "client/cpp/testutil/testutil.h"

namespace synnax::clib {
/// @brief the code of a C ABI call that succeeded.
constexpr int32_t OK = 0;

/// @brief opens a client through the C ABI to the Core of the test config.
/// @param err the error that the open sets when it fails.
/// @returns the client, or nullptr when the open fails.
inline SynnaxClient *open_test_client(SynnaxError *err) {
    SynnaxClient *client = nullptr;
    const auto cfg = test_client_config();
    synnax_client_open(
        cfg.host.c_str(),
        cfg.port,
        cfg.username.c_str(),
        cfg.password.c_str(),
        nullptr,
        0,
        0,
        0,
        &client,
        err
    );
    return client;
}
}
