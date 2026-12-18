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
#include <limits>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/types/types.h"

namespace arc::stl::channels {
using Series = x::mem::local_shared<x::telem::Series>;

struct Digest {
    types::ChannelKey key{};
    x::telem::DataType data_type;
    types::ChannelKey index{};
    /// @brief the name of the channel, which errors about it show.
    std::string name;
};

/// @brief the buffered reads of a channel.
struct Read {
    /// @brief the buffered series of the channel, in the order the program ingested
    /// them.
    x::telem::MultiSeries data;
    /// @brief the buffered time series of the clocks that data carries. It is empty
    /// unless ok.
    x::telem::MultiSeries time;
    /// @brief the ingest number of the first series of data. The program numbers the
    /// series of a channel from 0 in the order it ingests them.
    std::uint64_t first = 0;
    /// @brief whether data holds a series and time holds each clock that data carries.
    bool ok = false;
};

class State {
    /// @brief holds the series of a channel that the program read and has not cleared.
    struct Buffer {
        std::vector<Series> series;
        /// @brief counts every series the program ingested for the channel. A reset
        /// keeps it, so an ingest number never repeats.
        std::uint64_t ingested = 0;
    };

    /// @brief holds the sample counts of a channel's body writes and timestamped writes
    /// when a timestamped write arrives after a body write.
    struct Position {
        size_t body;
        size_t stamped;
    };

    /// @brief the timestamp of an index that has none yet. It is below every
    /// timestamp that a program writes.
    static constexpr auto NO_STAMP = x::telem::Timestamp(
        std::numeric_limits<std::int64_t>::min()
    );

    /// @brief holds what flush_into wrote to an index in earlier cycles: next, 1ns
    /// after the last timestamp, and supplied, the last one that the program supplied.
    /// Each is NO_STAMP until the index has one.
    struct LastStamp {
        x::telem::Timestamp supplied = NO_STAMP;
        x::telem::Timestamp next = NO_STAMP;
    };

    std::unordered_map<types::ChannelKey, types::ChannelKey> indexes;
    std::unordered_map<types::ChannelKey, x::telem::DataType> data_types;
    std::unordered_map<types::ChannelKey, std::string> names;
    std::unordered_map<types::ChannelKey, Buffer> reads;
    /// @brief holds this cycle's samples, except the writes that unstamped holds.
    std::unordered_map<types::ChannelKey, Series> writes;
    /// @brief holds body writes to indexed channels, and every write to an index,
    /// until flush_into stamps them.
    std::unordered_map<types::ChannelKey, Series> unstamped;
    /// @brief records where body writes fall among each channel's timestamped writes.
    std::unordered_map<types::ChannelKey, std::vector<Position>> positions;
    std::vector<types::ChannelKey> active_write_keys;
    /// @brief holds the last timestamp of each index.
    std::unordered_map<types::ChannelKey, LastStamp> last_stamps;
    /// @brief the last timestamp that the clock of this cycle gave to a node.
    x::telem::Timestamp reserved = x::telem::Timestamp(0);
    /// @brief counts the channels that wrote to each index this cycle.
    std::unordered_map<types::ChannelKey, size_t> writers;
    /// @brief the first body write error since the last take_write_error.
    x::errors::Error write_err;

    /// @brief returns data in the data type of the channel of key.
    [[nodiscard]] std::pair<Series, x::errors::Error>
    convert(types::ChannelKey key, const Series &data) const;

    /// @brief returns the index of key, or zero when key has none or is an index.
    [[nodiscard]] types::ChannelKey index_of(types::ChannelKey key) const;

    /// @brief returns the buffers that body writes to key go into. Writes to an index
    /// or an indexed channel wait in unstamped until flush_into stamps them.
    std::unordered_map<types::ChannelKey, Series> &body_writes(types::ChannelKey key);

    /// @brief records key as written this cycle, unless it already is.
    void activate(types::ChannelKey key);

    /// @brief records how many body writes to key came before a timestamped write.
    void mark_position(types::ChannelKey key, types::ChannelKey idx);

    /// @brief returns the order the program wrote a channel's samples in. Indexes below
    /// stamped are timestamped samples, and the rest are body writes.
    static std::vector<size_t>
    write_order(size_t stamped, size_t body, const std::vector<Position> &positions);

    /// @brief appends data to the buffer for key in bufs.
    void append_write(
        std::unordered_map<types::ChannelKey, Series> &bufs,
        types::ChannelKey key,
        const Series &data
    );

    template<typename T>
    void append_fixed_sample(types::ChannelKey key, x::telem::DataType dt, T value) {
        auto &buf = this->body_writes(key)[key];
        if (buf == nullptr || buf->empty()) this->activate(key);
        if (buf == nullptr) {
            buf = x::mem::make_local_shared<x::telem::Series>(dt, 1);
        } else if (buf->data_type() != dt) {
            buf = x::mem::make_local_shared<x::telem::Series>(dt, 1);
            buf->write(value);
            return;
        } else if (buf->cap() < buf->size() + 1) {
            const auto grown_cap = std::max(buf->size() + 1, buf->cap() * 2 + 1);
            auto grown = x::mem::make_local_shared<x::telem::Series>(dt, grown_cap);
            grown->write(*buf);
            grown->time_range = buf->time_range;
            grown->alignment = buf->alignment;
            buf = std::move(grown);
        }
        buf->write(value);
    }

    /// @brief buffers data for key and time for idx. Channels that share idx write the
    /// same samples of it. Where the samples of key meet samples of idx that another
    /// channel wrote this cycle, idx keeps the later of the two timestamps, or the
    /// timestamp of time when named.
    void stamp_write(
        types::ChannelKey key,
        types::ChannelKey idx,
        const Series &data,
        const Series &time,
        bool named
    );

    /// @brief gives the timestamps that the program wrote to an index by name this
    /// cycle to the body writes of each channel on the index, when they are as many.
    /// When no channel takes them, they replace the timestamps of the index's other
    /// writes, when they are as many, or else follow them.
    void stamp_named();

    /// @brief gives every sample written this cycle a timestamp and returns the
    /// highest timestamp it synthesized.
    x::telem::Timestamp stamp_indexes(x::telem::Timestamp now);

    /// @brief gives the body writes of key a timestamp and puts all of its samples in
    /// time order.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp
    stamp_alone(types::ChannelKey key, types::ChannelKey idx, x::telem::Timestamp now);

    /// @brief appends key's body writes to its timestamped samples. When the shared
    /// index has no timestamps yet, stamps one per sample of key, starting at the
    /// later of now and 1ns after the last timestamp of the index.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp
    stamp_group(types::ChannelKey key, types::ChannelKey idx, x::telem::Timestamp now);

    /// @brief moves each timestamp written to idx this cycle that is not after the last
    /// one to 1ns after it, unless the program supplied it and it is below the last one
    /// that the program supplied. The first one is checked against the last timestamp
    /// of idx.
    /// @param made the timestamp that the body writes to idx got this cycle, or
    /// NO_STAMP when they got none.
    /// @param now the time of the cycle. A timestamp equal to made, or one that the
    /// clock of this cycle gave to a node, does not count as supplied.
    /// @returns the last timestamp it moved that the program did not supply, or zero
    /// when there is none.
    x::telem::Timestamp break_ties(
        types::ChannelKey idx,
        x::telem::Timestamp made,
        x::telem::Timestamp now
    );

public:
    /// @brief buffers value, a sample of dt, as a body write to key, converted to the
    /// data type of the channel. It drops a value that does not convert, and
    /// take_write_error returns the error of the first one.
    template<typename T>
    void write_channel_typed(types::ChannelKey key, x::telem::DataType dt, T value) {
        if (const auto it = this->data_types.find(key);
            it != this->data_types.end() && it->second == dt) {
            this->append_fixed_sample(key, dt, value);
            return;
        }
        this->write_value(key, x::mem::make_local_shared<x::telem::Series>(value, dt));
    }

    explicit State(const std::vector<Digest> &digests);

    State() = default;

    void ingest(const x::telem::Frame &frame);

    std::pair<x::telem::MultiSeries, bool> read_value(types::ChannelKey key);

    /// @brief buffers data with the timestamps in time, as a sink does, with data
    /// converted to the data type of the channel.
    /// @returns an x::telem::CONVERSION_ERROR that names the channel, and buffers
    /// nothing, when data does not convert.
    [[nodiscard]] x::errors::Error
    write_value(types::ChannelKey key, const Series &data, const Series &time);

    /// @brief buffers data without timestamps, as a body write does, converted to the
    /// data type of the channel. flush_into stamps it when the channel has an index.
    /// It drops data that does not convert, and take_write_error returns the error of
    /// the first such write.
    void write_value(types::ChannelKey key, const Series &data);

    /// @brief returns and clears the error of the first body write that did not
    /// convert to its channel's data type, or nil when every write converted.
    [[nodiscard]] x::errors::Error take_write_error();

    /// @brief returns the channel of key as errors name it: "channel <name> (<key>)",
    /// or "channel <key>" when no digest names it.
    [[nodiscard]] std::string channel_text(types::ChannelKey key) const;

    void write_channel_u8(types::ChannelKey key, uint8_t value);
    void write_channel_u16(types::ChannelKey key, uint16_t value);
    void write_channel_u32(types::ChannelKey key, uint32_t value);
    void write_channel_u64(types::ChannelKey key, uint64_t value);
    void write_channel_i8(types::ChannelKey key, int8_t value);
    void write_channel_i16(types::ChannelKey key, int16_t value);
    void write_channel_i32(types::ChannelKey key, int32_t value);
    void write_channel_i64(types::ChannelKey key, int64_t value);
    void write_channel_f32(types::ChannelKey key, float value);
    void write_channel_f64(types::ChannelKey key, double value);
    void write_channel_bool(types::ChannelKey key, bool value);

    /// @brief returns the buffered reads of key. Its data and first hold what key has
    /// buffered even when a clock of the data has no buffered time.
    Read read_series(types::ChannelKey key);

    /// @brief buffers data and time as write_value does, and returns its error.
    [[nodiscard]] x::errors::Error
    write_series(types::ChannelKey key, const Series &data, const Series &time);

    /// @brief sets the last timestamp that the clock of this cycle gave to a node, or
    /// zero when it gave none. Call it after each scheduler cycle, before flush_into.
    /// flush_into does not count the timestamps from now through last as supplied.
    void set_reserved(const x::telem::Timestamp last) { this->reserved = last; }

    /// @brief flushes read and write state directly into the provided frame, avoiding
    /// intermediate allocations. A channel alone on its index gets its samples in time
    /// order, and samples with equal timestamps keep the order the program wrote them
    /// in. Its body writes take the later of now and 1ns after the last timestamp of
    /// the index. Channels that share an index are stamped from that same time, and
    /// only when none of them supplied timestamps. A timestamp that is not after the
    /// last one, in this cycle or a later one, moves to 1ns after it, unless the
    /// program supplied it and it is below the last one that the program supplied.
    /// @returns the highest timestamp it synthesized, so the caller's clock can resume
    /// above it. Zero when nothing was synthesized.
    x::telem::Timestamp flush_into(x::telem::Frame &out, x::telem::Timestamp now);

    void reset();
};

}
