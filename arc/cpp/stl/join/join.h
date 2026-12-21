// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

/// @brief pairs the inputs of a calculation by sample time. The output takes the stamps
/// and alignments of a primary input. Each other input holds its last sample at or
/// before each stamp, for at most its hold limit: 3 times the median of its last 16
/// intervals. An input with fewer than 2 samples has no limit, and so does one with no
/// steady rate, where fewer than 3 in 4 of those intervals lie within a factor of 2 of
/// their median.
///
/// The join is live: it waits for no input, so it judges an input with no sample past a
/// stamp by arrival. The input's sample stays valid while its last frame arrived within
/// a window before the primary's last frame: the larger of its hold limit and 3 times
/// the median of its last 16 frame gaps, or of the primary's until the input has one.
/// Pushes that arrive at one time are one frame. An input with no steady rate holds
/// with no window.
namespace arc::stl::join {

/// @brief configures one input of a Join.
struct Input {
    /// @brief the data type of the input's samples. It must have a fixed density or be
    /// variable, as for strings.
    x::telem::DataType data_type;
    /// @brief marks an input whose stamps do not time its samples, as for a channel
    /// with no index. It holds its newest pushed sample within its window, and push
    /// ignores its stamps. It is never the primary.
    bool arrival_timed = false;
};

/// @brief configures a Join.
struct Config {
    /// @brief the inputs, in input order.
    std::vector<Input> inputs;
    /// @brief the index of the input whose stamps time the output.
    size_t primary = 0;
    /// @brief returns the arrival of a push. It must be monotonic, as the join judges
    /// arrival by its gaps. Required.
    x::telem::NowFunc now;
};

/// @brief a stretch of joined samples whose alignments touch.
struct Run {
    /// @brief the bytes of the samples of each input, in input order, one sample per
    /// stamp. A variable-density sample keeps its length prefix.
    std::vector<std::vector<std::byte>> values;
    /// @brief the stamps of the primary input.
    std::vector<std::int64_t> stamps;
    /// @brief the alignment of the first stamp.
    x::telem::Alignment alignment;
    /// @brief the range from the first stamp to just after the last.
    x::telem::TimeRange time_range;
};

/// @brief an input other than the primary that left a primary stamp with no output.
struct Stale {
    /// @brief the index of the input.
    size_t input = 0;
    /// @brief the span that the join held the input's sample for: its hold limit, or
    /// its arrival window when the join judged it by arrival. It is 0 when the input
    /// had no sample at or before the stamp.
    x::telem::TimeSpan limit;
};

/// @brief holds the samples that calls to Join::next join. reset keeps its buffers,
/// so an Output that is reset and reused allocates only when a run outgrows them.
struct Output {
    /// @brief the first count runs hold the joined samples, a new run after each gap.
    /// The runs past count are buffers that the next runs reuse.
    std::vector<Run> runs;
    /// @brief the number of runs that hold joined samples.
    size_t count = 0;
    /// @brief the number of primary stamps that got no output, because an input had no
    /// sample at or before the stamp, or was past its hold limit.
    size_t dropped = 0;
    /// @brief each input that left one of those stamps with no output, once, in the
    /// order the join found them.
    std::vector<Stale> stale;
    /// @brief true once the primary has a frame gap and 3 times the median of its frame
    /// gaps has passed from its first frame to its last, as of the last call to next.
    /// Before then, drops come from inputs that are still starting.
    bool settled = false;

    /// @brief empties the output and keeps its buffers.
    void reset() {
        this->count = 0;
        this->dropped = 0;
        this->stale.clear();
        this->settled = false;
    }
};

/// @brief the number of an input's last intervals that set its hold limit.
constexpr size_t LAST_INTERVALS = 16;

/// @brief the number of samples past the held one that an input keeps.
constexpr size_t MOST = 1 << 16;

/// @brief the size of the samples past the held one that a variable-density input
/// keeps: MOST samples of 1 KiB.
constexpr size_t MOST_BYTES = MOST << 10;

/// @brief holds an input's last intervals in a fixed ring, and caches their hold limit
/// and 3 times their median.
class Intervals {
    std::array<std::int64_t, LAST_INTERVALS> ring{};
    size_t n = 0;
    size_t next = 0;
    std::int64_t limit_span = 0;
    std::int64_t within_span = 0;
    bool fresh = false;

    void update();

public:
    /// @brief adds an interval, which must not be negative.
    void add(std::int64_t span);
    /// @brief returns the hold limit of the intervals, or 0 when there is none.
    std::int64_t limit();
    /// @brief returns 3 times the median of the intervals, or 0 when there are none.
    std::int64_t within();
    /// @brief returns the number of intervals held.
    [[nodiscard]] size_t size() const { return this->n; }
};

/// @brief pairs the samples of its inputs by sample time. It is not safe for concurrent
/// use.
class Join {
    /// @brief the arrivals of the frames of an input: the first, the last, and the gaps
    /// between them.
    struct Cadence {
        Intervals gaps;
        std::int64_t started = 0;
        std::int64_t arrived = 0;
        bool framed = false;

        /// @brief counts a frame that arrived at at. A frame that arrives with the last
        /// one is part of it.
        void arrive(std::int64_t at);
    };

    struct In {
        x::telem::DataType data_type;
        /// @brief the size of each sample, or 0 for a variable-density input.
        size_t density = 0;
        bool arrival_timed = false;
        /// @brief data, stamps, and alignments hold the added samples that next has not
        /// passed, from first on. Only the primary keeps alignments.
        std::vector<std::byte> data;
        std::vector<std::int64_t> stamps;
        std::vector<std::uint64_t> alignments;
        size_t first = 0;
        /// @brief the last stamp added, valid when added is true.
        std::int64_t last = 0;
        bool added = false;
        /// @brief the last stamp that load added, valid when loaded is true. pushed is
        /// true once a push carried samples, after which load refuses the input.
        std::int64_t loaded_to = 0;
        bool loaded = false;
        bool pushed = false;
        /// @brief the last sample at or before the last stamp that next passed, valid
        /// when full is true.
        std::vector<std::byte> held;
        std::int64_t held_stamp = 0;
        bool full = false;
        Intervals intervals;
        Cadence frames;
        /// @brief the byte of data where each sample of a variable-density input
        /// starts, with its length prefix, from first on.
        std::vector<size_t> offsets;

        void hold(size_t k);
        [[nodiscard]] size_t start(size_t k) const;
        void step();
        void skip(size_t n);
        void bound();
        void compact();
        void set_newest(const x::telem::Series &data);
    };

    std::vector<In> inputs;
    size_t primary;
    x::telem::NowFunc now;
    /// @brief the alignment of the last primary sample that got an output. joined is
    /// false when no sample did or a dropped stamp came after it.
    std::uint64_t last = 0;
    bool joined = false;

    Join(std::vector<In> inputs, size_t primary, x::telem::NowFunc now);

    [[nodiscard]] x::errors::Error
    validate(size_t i, const x::telem::Series &data, const x::telem::Series &t) const;
    x::errors::Error
    add(size_t i, const x::telem::Series &data, const x::telem::Series &t, bool skip);
    void next_stamp(Output &out);
    [[nodiscard]] size_t stretch(std::int64_t until);
    [[nodiscard]] bool shares(const In &in, std::int64_t stamp) const;
    [[nodiscard]] size_t
    shared_for(const In &in, const std::int64_t *stamps, size_t n, size_t from) const;
    void emit_stretch(size_t n, Output &out);
    void pass(std::int64_t stamp);
    [[nodiscard]] bool all_valid(std::int64_t stamp);
    void add_stale(std::int64_t stamp, Output &out);
    std::pair<bool, std::int64_t> judge(In &in, std::int64_t stamp);
    std::int64_t window(In &in, std::int64_t limit);
    [[nodiscard]] bool arrived_within(const In &in, std::int64_t window) const;
    void emit(size_t k, Output &out);
    void start_run(Output &out, std::uint64_t alignment, std::int64_t stamp) const;

public:
    /// @brief returns a Join of cfg, or a validation error when cfg is not complete.
    static std::pair<std::unique_ptr<Join>, x::errors::Error> create(Config cfg);

    /// @brief adds stored samples of input i from before the open, with their stamps
    /// in t, which must rise. They fill the input's hold limit and held sample, count
    /// as no frame, and never get an output. Until the input's first frame, its held
    /// sample is valid for each primary stamp within one hold limit of its own stamp.
    /// The join loads no samples for an arrival-timed input, and none after the
    /// input's first push of samples.
    x::errors::Error
    load(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief adds the samples of input i, with their stamps in t. The samples take
    /// the alignment of t. It skips each sample whose stamp does not follow the input's
    /// last, as a stream can repeat the samples that load added, and it counts a push
    /// of samples as a frame. An arrival-timed input keeps only its newest sample, and
    /// push ignores t.
    x::errors::Error
    push(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief appends to out a joined sample for each pushed primary stamp up to until,
    /// and sets out.settled. A caller passes the newest primary stamp, so no input is
    /// waited for.
    void next(std::int64_t until, Output &out);

    /// @brief reports whether input i has had a push of samples.
    [[nodiscard]] bool pushed(size_t i) const;
};

}
