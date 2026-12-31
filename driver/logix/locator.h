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
#include <utility>

#include "client/cpp/errors/errors.h"
#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"

#include "driver/logix/connection/connection.h"

namespace driver::logix {
/// @brief finds where the controller of a task is, which a user can change in the Core
/// while the task works.
class Locator {
    std::shared_ptr<synnax::Synnax> client;
    synnax::logix::controller::Key key;
    /// @brief where the controller was at the last retrieve.
    std::optional<connection::Config> last;

public:
    Locator(
        std::shared_ptr<synnax::Synnax> client,
        const synnax::logix::controller::Key &key
    ):
        client(std::move(client)), key(key) {}

    /// @brief retrieves the controller from the Core. While the Core is unavailable,
    /// returns where the controller was at the last retrieve.
    /// @returns the error of the retrieve, or a validation error when the Driver cannot
    /// use the address.
    std::pair<connection::Config, x::errors::Error> locate() {
        const auto [controller, err] = this->client->logix.controllers.retrieve(
            this->key
        );
        if (err) {
            if (this->last.has_value() &&
                synnax::errors::classify(err) == synnax::errors::Kind::TRANSIENT)
                return {*this->last, x::errors::NIL};
            return {{}, err};
        }
        auto [config, config_err] = connection::from_controller(controller);
        if (config_err) return {{}, config_err};
        this->last = config;
        return {std::move(config), x::errors::NIL};
    }

    /// @brief makes the next locate() return the error of an unavailable Core.
    void forget() { this->last.reset(); }
};
}
