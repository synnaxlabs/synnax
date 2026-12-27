// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <optional>
#include <ranges>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/scale/scale.h"
#include "x/cpp/curve/curve.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/errors/errors.h"

namespace driver::common {
/// @brief a channel that a read task fills, and the scale of its readings.
struct Input {
    /// @brief the channel that the task writes.
    synnax::channel::Channel ch;
    /// @brief the key of the scale that turns a reading into a value of the channel, or
    /// nullopt when the channel holds the readings.
    std::optional<synnax::scale::Key> scale;
    /// @brief the curve of scale, set by bind_curves.
    std::optional<x::curve::Curve> curve;

    /// @returns the data type of the series that a source fills for the input: float64
    /// when it has a curve, else the data type of the channel.
    [[nodiscard]] const x::telem::DataType &read_type() const {
        return this->curve.has_value() ? x::telem::FLOAT64_T : this->ch.data_type;
    }
};

/// @returns the channel of each of inputs, in order.
[[nodiscard]] inline std::vector<synnax::channel::Channel>
channels_of(const std::vector<Input> &inputs) {
    std::vector<synnax::channel::Channel> out;
    out.reserve(inputs.size());
    for (const auto &in: inputs)
        out.push_back(in.ch);
    return out;
}

/// @brief sets the curve of each input that names a scale.
/// @param scales the client that retrieves the scales.
/// @param inputs a range of the inputs of a task, with their channels set.
/// @returns driver::errors::CONFIGURATION_ERROR that names the channel, for a scale
/// that does not exist or a channel that does not hold numbers.
template<std::ranges::forward_range Inputs>
[[nodiscard]] x::errors::Error
bind_curves(const synnax::scale::Client &scales, Inputs &&inputs) {
    auto all = std::views::all(std::forward<Inputs>(inputs));
    std::vector<synnax::scale::Key> keys;
    for (const Input &in: all) {
        if (!in.scale.has_value()) continue;
        if (!in.ch.data_type.is_number())
            return x::errors::Error(
                errors::CONFIGURATION_ERROR,
                "Channel " + in.ch.name + " has a scale, but its data type is " +
                    in.ch.data_type.name() +
                    ". Pick a channel that holds numbers, or remove the scale."
            );
        keys.push_back(*in.scale);
    }
    if (keys.empty()) return x::errors::NIL;
    auto [found, err] = scales.retrieve(keys);
    if (err) return err;
    for (Input &in: all) {
        if (!in.scale.has_value()) continue;
        const auto s = std::ranges::find(found, *in.scale, &synnax::scale::Scale::key);
        if (s == found.end())
            return x::errors::Error(
                errors::CONFIGURATION_ERROR,
                "The scale of channel " + in.ch.name +
                    " does not exist. Pick another scale for it."
            );
        in.curve = s->curve;
    }
    return x::errors::NIL;
}
}
