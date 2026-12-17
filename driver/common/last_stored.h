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
#include <memory>
#include <optional>
#include <tuple>
#include <utility>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

namespace driver::common {
/// @brief reads the last timestamp stored in an index channel.
/// @param index the key of the index channel.
/// @param canceler ends the read from another thread with x::errors::CANCELLED.
/// @returns the timestamp, or nothing when the channel holds no data, and the error of
/// the read.
inline std::pair<std::optional<x::telem::Timestamp>, x::errors::Error> last_stored(
    const synnax::framer::Client &client,
    const synnax::channel::Key index,
    const std::shared_ptr<freighter::Canceler> &canceler = nullptr
) {
    auto [it, open_err] = client.open_iterator(
        {
            .channels = {index},
            .bounds = {x::telem::TIMESTAMP_MIN, x::telem::TIMESTAMP_MAX},
            .chunk_size = 1,
        },
        canceler
    );
    if (open_err) return {std::nullopt, open_err};
    std::optional<x::telem::Timestamp> last;
    auto [ok, err] = it.seek_le(x::telem::TIMESTAMP_MAX);
    if (ok && !err) std::tie(ok, err) = it.prev();
    if (ok && !err)
        for (const auto &[_, series]: it.value)
            if (!series.empty()) {
                const auto time = series.at<x::telem::Timestamp>(-1);
                last = last.has_value() ? std::max(last.value(), time) : time;
            }
    const auto close_err = it.close();
    if (!err) err = close_err;
    if (err) return {std::nullopt, err};
    return {last, x::errors::NIL};
}
}
