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
#include <cstddef>
#include <cstdint>
#include <functional>
#include <limits>
#include <map>
#include <memory>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <string_view>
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
    /// @brief whether the Core stores no samples of the channel.
    bool is_virtual = false;
    /// @brief the name of the channel, which errors about it show.
    std::string name;
    /// @brief the unit that the program reads and writes the channel in, as its key in
    /// units.
    std::uint16_t unit = 0;
    /// @brief the text of each unit that the channel has had. Key 0 is for samples
    /// from before the channel had a unit, and has no text until a person labels them.
    std::unordered_map<std::uint16_t, std::string> units;

    /// @brief makes the program read and write the channel in the unit key. Whole
    /// numbers in another unit than the channel has become float64, as the compiler
    /// of the Core has them.
    void use_unit(std::uint16_t key);
    /// @brief converts series to the unit that the program reads, in a new buffer when
    /// a number changes. Samples with no known unit count as in that unit.
    /// @returns false when the samples do not convert, and series then stays as it is.
    [[nodiscard]] bool convert_unit(x::telem::Series &series) const;
    /// @brief returns the text of key, or empty text when the digest does not have it.
    [[nodiscard]] std::string unit_text(std::uint16_t key) const;
};

/// @brief a set of outputs that share one time series, in ascending order of key.
using Group = std::vector<types::ChannelKey>;

/// @brief returns the groups of the outputs among digests. The stored outputs in one
/// group of compiled, the groups that the compiler merged, form one group. Any other
/// stored output forms a group of its own, and a virtual output is in no group. The
/// groups are in the order of their lowest key.
std::vector<Group> create_groups(
    const std::vector<Digest> &digests,
    const std::set<types::ChannelKey> &outputs,
    const std::vector<std::vector<types::ChannelKey>> &compiled
);

/// @brief the buffered reads of a channel, without those that waited for their times at
/// the last clear when no time of theirs came since.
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

/// @brief appends the samples of src to dest, and copies src when dest is null.
/// @throws std::runtime_error when the two have different data types.
void append_series(Series &dest, const Series &src);

/// @brief returns count samples of s from index from, on its clock.
inline ::x::telem::Series
slice(const ::x::telem::Series &s, const size_t from, const size_t count) {
    const auto &dt = s.data_type();
    ::x::telem::Series out(dt, dt.is_variable() ? s.byte_size() : count);
    out.time_range = s.time_range;
    out.clock = s.clock;
    if (dt.is_variable()) {
        for (size_t j = from; j < from + count; j++)
            out.write(s.at<std::string>(j));
        return out;
    }
    out.write(reinterpret_cast<const uint8_t *>(s.data()) + from * dt.density(), count);
    return out;
}

/// @brief returns the samples of s from index from to the end.
inline ::x::telem::Series tail(const ::x::telem::Series &s, const size_t from) {
    return slice(s, from, s.size() - from);
}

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

/// @brief a channel with samples that the program did not use, because their unit does
/// not convert to the unit that the program reads.
struct Mix {
    /// @brief the name and key of the channel, as errors give them.
    std::string channel;
    /// @brief the unit of the samples, or empty when the channel got it after the load.
    std::string from;
    /// @brief the unit that the program reads.
    std::string to;
};

/// @brief a channel with samples that the program did not use, because their times did
/// not arrive or because a function read them too late.
struct Skip {
    types::ChannelKey key = 0;
    /// @brief the name of the channel, or empty when the program does not know it.
    std::string name;
    /// @brief whether a function read a chan series too late, so that the program
    /// dropped its oldest samples.
    bool unread = false;
};

/// @brief the most series of one channel that wait for their times, without the newest.
constexpr std::size_t MAX_WAITS = 1024;
/// @brief the most bytes of the series of a program that wait, without the newest one
/// of each channel.
constexpr std::size_t MAX_WAIT_BYTES = 16UL * 1024 * 1024;

/// @brief the most series of one channel that wait for a slow function.
constexpr std::size_t MAX_UNREAD = 1024;
/// @brief the most bytes of the series of a program that wait for slow functions. The
/// newest series of a channel stays past it.
constexpr std::size_t MAX_UNREAD_BYTES = 16UL * 1024 * 1024;

class State {
    /// @brief a series that the program read, and its time.
    struct Buffered {
        Series data;
        /// @brief the time that the writer gave the time group of a series with clock
        /// zero, or a time of the clock of data that holds its alignments. A time with
        /// those alignments alone comes first, so that a result that holds fewer
        /// samples than its input, such as an average, takes its own time. Null until
        /// it comes.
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

    /// @brief the span of alignments that series wait for.
    struct Awaited {
        /// @brief the lowest alignment of a series that waits.
        std::uint64_t first = std::numeric_limits<std::uint64_t>::max();
        /// @brief the lowest end of a series that waits.
        std::uint64_t end = std::numeric_limits<std::uint64_t>::max();
    };

    /// @brief the times of a clock.
    struct Clock {
        /// @brief the newest time at the last clear_reads, and those that came since
        /// then, in the order the program ingested them.
        std::vector<Series> times;
        /// @brief times that touch, joined, in the order of their alignments. They
        /// share no samples with a frame. Empty while no series needs more than one of
        /// times.
        std::vector<Series> joined;
        /// @brief counts the times at the start of times that joined holds.
        size_t folded = 0;
        /// @brief what series on the clock wait for, else null.
        std::optional<Awaited> awaited;
        /// @brief whether the newest series of a channel is on the clock.
        bool used = false;
    };

    /// @brief where the stamps of a buffered series are: the index of the stamp of its
    /// first sample in series, which is null when its time is not buffered.
    struct Stamps {
        const x::telem::Series *series = nullptr;
        size_t offset = 0;
        bool arrival = false;
    };

    /// @brief the position of a function node in a channel.
    struct Reader {
        /// @brief the ingest number after the last series that the node took.
        std::uint64_t next = 0;
        /// @brief the last run that read the channel.
        std::uint64_t run = 0;
        /// @brief what that run got, or none after its cycle.
        std::optional<x::telem::Series> given;
    };

    /// @brief the newest series of a channel, from the first one that a reader has not
    /// taken.
    struct Unread {
        std::vector<Series> series;
        /// @brief the ingest number after the last one of series.
        std::uint64_t end = 0;
        /// @brief the bytes of series.
        size_t bytes = 0;
        /// @brief the position of each function node that read the channel.
        std::map<std::string, Reader, std::less<>> readers;
        /// @brief is true once skip_unread recorded a skip of the channel.
        bool overflowed = false;

        /// @brief returns the ingest number of the first one of series.
        [[nodiscard]] std::uint64_t first() const {
            return this->end - this->series.size();
        }
    };

    /// @brief holds the series of a channel that the program read and has not cleared.
    struct Buffer {
        std::vector<Buffered> series;
        /// @brief the series that functions which read the channel as a chan series
        /// have not taken, or null when none does.
        std::unique_ptr<Unread> unread;
        /// @brief counts every series the program ingested for the channel. A reset
        /// keeps it, so an ingest number never repeats.
        std::uint64_t ingested = 0;
        /// @brief counts the series ingested since the last clear_reads.
        std::uint64_t added = 0;
        /// @brief counts the series at the start of series that waited for their time
        /// at the last clear_reads.
        size_t waits = 0;
        /// @brief counts those of waits whose time came since then.
        std::uint64_t ready = 0;
        /// @brief the bytes of the series that wait, without the newest one.
        size_t wait_bytes = 0;

        /// @brief returns how many series at the start a source can jump over: those
        /// that wait, while no time of theirs came.
        [[nodiscard]] size_t idle() const { return this->ready == 0 ? this->waits : 0; }
        /// @brief is true once ingest recorded a truncation of the channel. A reset
        /// clears it.
        bool truncated = false;
        /// @brief is true once clear_reads recorded a skip of the channel. A reset
        /// clears it.
        bool skipped = false;
        /// @brief the units of which ingest recorded a mix. A reset clears them.
        std::set<std::uint16_t> mixed;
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

    /// @brief holds what flush_writes wrote to the time of a group in earlier cycles:
    /// next, 1ns after the last timestamp, and supplied, the last one that the program
    /// supplied. Each is NO_STAMP until the group has one.
    struct LastStamp {
        x::telem::Timestamp supplied = NO_STAMP;
        x::telem::Timestamp next = NO_STAMP;
    };

    /// @brief what the state knows of a Group while the program runs.
    struct GroupState {
        /// @brief the timestamps of this cycle.
        Series times;
        LastStamp last;
        /// @brief counts the outputs of the group that the program wrote this cycle.
        size_t writers = 0;

        /// @brief adds time to times, for samples of one output from start on. The
        /// outputs of a group write the same samples of its time. Where they meet
        /// samples of the time that another output wrote this cycle, the time keeps the
        /// later of the two timestamps.
        void write(size_t start, const Series &time);
    };

    /// @brief what the program writes to a channel in one cycle.
    struct Output {
        types::ChannelKey key = 0;
        /// @brief the group of the channel, or null when it is in none.
        GroupState *group = nullptr;
        /// @brief the samples of the cycle, except those that body holds.
        Series samples;
        /// @brief the body writes to a grouped channel, until flush_writes stamps them.
        Series body;
        /// @brief records where the body writes fall among the timestamped writes.
        std::vector<Position> positions;
        /// @brief whether the program wrote the channel this cycle.
        bool written = false;

        /// @brief returns the series that body writes go into.
        Series &body_writes() {
            return this->group == nullptr ? this->samples : this->body;
        }
        /// @brief records how many body writes came before a timestamped write.
        void mark_position();
        /// @brief returns the order the program wrote the samples in. Indexes below
        /// stamped are timestamped samples, and the rest are body writes. It is empty
        /// when each body write came after the timestamped ones.
        [[nodiscard]] std::vector<size_t> write_order(size_t stamped) const;
        /// @brief moves the body writes to the end of samples.
        void take_body();
    };

    std::vector<GroupState> groups;
    std::unordered_map<types::ChannelKey, Output> outputs;
    /// @brief the outputs that the program wrote this cycle, in the order of the first
    /// writes.
    std::vector<Output *> written;
    std::unordered_map<types::ChannelKey, Digest> digests;
    std::unordered_map<types::ChannelKey, Buffer> reads;
    /// @brief holds the times of each clock. The time of a series can come in a later
    /// frame, or in an earlier one that brought it for another channel.
    std::unordered_map<types::ChannelKey, Clock> clocks;
    /// @brief the buffers with series that wait for their time.
    std::vector<Buffer *> waiting;
    /// @brief the buffers whose one series, the newest, stopped waiting with no time.
    /// It still fires if its time comes.
    std::vector<Buffer *> late;
    /// @brief the sum of the wait_bytes of all buffers.
    size_t wait_bytes = 0;
    /// @brief true when a time of an awaited clock came since the last clear_reads.
    bool brought = false;
    /// @brief the most series of one channel that ingest added, or that got their
    /// time, since the last clear_reads.
    std::uint64_t most = 0;
    /// @brief true from join_series to the next clear_reads.
    bool joins = false;
    /// @brief the last timestamp that the clock of this cycle gave to a node.
    x::telem::Timestamp reserved = x::telem::Timestamp(0);
    /// @brief the first body write error since the last take_write_error.
    x::errors::Error write_err;
    /// @brief makes the arrival stamps that read_stamp asks for.
    ReserveStamps reserve;

    /// @brief returns the stamps of b, a buffered series: the time of its clock, else
    /// the time that its writer gave its group, else the stamps of its arrival, made
    /// with reserve on the first ask. The time in the frame of b comes before one of
    /// another frame. It returns none for a series on a clock with no time that holds
    /// its alignments.
    Stamps find_stamps(Buffered &b, const ReserveStamps &reserve);

    /// @brief returns the time of the clock of ser that holds its alignments, one with
    /// those alignments alone first, or null until each of its stamps came.
    [[nodiscard]] Series held_time(const x::telem::Series &ser);
    /// @brief buffers a time of clock.
    void add_time(types::ChannelKey clock, Series time);
    /// @brief joins each time of clock that came since the last fold.
    static void fold(Clock &clock);
    /// @brief gives each series that waits its time, when the time came.
    void find_ready();
    /// @brief keeps the newest series of buf, the buffer of key, and those before it
    /// that wait for their time. It records a skip when it drops one that waited, or
    /// when the time of one can no longer come.
    /// @returns whether a series stopped waiting.
    bool settle(types::ChannelKey key, Buffer &buf);
    /// @brief records that ser waits for its time.
    void await(const x::telem::Series &ser);
    /// @brief returns whether the clock of ser can still bring its last stamp. The
    /// stamps of a clock come in order.
    [[nodiscard]] bool can_come(const x::telem::Series &ser) const;
    /// @brief drops each time that no series can use.
    void clear_times();

    /// @brief the key of the function node that runs.
    std::string_view node;
    /// @brief counts the runs of function nodes, and is the number of the current one.
    std::uint64_t runs = 0;
    /// @brief the channels that a run got samples of since the last clear_reads.
    std::vector<Unread *> given;
    /// @brief the sum of the bytes of each unread.
    size_t unread_bytes = 0;
    /// @brief the key of each channel with an unread.
    std::vector<types::ChannelKey> unread_channels;

    /// @brief adds the newest series of buf, the buffer of key, to those that wait for
    /// its readers. Past a limit it skips the oldest ones. The bytes of a program count
    /// for the channel that holds the most, so a slow reader of one channel costs no
    /// other channel its samples.
    void keep_unread(types::ChannelKey key, Buffer &buf);
    /// @brief returns the channel whose waiting series hold the most bytes, of those
    /// with more than one, or null when there is none.
    [[nodiscard]] std::pair<types::ChannelKey, Unread *> most_unread() const;
    /// @brief drops the first n series of unread, which wait for the channel with key,
    /// and records a skip the first time.
    void skip_unread(types::ChannelKey key, Unread &unread, size_t n);
    /// @brief drops the series that every reader of unread took.
    void drop_taken(Unread &unread);
    /// @brief drops the first n series of unread.
    void drop_unread(Unread &unread, size_t n);

    /// @brief the skips since the last take_skips.
    std::vector<Skip> skips;
    /// @brief the truncations since the last take_truncations.
    std::vector<Truncation> truncations;
    /// @brief the mixes since the last take_mixes.
    std::vector<Mix> mixes;

    /// @brief returns data in the data type of the channel of key.
    [[nodiscard]] std::pair<Series, x::errors::Error>
    convert(types::ChannelKey key, const Series &data) const;

    /// @brief returns the output of key, and records it as written this cycle.
    Output &write_to(types::ChannelKey key);

    template<typename T>
    void append_fixed_sample(types::ChannelKey key, x::telem::DataType dt, T value) {
        auto &buf = this->write_to(key).body_writes();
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

    /// @brief gives every sample written this cycle to a grouped channel a timestamp
    /// and returns the highest timestamp it synthesized.
    x::telem::Timestamp stamp_writes(x::telem::Timestamp now);

    /// @brief gives the body writes of out, the one writer of its group, a timestamp
    /// and puts all of its samples in time order.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp stamp_alone(Output &out, x::telem::Timestamp now);

    /// @brief appends the body writes of out to its timestamped samples. When the group
    /// has no timestamps yet, stamps one per sample of out, starting at the later of
    /// now and 1ns after the last timestamp of the group.
    /// @returns the last timestamp it synthesized, or zero when it synthesized none.
    static x::telem::Timestamp stamp_shared(Output &out, x::telem::Timestamp now);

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
    break_ties(GroupState &group, x::telem::Timestamp made, x::telem::Timestamp now);

public:
    /// @brief buffers value, a sample of dt, as a body write to key, converted to the
    /// data type of the channel. It drops a value that does not convert, and
    /// take_write_error returns the error of the first one.
    template<typename T>
    void write_channel_typed(types::ChannelKey key, x::telem::DataType dt, T value) {
        if (const auto it = this->digests.find(key);
            it != this->digests.end() && it->second.data_type == dt) {
            this->append_fixed_sample(key, dt, value);
            return;
        }
        this->write_value(key, x::mem::make_local_shared<x::telem::Series>(value, dt));
    }

    State(const std::vector<Digest> &digests, const std::vector<Group> &groups);

    State() = default;

    // Outputs point at the groups of their own state, so a copy would share them.
    State(const State &) = delete;
    State &operator=(const State &) = delete;
    State(State &&) = default;
    State &operator=(State &&) = default;
    ~State() = default;

    /// @brief buffers each series of frame for reading, and moves it out of frame. The
    /// time of a series is the one that frame holds for its clock, or for its time
    /// group when it has clock zero. With none for its clock, it is the one that an
    /// earlier or a later frame holds. It records a truncation for the first float
    /// series of each channel that the program reads as an integer. It leaves out a
    /// series in a unit that does not convert to the one the program reads, and records
    /// a mix for the first one in each unit.
    void ingest(const x::telem::Frame &frame);

    /// @brief returns and clears the truncations that ingest recorded, at most one for
    /// each channel until a reset.
    [[nodiscard]] std::vector<Truncation> take_truncations();

    /// @brief returns and clears the mixes that ingest recorded, at most one for each
    /// unit of a channel until a reset.
    [[nodiscard]] std::vector<Mix> take_mixes();

    /// @brief returns and clears the skips that clear_reads recorded, at most one for
    /// each channel until a reset.
    [[nodiscard]] std::vector<Skip> take_skips();

    std::pair<x::telem::MultiSeries, bool> read_value(types::ChannelKey key);

    /// @brief returns the newest buffered series of key, or null for none. It holds
    /// until the next ingest or clear_reads.
    [[nodiscard]] const x::telem::Series *newest(types::ChannelKey key) const;

    /// @brief sets the function node whose runs follow. Call it before start_run.
    /// @param key the key of the node, which must outlive the runs.
    void set_node(const std::string_view key) { this->node = key; }

    /// @brief starts a run of the function node that set_node named. Each read_new of
    /// one run gives the same samples.
    void start_run() { this->runs++; }

    /// @brief forgets what the function node of key read, and keeps no more samples for
    /// it. Its next run that reads a channel counts as its first one.
    void clear_node(std::string_view key);

    /// @brief returns the samples of the channel of key that came since the last run of
    /// the current function node that read the channel, in order and as samples of dt.
    /// The first run gets those that came since the last clear_reads. The series is
    /// empty when there are none.
    /// @returns the error of a sample that does not convert to dt.
    [[nodiscard]] std::pair<x::telem::Series, x::errors::Error>
    read_new(types::ChannelKey key, const x::telem::DataType &dt);

    /// @brief buffers data with the timestamps in time, as a sink does, with data
    /// converted to the data type of the channel.
    /// @returns an x::telem::CONVERSION_ERROR that names the channel, and buffers
    /// nothing, when data does not convert.
    [[nodiscard]] x::errors::Error
    write_value(types::ChannelKey key, const Series &data, const Series &time);

    /// @brief buffers data without timestamps, as a body write does, converted to the
    /// data type of the channel. flush_writes stamps it when the channel is in a group.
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

    /// @brief returns the buffered reads of key, and the writer of each series.
    Read read_series(types::ChannelKey key);

    /// @brief returns the time of the series of key at position i of its buffered
    /// reads: the time that its frame held for its clock, else the time that its
    /// writer gave its group, else the stamps of its arrival. The stamps of
    /// the arrival are made with reserve on the first ask, and kept until the series is
    /// dropped. Nullopt when its frame held no time for its clock, or i is out of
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

    /// @brief sets the last timestamp that the clock of this cycle gave to a node, or
    /// zero when it gave none. Call it after each scheduler cycle, before flush_writes,
    /// which does not count the timestamps from now through last as supplied.
    void set_reserved(const x::telem::Timestamp last) { this->reserved = last; }

    /// @brief clears the reads as clear_reads does, then flushes the writes of the
    /// cycle as flush_writes does.
    /// @returns what flush_writes returns.
    x::telem::Timestamp flush_into(x::telem::Frame &out, x::telem::Timestamp now);

    /// @brief flushes the writes of a cycle into out. The time of each written group
    /// goes into the times of the frame, by the position of the group. An output alone
    /// in its group gets its samples in time order, and samples with equal timestamps
    /// keep the order the program wrote them in. Its body writes take the later of now
    /// and 1ns after the last timestamp of the group. Outputs that share a group are
    /// stamped from that same time, and only when none of them supplied timestamps. A
    /// timestamp that is not after the last one, in this cycle or a later one, moves to
    /// 1ns after it, unless the program supplied it and it is below the last one that
    /// the program supplied. It keeps every buffered series, so that the next cycle can
    /// take the next series of each channel. Call clear_reads after the last of those
    /// cycles.
    /// @returns the highest timestamp it synthesized, so the caller's clock can resume
    /// above it, or zero when it synthesized none.
    x::telem::Timestamp flush_writes(x::telem::Frame &out, x::telem::Timestamp now);

    /// @brief drops each buffered series but the newest of its channel, and those
    /// before it that wait for their time. A series waits until each of its stamps
    /// came, its clock passes them, or a newer series of the channel has its time. It
    /// keeps the newest time of each clock that a kept series is on, and the times that
    /// a series waits for. It records a skip for a channel whose samples lose their
    /// time.
    /// @param now the stamp of the cycle, which each series with no time that it keeps
    /// takes as its arrival.
    void clear_reads(x::telem::Timestamp now);

    /// @brief keeps the times of frame, which holds no series, for samples that come
    /// later. Of each clock it keeps the times that clear_reads does.
    void hold(const x::telem::Frame &frame);

    /// @brief finds the times on the clocks of the series that clear_reads kept.
    /// @param times the times of a frame.
    /// @param by_clock the positions in times to look at, in the order of their clocks.
    /// @param used takes the position of each time on the clock of such a series, once.
    /// @returns true if a series that waits stops waiting with them, so that the next
    /// cycle can use the series, or records its skip.
    [[nodiscard]] bool use_times(
        const std::vector<x::telem::GroupTime> &times,
        std::span<const std::size_t> by_clock,
        std::vector<std::size_t> &used
    ) const;

    /// @brief returns the most series that became ready for one channel since the last
    /// clear_reads: those that ingest added, and those that waited for a time that
    /// came. A source gives one series of its channel each cycle, so after that many
    /// cycles each source has given all of them.
    [[nodiscard]] std::uint64_t most_added() const { return this->most; }

    /// @brief makes each source give all of its series at once until the next
    /// clear_reads: one series with exactly the samples that it would give if each
    /// series had a cycle of its own. A frame has several series of a channel when
    /// their alignments do not follow each other, as the outputs of a calculation with
    /// no leading input do not. Series with no clock still get one cycle each.
    void join_series() { this->joins = true; }
    /// @brief reports whether join_series holds in this cycle.
    [[nodiscard]] bool joins_series() const { return this->joins; }

    void reset();
};

}
