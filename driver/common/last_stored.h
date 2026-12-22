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
#include <cstdint>
#include <memory>
#include <optional>
#include <tuple>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

namespace driver::common {
/// @brief the number of the newest stored samples that last_samples reads: enough to
/// rate a channel by the median of 16 intervals.
constexpr std::int64_t RATE_SAMPLES = 17;

/// @brief reads the newest RATE_SAMPLES stored samples of each channel before end, or
/// fewer when fewer exist. A read can take more samples to keep the samples of one
/// stamp together.
/// @param channels the keys of the channels, at least one.
/// @param canceler ends the read from another thread with x::errors::CANCELLED.
/// @returns a frame of the samples, whose times hold the stamps of each series under
/// its clock, empty when no channel holds any, and the error of the read.
inline std::pair<x::telem::Frame, x::errors::Error> last_samples(
    const synnax::framer::Client &client,
    const std::vector<synnax::channel::Key> &channels,
    const x::telem::Timestamp end,
    const std::shared_ptr<freighter::Canceler> &canceler = nullptr
) {
    auto [it, open_err] = client.open_iterator(
        {
            .channels = channels,
            .bounds = {x::telem::Timestamp(0), end},
            .chunk_size = RATE_SAMPLES,
        },
        canceler
    );
    if (open_err) return {x::telem::Frame(), open_err};
    x::telem::Frame frame;
    auto [ok, err] = it.seek_le(end);
    if (ok && !err) std::tie(ok, err) = it.prev();
    if (ok && !err) frame = std::move(it.value);
    const auto close_err = it.close();
    if (!err) err = close_err;
    if (err) return {x::telem::Frame(), err};
    return {std::move(frame), x::errors::NIL};
}

/// @brief reads the time of the last sample stored in any of the channels.
/// @param channels the keys of the channels, at least one, which can be index channels.
/// @param canceler ends the read from another thread with x::errors::CANCELLED.
/// @returns the timestamp, or nothing when no channel holds data, and the error of the
/// read.
inline std::pair<std::optional<x::telem::Timestamp>, x::errors::Error> last_stored(
    const synnax::framer::Client &client,
    const std::vector<synnax::channel::Key> &channels,
    const std::shared_ptr<freighter::Canceler> &canceler = nullptr
) {
    const auto [frame, err] = last_samples(
        client,
        channels,
        x::telem::TIMESTAMP_MAX,
        canceler
    );
    if (err) return {std::nullopt, err};
    std::optional<x::telem::Timestamp> last;
    const auto take = [&last](const x::telem::Series &times) {
        if (times.empty()) return;
        const auto time = times.at<x::telem::Timestamp>(-1);
        last = last.has_value() ? std::max(last.value(), time) : time;
    };
    // The samples of an index channel are its times.
    for (const auto &[key, series]: frame)
        if (series.clock == key) take(series);
    if (frame.times != nullptr)
        for (const auto &t: *frame.times)
            take(t.series);
    return {last, x::errors::NIL};
}
}
