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
#include <set>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "x/cpp/curve/curve.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"

#include "driver/common/common.h"
#include "driver/common/input.h"

namespace driver::common {
/// @brief turns the readings of the scaled inputs of a task into the values that their
/// channels store. A source fills a scaled input as float64, so the value keeps its
/// precision until the last step.
class Scaler {
    /// @brief the curve of an input and the channel that takes its values.
    struct Scaled {
        x::curve::Curve curve;
        synnax::channel::Channel ch;
    };
    /// @brief holds each input that has a curve, by the key of its channel.
    std::unordered_map<synnax::channel::Key, Scaled> inputs;
    /// @brief names the scaled channels of an integer type.
    std::set<std::string> truncated;
    /// @brief names the channels that did not hold a value since the last reset.
    std::set<std::string> misfits;

    /// @brief returns the name of ch and its data type.
    static std::string label(const synnax::channel::Channel &ch) {
        return ch.name + " (" + ch.data_type.name() + ")";
    }

    /// @brief returns the names in labels after the word "channel" or "channels".
    static std::string list(const std::set<std::string> &labels) {
        return (labels.size() == 1 ? "channel " : "channels ") +
               x::strings::join({labels.begin(), labels.end()}, ", ");
    }

public:
    /// @param inputs the inputs of a task. The scaler skips an input with no curve.
    explicit Scaler(const std::vector<Input> &inputs) {
        for (const auto &in: inputs) {
            if (!in.curve.has_value()) continue;
            this->inputs.emplace(in.ch.key, Scaled{*in.curve, in.ch});
            if (x::telem::truncates(in.read_type(), in.ch.data_type))
                this->truncated.insert(label(in.ch));
        }
    }

    /// @brief forgets the values that did not fit.
    void reset() { this->misfits.clear(); }

    /// @brief replaces each reading of a scaled input in fr by its value on the curve.
    /// @throws std::runtime_error when the source did not fill a scaled input as
    /// float64.
    void scale(const x::telem::Frame &fr) const {
        if (this->inputs.empty()) return;
        for (const auto &[key, series]: fr)
            if (const auto in = this->inputs.find(key); in != this->inputs.end())
                x::curve::evaluate(in->second.curve, series.samples_inplace<double>());
    }

    /// @brief converts each scaled input in fr to the data type of its channel. A value
    /// out of the range of the type is the closest value that the type holds.
    /// @returns true when warning() changed.
    bool convert(const x::telem::Frame &fr) {
        if (this->inputs.empty()) return false;
        bool changed = false;
        for (std::size_t i = 0; i < fr.size(); i++) {
            const auto in = this->inputs.find(fr.channels->at(i));
            if (in == this->inputs.end()) continue;
            const auto &ch = in->second.ch;
            auto &series = fr.series->at(i);
            if (ch.data_type == series.data_type()) continue;
            auto [converted, misfit] = x::telem::saturate(series, ch.data_type);
            series = std::move(converted);
            if (misfit) changed |= this->misfits.insert(label(ch)).second;
        }
        return changed;
    }

    /// @returns the warning of the values that did not fit since the last reset, else
    /// that of the channels that drop the fraction of each value. Empty for neither.
    [[nodiscard]] Warning warning() const {
        if (!this->misfits.empty())
            return {
                .message = "Scaled values do not fit",
                .description = "Some scaled values are out of the range of " +
                               list(this->misfits) +
                               ", so the Driver writes the closest value that fits. "
                               "Check the scale, or use a float64 channel.",
            };
        if (!this->truncated.empty())
            return {
                .message = "Scaled values lose their fraction",
                .description =
                    "The Driver drops the fraction of each scaled value in " +
                    list(this->truncated) + ". To keep it, use a float channel.",
            };
        return {};
    }
};
}
