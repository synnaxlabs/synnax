// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <format>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/scale/scale.h"
#include "x/cpp/curve/inverse.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/spatial/types.gen.h"

#include "driver/common/input.h"
#include "driver/errors/errors.h"

namespace driver::common {
/// @brief an output whose commands go backwards through a scale to its hardware.
struct ScaledOutput {
    /// @brief the channel that the output receives commands from.
    synnax::channel::Channel command;
    /// @brief the key of the scale that turns the signal of the output into the unit of
    /// its commands.
    synnax::scale::Key scale;
    /// @brief the range of the signal of the output, such as 0 to 5 volts.
    x::spatial::ClosedBounds range;
};

/// @brief the inverse of the scale of each output that has one, by command channel.
using Inverses = std::unordered_map<synnax::channel::Key, x::curve::Inverse>;

/// @brief inverts the scale of each output over the range of its signal.
/// @param scales the client that retrieves the scales.
/// @param outputs the outputs of a task that have a scale.
/// @returns driver::errors::CONFIGURATION_ERROR that names the channel, for a scale
/// that does not exist, a channel that does not hold numbers, or a curve that gives one
/// command for two signals in the range.
[[nodiscard]] inline std::pair<Inverses, x::errors::Error> invert_scales(
    const synnax::scale::Client &scales,
    const std::vector<ScaledOutput> &outputs
) {
    std::vector<Input> bound;
    bound.reserve(outputs.size());
    for (const auto &out: outputs)
        bound.push_back({.ch = out.command, .scale = out.scale});
    if (const auto err = bind_curves(scales, bound)) return {Inverses{}, err};
    Inverses inverses;
    for (std::size_t i = 0; i < outputs.size(); i++) {
        const auto &[command, _, range] = outputs[i];
        auto [inverse, err] = x::curve::Inverse::make(
            std::move(bound[i].curve).value(),
            range
        );
        if (err)
            return {
                Inverses{},
                x::errors::Error(
                    errors::CONFIGURATION_ERROR,
                    std::format(
                        "Channel {} cannot use its scale over the range of its output, "
                        "{} to {}: {}. Pick another scale for it.",
                        command.name,
                        range.lower,
                        range.upper,
                        err.data()
                    )
                )
            };
        inverses.emplace(command.key, std::move(inverse));
    }
    return {std::move(inverses), x::errors::NIL};
}

/// @brief refuses a channel that two outputs of a task use.
/// @param channels the client that retrieves the name of the channel.
/// @param key the channel that both outputs use.
/// @param first the name of the output that has the channel, such as its port.
/// @param second the name of the output that the task refuses.
/// @returns the message of the error, for the channel field of second.
[[nodiscard]] inline std::string shared_channel_message(
    const synnax::channel::Client &channels,
    const synnax::channel::Key key,
    const std::string &first,
    const std::string &second
) {
    const auto [ch, err] = channels.retrieve(key);
    return std::format(
        "{} and {} both use {}. Give each its own channel, then deploy the task.",
        first,
        second,
        err ? "one channel" : "channel " + ch.name
    );
}
}
