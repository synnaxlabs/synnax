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
#include <ranges>
#include <string>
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
/// @brief returns the stamps of the samples of series, a series of channel in frame, or
/// nothing when frame holds no stamp for one of them. They are in the time of the clock
/// of series that holds its alignments. A series that is its own clock holds its own
/// stamps, as an old time channel does. frame comes from the Core, as a frame of the
/// bus names no clock.
inline std::optional<x::telem::Series> stamps_of(
    const x::telem::Frame &frame,
    const synnax::channel::Key channel,
    const x::telem::Series &series
) {
    const auto lower = series.alignment.uint64();
    const x::telem::Series *time = series.clock == channel ? &series : nullptr;
    if (time == nullptr && frame.times != nullptr)
        for (const auto &[_, t]: *frame.times) {
            const auto t_lower = t.alignment.uint64();
            if (t.clock != series.clock || t_lower > lower ||
                lower + series.size() > t_lower + t.size())
                continue;
            time = &t;
            break;
        }
    if (time == nullptr) return std::nullopt;
    std::optional<x::telem::Series> out(
        std::in_place,
        x::telem::TIMESTAMP_T,
        series.size()
    );
    const auto from = lower - time->alignment.uint64();
    for (size_t i = 0; i < series.size(); i++)
        out->write(time->at<x::telem::Timestamp>(static_cast<int>(from + i)));
    out->alignment = series.alignment;
    out->clock = series.clock;
    return out;
}

/// @brief reads the time of the last sample stored in any of the channels.
/// @param channels the keys of the channels, at least one.
/// @param canceler ends the read from another thread with x::errors::CANCELLED.
/// @returns the timestamp, or nothing when no channel holds data, and the error of the
/// read.
inline std::pair<std::optional<x::telem::Timestamp>, x::errors::Error> last_stored(
    const synnax::framer::Client &client,
    const std::vector<synnax::channel::Key> &channels,
    const std::shared_ptr<freighter::Canceler> &canceler = nullptr
) {
    auto [it, open_err] = client.open_iterator(
        {
            .channels = channels,
            .bounds = {x::telem::Timestamp(0), x::telem::TIMESTAMP_MAX},
            .chunk_size = 1,
        },
        canceler
    );
    if (open_err) return {std::nullopt, open_err};
    std::optional<x::telem::Timestamp> last;
    auto [ok, err] = it.seek_le(x::telem::TIMESTAMP_MAX);
    if (ok && !err) std::tie(ok, err) = it.prev();
    if (ok && !err)
        for (const auto &[key, series]: it.value) {
            if (series.empty()) continue;
            const auto stamps = stamps_of(it.value, key, series);
            if (!stamps.has_value()) continue;
            const auto time = stamps->at<x::telem::Timestamp>(-1);
            last = last.has_value() ? std::max(last.value(), time) : time;
        }
    const auto close_err = it.close();
    if (!err) err = close_err;
    if (err) return {std::nullopt, err};
    return {last, x::errors::NIL};
}

/// @brief returns the last sample of series, with its alignment and clock. series must
/// not be empty.
inline x::telem::Series last_of(const x::telem::Series &series) {
    const auto &type = series.data_type();
    const auto last = series.size() - 1;
    auto out = type.is_variable() ? x::telem::Series(series.at<std::string>(-1), type)
                                  : x::telem::Series(type, 1);
    if (!type.is_variable())
        out.write(
            reinterpret_cast<const std::uint8_t *>(series.data()) +
                last * type.density(),
            1
        );
    out.alignment = series.alignment + x::telem::Alignment(last);
    out.clock = series.clock;
    return out;
}

/// @brief returns a frame of only the last sample of channel in frame, and its stamp,
/// when that stamp is at or before at, and nothing otherwise. Of several samples with
/// one stamp, which data from an old release can hold, it gives the last.
inline std::optional<x::telem::Frame> last_before(
    const x::telem::Frame &frame,
    const synnax::channel::Key channel,
    const x::telem::Timestamp at
) {
    const x::telem::Series *newest = nullptr;
    for (const auto &[_, s]: frame)
        if (!s.empty()) newest = &s;
    if (newest == nullptr) return std::nullopt;
    const auto stamps = stamps_of(frame, channel, *newest);
    if (!stamps.has_value() || stamps->at<x::telem::Timestamp>(-1) > at)
        return std::nullopt;
    x::telem::Frame out(channel, last_of(*newest));
    out.times = std::make_unique<std::vector<x::telem::GroupTime>>();
    out.times->push_back({.series = last_of(*stamps)});
    return out;
}

/// @brief the most samples, and the most bytes of them, past which samples_from reads
/// no older ones.
constexpr size_t MOST_SAMPLES = 1 << 16;
constexpr size_t MOST_SAMPLE_BYTES = MOST_SAMPLES << 10;

/// @brief reads the newest stored samples of a channel at or before at, and each later
/// one, of those before the stamp before. It can also return samples before those. It
/// reads back from before, and stops at MOST_SAMPLES or MOST_SAMPLE_BYTES.
/// @param channel the key of the channel.
/// @param type the data type of the channel.
/// @param count the number of samples to read at or before at, at least 1.
/// @param units the unit to get the samples in, or none for the unit that the channel
/// has now.
/// @returns a frame of the samples in the order of their stamps, which stamps_of gives,
/// empty when the channel holds none, and the error of the read.
inline std::pair<x::telem::Frame, x::errors::Error> samples_from(
    const synnax::framer::Client &client,
    const synnax::channel::Key channel,
    const x::telem::DataType &type,
    const x::telem::Timestamp at,
    const x::telem::Timestamp before = x::telem::TIMESTAMP_MAX,
    const size_t count = 1,
    synnax::framer::Units units = {}
) {
    auto [it, open_err] = client.open_iterator({
        .channels = {channel},
        .bounds = {x::telem::Timestamp(0), before},
        // A gRPC message holds at most 4 MiB, and one text can be long.
        .chunk_size = type.is_variable() ? 1 : 1024,
        .units = std::move(units),
    });
    if (open_err) return {x::telem::Frame(), open_err};
    std::vector<x::telem::Frame> steps;
    size_t samples = 0;
    size_t bytes = 0;
    size_t reached = 0;
    auto [ok, err] = it.seek_le(before);
    while (ok && !err && reached < count && samples < MOST_SAMPLES &&
           bytes < MOST_SAMPLE_BYTES) {
        std::tie(ok, err) = it.prev();
        if (!ok || err) break;
        for (const auto &[_, s]: it.value) {
            if (s.empty()) continue;
            samples += s.size();
            bytes += s.byte_size();
            const auto stamps = stamps_of(it.value, channel, s);
            if (!stamps.has_value()) {
                reached = count;
                continue;
            }
            for (size_t i = 0; i < stamps->size() && reached < count; i++) {
                if (stamps->at<x::telem::Timestamp>(static_cast<int>(i)) > at) break;
                reached++;
            }
        }
        if (steps.empty() && count == 1)
            if (auto last = last_before(it.value, channel, at); last.has_value())
                it.value = std::move(*last);
        steps.push_back(std::move(it.value));
    }
    const auto close_err = it.close();
    if (!err) err = close_err;
    if (err) return {x::telem::Frame(), err};
    x::telem::Frame out;
    out.times = std::make_unique<std::vector<x::telem::GroupTime>>();
    for (auto &step: std::views::reverse(steps)) {
        for (const auto &[key, s]: step)
            out.emplace(key, std::move(s));
        if (step.times == nullptr) continue;
        for (auto &t: *step.times)
            out.times->push_back(std::move(t));
    }
    return {std::move(out), x::errors::NIL};
}
}
