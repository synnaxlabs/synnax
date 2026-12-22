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
#include <functional>
#include <limits>
#include <optional>
#include <set>
#include <string>
#include <unordered_map>
#include <unordered_set>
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
    /// @brief whether the Core stores no samples of the channel.
    bool is_virtual = false;
    /// @brief the name of the channel, which errors about it show.
    std::string name;
};

/// @brief a set of outputs that share one time series.
struct Group {
    /// @brief the keys of the outputs of the group, in ascending order.
    std::vector<types::ChannelKey> channels;
    /// @brief the key that the time of the group goes under: the index of the outputs,
    /// or zero when they have none.
    types::ChannelKey clock = 0;
};

/// @brief returns the groups of the outputs among digests. Outputs on one index form
/// one group, virtual outputs too. The stored outputs with no index in one group of
/// compiled, the groups that the compiler merged, form one group with clock zero. Any
/// other stored output with no index forms a group of its own with clock zero. An
/// index, and a virtual output with no index, are in no group. The groups are in the
/// order of their lowest key.
std::vector<Group> create_groups(
    const std::vector<Digest> &digests,
    const std::set<types::ChannelKey> &outputs,
    const std::vector<std::vector<types::ChannelKey>> &compiled
);

/// @brief returns the channels of each group with clock zero, in the order of groups.
/// The Driver's writer declares them as its time groups, and flush_into gives the time
/// of each by its position here. A group with a clock is not declared: its time goes
/// under its clock.
std::vector<std::vector<types::ChannelKey>>
time_groups(const std::vector<Group> &groups);

/// @brief the buffered reads of a channel.
struct Read {
    /// @brief the buffered series of the channel, in the order the program ingested
    /// them.
    x::telem::MultiSeries data;
    /// @brief the ingest number of the first series of data. The program numbers the
    /// series of a channel from 0 in the order it ingests them.
    std::uint64_t first = 0;
    /// @brief whether data holds a series.
    bool ok = false;
    /// @brief the writer of each series of data that has a group time, in the order
    /// of data. Zero for every other series.
    std::vector<std::uint64_t> writers;
};

/// @brief returns the first of n consecutive stamps that the clock of the current cycle
/// gives out.
using ReserveStamps = std::function<x::telem::Timestamp(size_t n)>;

/// @brief the time of a buffered series of a channel.
struct Time {
    /// @brief one stamp for each sample of the series.
    x::telem::Series series;
    /// @brief whether series holds stamps of the arrival of a series with no clock and
    /// no group time.
    bool arrival = false;
};

/// @brief a channel whose samples lose their fraction when the program reads them,
/// because its data type changed after the compile.
struct Truncation {
    /// @brief the name and key of the channel, as errors give them.
    std::string channel;
    /// @brief the data type of the samples that arrived.
    x::telem::DataType from;
    /// @brief the integer type that the program reads them as.
    x::telem::DataType to;
};

class State {
    /// @brief a series that the program read, and the time that came with it.
    struct Buffered {
        Series data;
        /// @brief the time that the frame of data held beside its channels: the time
        /// that the writer gave the time group of a series with clock zero, or a time
        /// of the clock of data that holds its alignments. Null for none.
        Series time;
        /// @brief the writer of data when time is the time of a group, else zero.
        std::uint64_t writer = 0;
        /// @brief the stamps of the arrival of data when it has no clock and no group
        /// time, made on the first ask, else null.
        Series arrival;
        /// @brief the stamp of the cycle that ingested data, when it has no clock and
        /// no group time and no read asked for arrival in that cycle.
        std::optional<x::telem::Timestamp> arrived;
    };

    /// @brief where the stamps of a buffered series are: the index of the stamp of its
    /// first sample in series, which is null when its time is not buffered.
    struct Stamps {
        const x::telem::Series *series = nullptr;
        size_t offset = 0;
        bool arrival = false;
    };

    /// @brief holds the series of a channel that the program read and has not cleared.
    struct Buffer {
        std::vector<Buffered> series;
        /// @brief counts every series the program ingested for the channel. A reset
        /// keeps it, so an ingest number never repeats.
        std::uint64_t ingested = 0;
        /// @brief counts the series ingested since the last clear_reads.
        std::uint64_t added = 0;
        /// @brief is true once ingest recorded a truncation of the channel. A reset
        /// clears it.
        bool truncated = false;
    };

    /// @brief holds the sample counts of a channel's body writes and timestamped writes
    /// when a timestamped write arrives after a body write.
    struct Position {
        size_t body;
        size_t stamped;
    };

    /// @brief the timestamp of a group that has none yet. It is below every
    /// timestamp that a program writes.
    static constexpr auto NO_STAMP = x::telem::Timestamp(
        std::numeric_limits<std::int64_t>::min()
    );

    /// @brief holds what flush_into wrote to the time of a group in earlier cycles:
    /// next, 1ns after the last timestamp, and supplied, the last one that the program
    /// supplied. Each is NO_STAMP until the group has one.
    struct LastStamp {
        x::telem::Timestamp supplied = NO_STAMP;
        x::telem::Timestamp next = NO_STAMP;
    };

    /// @brief returns the series of key that a read gives, or null for none.
    [[nodiscard]] Buffered *find_selected(types::ChannelKey key);

    std::vector<Group> groups;
    /// @brief the position of each group among time_groups(groups), or
    /// x::telem::NO_GROUP for a group with a clock.
    std::vector<std::uint32_t> declared;
    /// @brief maps each output in a group to the number of its group.
    std::unordered_map<types::ChannelKey, size_t> group_of;
    /// @brief maps the clock of each group that has one to the number of the group.
    std::unordered_map<types::ChannelKey, size_t> clock_of;
    std::unordered_map<types::ChannelKey, x::telem::DataType> data_types;
    std::unordered_map<types::ChannelKey, std::string> names;
    std::unordered_map<types::ChannelKey, Buffer> reads;
    /// @brief the most series ingested for one channel since the last clear_reads.
    std::uint64_t most = 0;
    /// @brief selects the newest series of each channel.
    static constexpr auto NEWEST = std::numeric_limits<std::uint64_t>::max();
    /// @brief the number, among the series added since the last clear_reads, of the one
    /// that read_selected and read_stamp give, or NEWEST.
    std::uint64_t selected = NEWEST;
    /// @brief holds each channel and clock that a digest or a group names. Storage or
    /// a calculator picks every other clock, and a channel can leave such a clock for
    /// good.
    std::unordered_set<types::ChannelKey> named;
    /// @brief holds each clock out of named that times the newest series of a channel.
    /// clear_reads fills it again on each call.
    std::unordered_set<types::ChannelKey> in_use;
    /// @brief holds this cycle's samples, except the writes that unstamped holds.
    std::unordered_map<types::ChannelKey, Series> writes;
    /// @brief holds body writes to the outputs of a group, and every write to the clock
    /// of a group, until flush_into stamps them.
    std::unordered_map<types::ChannelKey, Series> unstamped;
    /// @brief holds this cycle's time of each group.
    std::vector<Series> times;
    /// @brief records where body writes fall among each channel's timestamped writes.
    std::unordered_map<types::ChannelKey, std::vector<Position>> positions;
    std::vector<types::ChannelKey> active_write_keys;
    /// @brief holds the last timestamp of each group.
    std::vector<LastStamp> last_stamps;
    /// @brief the last timestamp that the clock of this cycle gave to a node.
    x::telem::Timestamp reserved = x::telem::Timestamp(0);
    /// @brief counts the outputs of each group that wrote this cycle.
    std::vector<size_t> writers;
    /// @brief the first body write error since the last take_write_error.
    x::errors::Error write_err;
    /// @brief makes the arrival stamps that read_stamp asks for.
    ReserveStamps reserve;

    /// @brief returns the stamps of b, a buffered series: the time series of its clock
    /// that holds its alignments, else the time that its writer gave its group, else
    /// the stamps of its arrival, made with reserve on the first ask. A time series of
    /// the clock with the alignments of b comes first, so that a result that holds
    /// fewer samples than its input, such as an average, takes its own time.
    Stamps find_stamps(Buffered &b, const ReserveStamps &reserve);

    /// @brief the truncations since the last take_truncations.
    std::vector<Truncation> truncations;

    /// @brief returns data in the data type of the channel of key.
    [[nodiscard]] std::pair<Series, x::errors::Error>
    convert(types::ChannelKey key, const Series &data) const;

    /// @brief returns whether time, a series of the channel of key, times the newest
    /// series of another channel.
    [[nodiscard]] bool times_kept(types::ChannelKey key, const Series &time) const;

    /// @brief the number of a group that no key is in.
    static constexpr auto NO_GROUP = std::numeric_limits<size_t>::max();

    /// @brief returns the number of the group of key, or NO_GROUP when key is in none.
    [[nodiscard]] size_t group_number(types::ChannelKey key) const;

    /// @brief returns the buffers that body writes to key go into. Writes to an output
    /// or the clock of a group wait in unstamped until flush_into stamps them.
    std::unordered_map<types::ChannelKey, Series> &body_writes(types::ChannelKey key);

    /// @brief records key as written this cycle, unless it already is.
    void activate(types::ChannelKey key);

    /// @brief records how many body writes to key came before a timestamped write.
    void mark_position(types::ChannelKey key, size_t group);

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

    /// @brief buffers data for key and time for its group. The outputs of a group write
    /// the same samples of its time. Where the samples of key meet samples of the time
    /// that another output wrote this cycle, the time keeps the later of the two
    /// timestamps, or the timestamp of time when named.
    void stamp_write(
        types::ChannelKey key,
        size_t group,
        const Series &data,
        const Series &time,
        bool named
    );

    /// @brief gives the timestamps that the program wrote to the clock of a group by
    /// name this cycle to the body writes of each output of the group, when they are as
    /// many. When no output takes them, they replace the other timestamps of the group,
    /// when they are as many, or else follow them.
    void stamp_named();

    /// @brief gives every sample written this cycle a timestamp and returns the
    /// highest timestamp it synthesized.
    x::telem::Timestamp stamp_indexes(x::telem::Timestamp now);

    /// @brief gives the body writes of key a timestamp and puts all of its samples in
    /// time order.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp
    stamp_alone(types::ChannelKey key, size_t group, x::telem::Timestamp now);

    /// @brief appends key's body writes to its timestamped samples. When the group has
    /// no timestamps yet, stamps one per sample of key, starting at the later of now
    /// and 1ns after the last timestamp of the group.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp
    stamp_group(types::ChannelKey key, size_t group, x::telem::Timestamp now);

    /// @brief moves each timestamp written to the group this cycle that is not after
    /// the last one to 1ns after it, unless the program supplied it and it is below the
    /// last one that the program supplied. The first one is checked against the last
    /// timestamp of the group.
    /// @param made the timestamp that the body writes to the group got this cycle, or
    /// NO_STAMP when they got none.
    /// @param now the time of the cycle. A timestamp equal to made, or one that the
    /// clock of this cycle gave to a node, does not count as supplied.
    /// @returns the last timestamp it moved that the program did not supply, or zero
    /// when there is none.
    x::telem::Timestamp
    break_ties(size_t group, x::telem::Timestamp made, x::telem::Timestamp now);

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

    State(const std::vector<Digest> &digests, std::vector<Group> groups);

    State() = default;

    /// @brief buffers each series of frame for reading, and moves it out of frame. A
    /// series with clock zero and a time group keeps the time that the writer of frame
    /// gave the group in frame. It records a truncation for the first float series of
    /// each channel that the program reads as an integer.
    void ingest(const x::telem::Frame &frame);

    /// @brief returns and clears the truncations that ingest recorded, at most one for
    /// each channel until a reset.
    [[nodiscard]] std::vector<Truncation> take_truncations();

    std::pair<x::telem::MultiSeries, bool> read_value(types::ChannelKey key);

    /// @brief returns the series of key that a function body reads: the newest one, or
    /// the one that select_series selects. It returns null when that series does not
    /// exist or has no samples. The pointer holds until the next ingest, clear_reads,
    /// or reset.
    [[nodiscard]] const x::telem::Series *read_selected(types::ChannelKey key);

    /// @brief buffers data with the timestamps in time, as a sink does, with data
    /// converted to the data type of the channel.
    /// @returns an x::telem::CONVERSION_ERROR that names the channel, and buffers
    /// nothing, when data does not convert.
    [[nodiscard]] x::errors::Error
    write_value(types::ChannelKey key, const Series &data, const Series &time);

    /// @brief buffers data without timestamps, as a body write does, converted to the
    /// data type of the channel. flush_into stamps it when the channel is in a group.
    /// It drops data that does not convert, and take_write_error returns the error of
    /// the first such write.
    void write_value(types::ChannelKey key, const Series &data);

    /// @brief returns and clears the error of the first body write that did not
    /// convert to its channel's data type, or nil when every write converted.
    [[nodiscard]] x::errors::Error take_write_error();

    /// @brief returns the channel of key as errors name it: "channel <name> (<key>)",
    /// or "channel <key>" when no digest names it.
    [[nodiscard]] std::string channel_text(types::ChannelKey key) const;

    /// @brief returns the error of the conversion of ser to the data type of the
    /// channel of key, or nil when it converts.
    [[nodiscard]] x::errors::Error
    conversion_error(types::ChannelKey key, const x::telem::Series &ser) const;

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

    /// @brief returns the buffered reads of key, and the writer of each series.
    Read read_series(types::ChannelKey key);

    /// @brief returns the time of the series of key at position i of its buffered
    /// reads: the time series of its clock that holds its alignments, else the time
    /// that its writer gave its group, else the stamps of its arrival. The stamps of
    /// the arrival are made with reserve on the first ask, and kept until the series is
    /// dropped. Nullopt when the time of the series is not buffered, or i is out of
    /// range.
    [[nodiscard]] std::optional<Time>
    time_of(types::ChannelKey key, size_t i, const ReserveStamps &reserve);

    /// @brief returns the stamp of the sample that a read of key gives, as time_of
    /// times it, or zero when key has no sample or its time is not buffered. Stamps of
    /// an arrival are made with the function of set_reserve_stamps. The arrival of a
    /// sample from an earlier cycle is the stamp of that cycle.
    [[nodiscard]] x::telem::Timestamp read_stamp(types::ChannelKey key);

    /// @brief sets the function that read_stamp makes stamps of an arrival with. Call
    /// it before each call into the program in a cycle.
    void set_reserve_stamps(ReserveStamps reserve) {
        this->reserve = std::move(reserve);
    }

    /// @brief buffers data and time as write_value does, and returns its error.
    [[nodiscard]] x::errors::Error
    write_series(types::ChannelKey key, const Series &data, const Series &time);

    /// @brief sets the last timestamp that the clock of this cycle gave to a node, or
    /// zero when it gave none. Call it after each scheduler cycle, before flush_into.
    /// flush_into does not count the timestamps from now through last as supplied.
    void set_reserved(const x::telem::Timestamp last) { this->reserved = last; }

    /// @brief flushes read and write state directly into the provided frame, avoiding
    /// intermediate allocations. The time of each written group goes under its clock.
    /// The time of a group with clock zero goes into the times of the frame, by the
    /// position of the group in time_groups. An output alone in its group gets
    /// its samples in time order, and samples with equal timestamps keep the order the
    /// program wrote them in. Its body writes take the later of now and 1ns after the
    /// last timestamp of the group. Outputs that share a group are stamped from that
    /// same time, and only when none of them supplied timestamps. A timestamp that is
    /// not after the last one, in this cycle or a later one, moves to 1ns after it,
    /// unless the program supplied it and it is below the last one that the program
    /// supplied.
    /// @returns the highest timestamp it synthesized, so the caller's clock can resume
    /// above it. Zero when nothing was synthesized.
    x::telem::Timestamp flush_into(x::telem::Frame &out, x::telem::Timestamp now);

    /// @brief flushes the writes of a cycle as flush_into does, and keeps every
    /// buffered series, so that the next cycle can take the next series of each
    /// channel. Call clear_reads after the last of those cycles.
    /// @returns the highest timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp flush_writes(x::telem::Frame &out, x::telem::Timestamp now);

    /// @brief drops each buffered series but the newest of its channel and those that
    /// time the newest series of another channel. It drops a clock that the program
    /// does not name once it times no such series.
    /// @param now the stamp of the cycle, which each series with no time that it keeps
    /// takes as its arrival.
    void clear_reads(x::telem::Timestamp now);

    /// @brief returns the most series that ingest added to one channel since the last
    /// clear_reads. A source gives one series of its channel each cycle, so after that
    /// many cycles each source has given all of them.
    [[nodiscard]] std::uint64_t most_added() const { return this->most; }

    /// @brief makes read_selected and read_stamp give series number i, from 0, of those
    /// that ingest added to a channel since the last clear_reads, or the newest series
    /// of a channel that got fewer. Call it before each cycle of a step that has
    /// several, so that a function body reads the series that the sources give in that
    /// cycle. clear_reads selects the newest series again.
    void select_series(const std::uint64_t i) { this->selected = i; }

    void reset();
};

}
