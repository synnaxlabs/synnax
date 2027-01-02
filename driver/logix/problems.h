// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"

namespace driver::logix {
/// @brief the tags that a task could not read or write at one time, reported as one
/// task warning.
class Problems {
    /// @brief the most problems that a warning describes, so that a task with
    /// thousands of missing tags still has a warning that a person can read.
    static constexpr std::size_t MAX_DESCRIBED = 10;
    std::vector<std::string> described;
    std::size_t count = 0;

public:
    /// @param channel the name of the channel that the tag is bound to.
    /// @param err an error whose text reads after the name of the tag.
    void
    add(const std::string &channel,
        const std::string &tag,
        const x::errors::Error &err) {
        this->count++;
        if (this->described.size() < MAX_DESCRIBED)
            this->described.push_back(
                "Channel " + channel + " (" + tag + "): " + common::error_sentence(err)
            );
    }

    /// @returns a warning with the message, or an empty one when there is no problem.
    [[nodiscard]] common::Warning warning(std::string message) const {
        if (this->count == 0) return {};
        auto description = x::strings::join(this->described, " ");
        if (const auto more = this->count - this->described.size(); more == 1)
            description += " 1 more channel has a problem.";
        else if (more > 1)
            description += " " + std::to_string(more) + " more channels have problems.";
        return {.message = std::move(message), .description = std::move(description)};
    }
};
}
