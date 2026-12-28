// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cmath>
#include <mutex>
#include <optional>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

namespace driver::common {
/// @brief subtracts from each channel the average of its samples in the first frame
/// after its tare.
class Tare {
    std::unordered_map<synnax::channel::Key, double> tare_values;
    std::unordered_map<synnax::channel::Key, synnax::channel::Channel> tare_channels;
    std::unordered_set<synnax::channel::Key> channels_to_tare;
    std::mutex mutex;

    /// @returns the average of the finite samples of series, or nullopt when it has
    /// none.
    static std::optional<double> finite_avg(const x::telem::Series &series) {
        if (series.empty()) return std::nullopt;
        const auto &dt = series.data_type();
        if (dt == x::telem::FLOAT64_T) return finite_avg(series.values<double>());
        if (dt == x::telem::FLOAT32_T) return finite_avg(series.values<float>());
        return series.avg<double>();
    }

    template<typename T>
    static std::optional<double> finite_avg(const std::vector<T> &values) {
        double sum = 0;
        size_t count = 0;
        for (const T v: values) {
            if (!std::isfinite(v)) continue;
            sum += v;
            count++;
        }
        if (count == 0) return std::nullopt;
        return sum / static_cast<double>(count);
    }

public:
    /// @brief creates a tare over the numeric channels in channels. A tare request
    /// that names any other channel fails validation.
    explicit Tare(const std::vector<synnax::channel::Channel> &channels) {
        for (const auto &ch: channels)
            if (ch.data_type.is_number()) this->tare_channels.emplace(ch.key, ch);
    }

    x::errors::Error tare(x::json::json::object_t &arg) {
        x::json::Parser parser(arg);
        const auto channels = parser.field<std::vector<synnax::channel::Key>>(
            "keys",
            std::vector<synnax::channel::Key>{}
        );
        if (parser.error()) return parser.error();

        std::lock_guard lock(mutex);
        if (channels.empty()) {
            for (const auto &[key, _]: tare_channels)
                channels_to_tare.insert(key);
            return x::errors::NIL;
        }

        for (const auto &key: channels) {
            if (tare_channels.contains(key)) continue;
            parser.field_err(
                "keys",
                "Channel " + std::to_string(key) +
                    " is not a configured channel to tare."
            );
            return parser.error();
        }
        channels_to_tare.insert(channels.begin(), channels.end());
        return x::errors::NIL;
    }

    /// @brief takes the tares that wait for a frame from frame, then subtracts the tare
    /// of each channel in frame.
    void transform(const x::telem::Frame &frame) {
        std::lock_guard lock(mutex);
        if (!channels_to_tare.empty())
            for (const auto &[ch_key, series]: frame) {
                if (!channels_to_tare.contains(ch_key)) continue;
                const auto avg = finite_avg(series);
                if (!avg.has_value()) continue;
                channels_to_tare.erase(ch_key);
                tare_values[ch_key] = *avg;
            }

        for (const auto &[ch_key, series]: frame) {
            auto tare_it = tare_values.find(ch_key);
            if (tare_it == tare_values.end()) continue;
            series.sub_inplace(tare_it->second);
        }
    }
};
}
