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
#include <memory>

#include "client/clib/synnax.h"
#include "client/cpp/testutil/testutil.h"

namespace synnax::clib {
/// @brief the code of a C ABI call that succeeded.
constexpr int32_t OK = SYNNAX_CODE_OK;

/// @brief owns options for synnax_client_open and frees them on destruction.
using Options = std::unique_ptr<SynnaxOptions, decltype(&synnax_options_free)>;

/// @brief allocates options with every option at its default.
inline Options new_options() {
    return {synnax_options_new(), &synnax_options_free};
}

/// @brief owns options for synnax_writer_open and frees them on destruction.
using WriterOptions = std::
    unique_ptr<SynnaxWriterOptions, decltype(&synnax_writer_options_free)>;

/// @brief allocates writer options with every option at its default.
inline WriterOptions new_writer_options() {
    return {synnax_writer_options_new(), &synnax_writer_options_free};
}

/// @brief allocates options for the Core and the credentials of the test config.
inline Options new_test_options() {
    auto options = new_options();
    const auto cfg = test_client_config();
    synnax_options_set_host(options.get(), cfg.host.c_str(), nullptr);
    synnax_options_set_port(options.get(), cfg.port, nullptr);
    synnax_options_set_username(options.get(), cfg.username.c_str(), nullptr);
    synnax_options_set_password(options.get(), cfg.password.c_str(), nullptr);
    synnax_options_set_insecure(options.get(), cfg.insecure.value_or(false), nullptr);
    return options;
}

/// @brief opens a client through the C ABI to the Core of the test config.
/// @param err the error that the open sets when it fails.
/// @returns the client, or nullptr when the open fails.
inline SynnaxClient *open_test_client(SynnaxError *err) {
    SynnaxClient *client = nullptr;
    synnax_client_open(new_test_options().get(), &client, err);
    return client;
}
}
