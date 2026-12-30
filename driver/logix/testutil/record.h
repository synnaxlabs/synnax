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
#include <utility>

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"

#include "driver/logix/testutil/controller.h"

namespace driver::logix::testutil {
/// @brief creates a rack that runs Logix. The Core refuses a controller on any other.
inline std::pair<synnax::rack::Rack, x::errors::Error>
create_rack(const synnax::Synnax &client, const std::string &name) {
    synnax::rack::Rack rack{
        .name = name,
        .integrations = {synnax::rack::INTEGRATION_LOGIX},
    };
    const auto err = client.racks.create(rack);
    return {std::move(rack), err};
}

/// @brief creates the record of a simulated controller in the Core.
inline std::pair<synnax::logix::controller::Controller, x::errors::Error> create_record(
    const synnax::Synnax &client,
    const synnax::rack::Key rack,
    const Controller &controller,
    const std::string &path = "1,0"
) {
    synnax::logix::controller::Controller record;
    record.rack = rack;
    record.name = make_unique_name("simulated");
    record.address = {.host = "127.0.0.1", .port = controller.port()};
    record.path = path;
    const auto err = client.logix.controllers.create(record);
    return {std::move(record), err};
}
}
