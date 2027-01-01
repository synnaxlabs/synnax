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
#include <set>
#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/scale/scale.h"
#include "client/cpp/scale/types.gen.h"
#include "x/cpp/curve/curve.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"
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
    /// @brief where the task saves the readings, or nullopt when it does not.
    std::optional<synnax::scale::RawReadings> raw;
    /// @brief all the settings that change what a reading holds, such as the port and
    /// its range. The tare of the input ends when one of them changes.
    x::json::json settings;
    /// @brief the curve of scale, set by bind_curves.
    std::optional<x::curve::Curve> curve;
    /// @brief the channel of raw, set by bind_raw_channels.
    std::optional<synnax::channel::Channel> raw_ch;

    /// @returns the data type of the series that a source fills for the input: float64
    /// when it has a curve, else the data type of the channel.
    [[nodiscard]] const x::telem::DataType &read_type() const {
        return this->curve.has_value() ? x::telem::FLOAT64_T : this->ch.data_type;
    }
};

/// @returns the settings of an input from its entry in the config of a task: the entry
/// without the fields that leave its readings as they are, such as its name.
[[nodiscard]] inline x::json::json reading_settings(x::json::json entry) {
    for (const auto *field: {"key", "name", "disabled", "channel", "scale", "raw"})
        entry.erase(field);
    return entry;
}

/// @brief does the same for an entry that does not name its device.
/// @param device the key of the device that the task reads.
[[nodiscard]] inline x::json::json
reading_settings(x::json::json entry, const std::string &device) {
    auto out = reading_settings(std::move(entry));
    out["device"] = device;
    return out;
}

/// @returns the channel of each of inputs, in order.
[[nodiscard]] inline std::vector<synnax::channel::Channel>
channels_of(const std::vector<Input> &inputs) {
    std::vector<synnax::channel::Channel> out;
    out.reserve(inputs.size());
    for (const auto &in: inputs)
        out.push_back(in.ch);
    return out;
}

/// @returns the name of ch and its data type, for a message.
[[nodiscard]] inline std::string typed_name(const synnax::channel::Channel &ch) {
    return synnax::channel::display_name(ch) + " (" + ch.data_type.name() + ")";
}

/// @returns names after the word "channel" or "channels", for a message.
[[nodiscard]] inline std::string list_channels(const std::set<std::string> &names) {
    return (names.size() == 1 ? "channel " : "channels ") +
           x::strings::join({names.begin(), names.end()}, ", ");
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
                "Channel " + synnax::channel::display_name(in.ch) +
                    " has a scale, but its data type is " + in.ch.data_type.name() +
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
                "The scale of channel " + synnax::channel::display_name(in.ch) +
                    " does not exist. Pick another scale for it."
            );
        in.curve = s->curve;
    }
    return x::errors::NIL;
}

/// @brief retrieves the channel of each input that saves its readings and gives it to
/// the input. Sends no request when no input does.
/// @param channels the client to retrieve with.
/// @param inputs all the inputs of the task, each with its channel set.
/// @returns a CONFIGURATION_ERROR for an input whose channel for readings is not set,
/// cannot hold the readings, or is one that the task also writes something else to.
template<std::ranges::forward_range Inputs>
[[nodiscard]] x::errors::Error
bind_raw_channels(const synnax::channel::Client &channels, Inputs &&inputs) {
    auto all = std::views::all(std::forward<Inputs>(inputs));
    const auto refuse = [](const std::string &message) {
        return x::errors::Error(errors::CONFIGURATION_ERROR, message);
    };
    std::vector<synnax::channel::Key> keys;
    std::unordered_set<synnax::channel::Key> written;
    for (const Input &in: all) {
        written.insert(in.ch.key);
        if (!in.raw.has_value()) continue;
        if (!in.read_type().is_number())
            return refuse(
                "Channel " + synnax::channel::display_name(in.ch) +
                " saves its raw readings, but its data type "
                "is " +
                in.ch.data_type.name() +
                ". Turn raw readings off: only numbers have them."
            );
        if (in.raw->channel == 0)
            return refuse(
                "Channel " + synnax::channel::display_name(in.ch) +
                " saves its raw readings, but has no channel for them. Set one, or "
                "turn raw readings off."
            );
        keys.push_back(in.raw->channel);
    }
    if (keys.empty()) return x::errors::NIL;
    auto [found, err] = channels.retrieve(keys);
    if (err) return err;
    auto next = found.begin();
    for (Input &in: all) {
        if (!in.raw.has_value()) continue;
        auto &raw = *next++;
        const auto prefix = "Channel " + synnax::channel::display_name(raw) +
                            " cannot take the raw readings of " +
                            synnax::channel::display_name(in.ch) + ": ";
        if (!written.insert(raw.key).second)
            return refuse(
                prefix + "the task already writes to it. Pick another channel."
            );
        const auto &dt = raw.data_type;
        if (dt != in.read_type() && dt != x::telem::FLOAT32_T &&
            dt != x::telem::FLOAT64_T)
            return refuse(
                prefix + "its data type is " + dt.name() + ". Pick a float64 channel."
            );
        if (in.ch.is_virtual && !raw.is_virtual)
            return refuse(
                prefix + "it stores its samples, but " +
                synnax::channel::display_name(in.ch) +
                " is virtual, so they have no time. Pick a virtual channel."
            );
        in.raw_ch = std::move(raw);
    }
    return x::errors::NIL;
}

/// @brief gives each input the curve of its scale and the channel of its readings.
/// @returns the errors of bind_curves and bind_raw_channels.
template<std::ranges::forward_range Inputs>
[[nodiscard]] x::errors::Error bind_inputs(
    const synnax::channel::Client &channels,
    const synnax::scale::Client &scales,
    Inputs &&inputs
) {
    auto all = std::views::all(std::forward<Inputs>(inputs));
    if (const auto err = bind_curves(scales, all)) return err;
    return bind_raw_channels(channels, all);
}
}
