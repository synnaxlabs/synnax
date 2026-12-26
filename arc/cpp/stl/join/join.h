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
#include <functional>
#include <limits>
#include <memory>
#include <optional>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

/// @brief pairs the inputs of a calculation by sample time. The output takes the stamps
/// and alignments of a primary input, or those that AUTOMATIC says. Each other input
/// holds its last sample at or before each stamp, whatever the age of that sample. A
/// primary stamp gets no output while an input has no sample at or before it.
///
/// The join is live: with a primary it waits for no input, so a sample that arrives
/// late counts only for the primary stamps that come after it.
namespace arc::stl::join {

/// @brief configures one input of a Join.
struct Input {
    /// @brief the data type of the input's samples. It must have a fixed density or be
    /// variable, as for strings.
    x::telem::DataType data_type;
    /// @brief marks an input whose stamps do not time its samples, as for a channel
    /// with no index. It holds its newest pushed sample, and push ignores its stamps.
    /// It is never the primary.
    bool arrival_timed = false;
};

/// @brief the primary of a join with no primary. An input is fast at a stamp when the
/// median of its last 16 intervals, at least 2, is at most 750 ms. It runs at each of
/// its samples, and between two that are at most STOP apart. The lead at a stamp is the
/// first of the inputs that are fast and run whose median is at most 1.4 times the
/// least of them. No input leads when the newest samples of all are on one clock. A
/// stamp gets an output when the lead has a sample at it, or when there is no lead.
///
/// The output has a clock of its own. Its alignment counts the sample of the lead, or
/// with no lead the newest sample on each clock. Of the samples that inputs hold on one
/// clock at one stamp, it counts the lowest alignment. Its domain index is a hash of
/// the clock and the domain index of each counted sample, and, when more than one
/// counts, of the clock that each input is on. Its sample index is a start from that
/// hash plus each of their sample indexes. So an alignment names one stamp, and the
/// output stays in one domain while the inputs do, and steps by 1 when one counted
/// sample does. The output is in the leading domain when a counted sample is.
///
/// An arrival-timed input makes no output, never leads, and has no part in the
/// alignment.
///
/// The join does not wait for an input that cannot change the lead. An input that can
/// has stopped when no samples of it arrived for STOP, or for 3 of its usual intervals
/// between arrivals if that is longer. The first time after its last frame in which
/// every fast input was quiet past its own limit does not count. Before the first push
/// of an input, the join also waits where it would pass a loaded sample that a push can
/// still bring. The first stamp that it passes does not wait so. A sample that arrives
/// after the join passed its stamp counts 1 ns after the last passed stamp, or makes no
/// output when the join passed it as a loaded one.
constexpr size_t AUTOMATIC = std::numeric_limits<size_t>::max();

/// @brief the longest interval between two samples over which an input leads.
constexpr std::int64_t STOP = 1'500'000'000;

/// @brief the samples before its first output that a join with no primary needs of each
/// input: the 16 intervals of a median and the sample that starts them.
constexpr size_t LOOK_BACK = 17;

/// @brief configures a Join.
struct Config {
    /// @brief the inputs, in input order.
    std::vector<Input> inputs;
    /// @brief the index of the input whose stamps time the output, or AUTOMATIC.
    size_t primary = 0;
    /// @brief returns the time at which samples arrive. A join with no primary needs
    /// it.
    std::function<std::int64_t()> now;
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

/// @brief holds the samples that calls to Join::next join. reset keeps its buffers,
/// so an Output that is reset and reused allocates only when a run outgrows them.
struct Output {
    /// @brief the first count runs hold the joined samples, a new run after each gap.
    /// The runs past count are buffers that the next runs reuse.
    std::vector<Run> runs;
    /// @brief the number of runs that hold joined samples.
    size_t count = 0;
    /// @brief the index of each input that had no sample at or before a primary stamp,
    /// which left the stamp with no output, once, in the order the join found them.
    std::vector<size_t> missing;

    /// @brief empties the output and keeps its buffers.
    void reset() {
        this->count = 0;
        this->missing.clear();
    }
};

/// @brief the number of samples past the held one that an input keeps.
constexpr size_t MOST = 1 << 16;

/// @brief the size of the samples past the held one that a variable-density input
/// keeps: MOST samples of 1 KiB.
constexpr size_t MOST_BYTES = MOST << 10;

/// @brief pairs the samples of its inputs by sample time. It is not safe for concurrent
/// use.
class Join {
    struct In {
        x::telem::DataType data_type;
        /// @brief the size of each sample, or 0 for a variable-density input.
        size_t density = 0;
        bool arrival_timed = false;
        /// @brief data, stamps, and alignments hold the added samples that next has not
        /// passed, from first on. Only an input that is aligned keeps alignments: the
        /// primary, or each input with no primary.
        std::vector<std::byte> data;
        std::vector<std::int64_t> stamps;
        std::vector<std::uint64_t> alignments;
        bool aligned = false;
        /// @brief the clock of each added sample, from first on, with no primary.
        std::vector<std::uint32_t> clocks;
        size_t first = 0;
        /// @brief the last stamp added, valid when added is true.
        std::int64_t last = 0;
        bool added = false;
        /// @brief the last stamp that load added, valid when loaded is true.
        std::int64_t loaded_to = 0;
        bool loaded = false;
        /// @brief the first pushed stamp, valid when pushed is true.
        std::int64_t pushed_from = 0;
        bool pushed = false;
        /// @brief the last sample at or before the last stamp that next passed, valid
        /// when full is true.
        std::vector<std::byte> held;
        std::int64_t held_stamp = 0;
        bool full = false;
        /// @brief the byte of data where each sample of a variable-density input
        /// starts, with its length prefix, from first on.
        std::vector<size_t> offsets;

        void hold(size_t k);
        /// @brief drops the added samples from sample at on, none of which next has
        /// passed.
        void truncate(size_t at);
        /// @brief keeps at most LOOK_BACK of the added samples at the newest stamp, the
        /// last one among them. Only the last one counts, and the intervals of a median
        /// between the others are all 0, so a longer stretch gives the same outputs.
        void trim();
        /// @brief drops the loaded samples from stamp on that next has not passed.
        void unload(std::int64_t stamp);
        [[nodiscard]] size_t start(size_t k) const;
        /// @brief reports whether the input holds a sample at or before stamp.
        [[nodiscard]] bool holds(std::int64_t stamp) const;
        /// @brief passes the next n samples and holds the last of them.
        void pass(size_t n);
        /// @brief reports whether the samples from from on are more than the input may
        /// keep.
        [[nodiscard]] bool over(size_t from) const;
        void bound();
        void compact();
        void set_newest(const x::telem::Series &data);
    };

    /// @brief holds the last intervals of an input.
    class Median {
        static constexpr size_t COUNT = 16;
        /// @brief the intervals, the oldest at next once there are COUNT, and the same
        /// ones in order, unless stale is true.
        std::array<std::int64_t, COUNT> last{};
        std::array<std::int64_t, COUNT> sorted{};
        size_t n = 0;
        size_t next = 0;
        bool stale = false;

        void sort();

    public:
        /// @brief adds an interval, in place of the oldest one when there are COUNT.
        void add(std::int64_t interval);
        /// @brief adds the interval from held, when there is one, to the first of the n
        /// stamps, and those between them.
        void
        extend(std::optional<std::int64_t> held, const std::int64_t *stamps, size_t n);
        /// @brief returns the lower of the two middle intervals, or none for fewer than
        /// 2.
        [[nodiscard]] std::optional<std::int64_t> low();
        /// @brief returns the median, rounded down, or none for fewer than 2 intervals.
        [[nodiscard]] std::optional<std::int64_t> median();
        /// @brief returns what median does once interval is added.
        [[nodiscard]] std::optional<std::int64_t> median_with(std::int64_t interval);
    };

    /// @brief what the alignment of an output takes from a sample.
    struct Counted {
        std::uint32_t clock = 0;
        std::uint64_t alignment = 0;
    };

    /// @brief the timing of an input of a join with no primary.
    struct Timed {
        /// @brief the intervals between samples, up to the held one.
        Median samples;
        /// @brief the intervals between pushes, and the time of the last push, or of
        /// the join's start before one.
        Median arrivals;
        std::int64_t arrived = 0;
        /// @brief the time from which its stop counts: arrived, moved on by the first
        /// pause of the fast inputs after it.
        std::int64_t quiet_from = 0;
        bool pushed = false;
        Counted held;

        /// @brief records a push at now.
        void arrive(std::int64_t now);
        /// @brief returns the first time at which the input has stopped if no samples
        /// of it arrive.
        [[nodiscard]] std::int64_t stops_at();
    };

    /// @brief an input that is fast. own is true when it has a sample at the stamp.
    struct Running {
        size_t place;
        std::int64_t median;
        bool own;

        /// @brief reports whether the input can lead beside one whose median is least.
        [[nodiscard]] bool leads(std::int64_t least) const {
            return 5 * this->median <= 7 * least;
        }
    };

    /// @brief the state of a join with no primary.
    struct Auto {
        /// @brief sets wake to when input i has stopped, unless it is earlier.
        void wake_for(size_t i);

        std::function<std::int64_t()> now;
        std::vector<Timed> inputs;
        /// @brief true once a fast input has pushed.
        bool started = false;
        /// @brief true when next can join samples of several inputs on one clock in
        /// bulk. window is the most samples that it looks at for that at once.
        bool bulk = false;
        size_t window = 0;
        /// @brief the last stamp that the join passed.
        std::int64_t passed = std::numeric_limits<std::int64_t>::min();
        /// @brief when the input that the next stamp waits for has stopped.
        std::optional<std::int64_t> wake;
        /// @brief buffers for the fast inputs that run at a stamp, for those that run
        /// at it if they send again in time, for the inputs that hold the newest sample
        /// on each clock, and for the samples that an alignment counts.
        std::vector<Running> running, unknown;
        std::vector<size_t> newest;
        std::vector<Counted> counted;
        /// @brief the clock of each input that times its samples.
        std::vector<std::uint32_t> clocks;
    };

    /// @brief the lead at a stamp. known is false when it depends on samples that the
    /// join does not have yet.
    struct Lead {
        std::optional<Running> input;
        bool known = true;
    };

    std::vector<In> inputs;
    size_t primary;
    /// @brief null when the join has a primary.
    std::unique_ptr<Auto> automatic;
    /// @brief the alignment of the last primary sample that got an output. joined is
    /// false when no sample did or a dropped stamp came after it.
    std::uint64_t last = 0;
    bool joined = false;

    Join(std::vector<In> inputs, size_t primary);

    [[nodiscard]] x::errors::Error
    validate(size_t i, const x::telem::Series &data, const x::telem::Series &t) const;
    void
    add(size_t i,
        const x::telem::Series &data,
        const x::telem::Series &t,
        size_t count,
        bool load);
    void
    load_before_push(size_t i, const x::telem::Series &data, const x::telem::Series &t);
    void next_stamp(Output &out);
    [[nodiscard]] size_t stretch(std::int64_t until) const;
    [[nodiscard]] bool shares(const In &in, std::int64_t stamp) const;
    [[nodiscard]] size_t
    shared_for(const In &in, const std::int64_t *stamps, size_t n, size_t from) const;
    void emit_stretch(size_t n, Output &out);
    void pass(std::int64_t stamp);
    bool add_missing(std::int64_t stamp, Output &out) const;
    void emit(size_t k, Output &out);
    void emit_held(std::uint64_t alignment, std::int64_t stamp, Output &out);
    /// @brief returns the end of a time range whose last stamp is stamp.
    [[nodiscard]] static std::int64_t after(std::int64_t stamp);
    void start_run(Output &out, std::uint64_t alignment, std::int64_t stamp) const;
    /// @brief reports whether a sample of in, from a load or a push, can repeat its
    /// last stamp.
    [[nodiscard]] bool repeats(const In &in, bool load, std::int64_t last) const;

    x::errors::Error automate(const Config &cfg);
    void next_automatic(std::int64_t until, Output &out);
    [[nodiscard]] std::optional<std::int64_t> earliest() const;
    bool add_absent(std::int64_t stamp, Output &out) const;
    void pass_all(std::int64_t stamp);
    [[nodiscard]] size_t together(std::int64_t until);
    void emit_together(size_t n, Output &out);
    [[nodiscard]] Lead lead(std::int64_t stamp);
    /// @brief returns the median interval of input i at the sample before position end.
    [[nodiscard]] std::optional<std::int64_t> median_at(size_t i, size_t end);
    /// @brief reports whether input i is fast at its newest sample.
    [[nodiscard]] bool fast(size_t i);
    /// @brief records a push of input i.
    void arrive(size_t i);
    /// @brief counts the stop time of each input that has not pushed from the first
    /// push of a fast one. So inputs that were all quiet since the join's start wait
    /// for each other. A push of a slow input, such as a button, does not restart
    /// them. next calls it, as an input can also become fast by a load after its push.
    void restart_stops();
    /// @brief leaves the pause that a push of input i ends out of the stop times. A
    /// pause is the time since the last push of a fast input, when i is fast and each
    /// fast input that has pushed is past its limit, which counts from quiet_from. An
    /// input that stopped before the pause stays stopped. Only the first pause after
    /// the last push of an input counts, or an input that sends in bursts would keep a
    /// dead one from its stop.
    void resume(size_t i, std::int64_t now);
    /// @brief reports whether the join waits for samples of input i: the input has not
    /// stopped, and no input keeps more pushed samples than it may.
    [[nodiscard]] bool waits(size_t i);
    /// @brief reports whether an input has a loaded sample between the last passed
    /// stamp and stamp that its first push can still bring. With no lead, that sample
    /// makes an output. It sets wake to when that input has stopped.
    [[nodiscard]] bool unsent(std::int64_t stamp);
    [[nodiscard]] bool on_one_clock(std::int64_t stamp) const;
    [[nodiscard]] std::uint64_t number(const std::optional<Running> &lead);
    /// @brief returns the alignment of an output that counted makes, in the order of
    /// their clocks. clocks holds the clock of each input: with more than one counted
    /// sample, the domain also changes when an input moves to another clock, as the sum
    /// of their sample indexes can fall.
    [[nodiscard]] static std::uint64_t number_of(
        const std::vector<Counted> &counted,
        const std::vector<std::uint32_t> &clocks
    );

public:
    /// @brief returns a Join of cfg, or a validation error when cfg is not complete.
    static std::pair<std::unique_ptr<Join>, x::errors::Error> create(Config cfg);

    /// @brief adds stored samples of input i, with their stamps in t. It skips each
    /// sample whose stamp is before the newest one. After a push of the input, it adds
    /// only the samples before the first pushed one, and none once next passed that
    /// one. A stored sample never gets an output of its own. The join loads no
    /// samples for an arrival-timed input, and none for the primary after its first
    /// push.
    x::errors::Error
    load(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief adds the samples of input i, with their stamps in t. The samples take
    /// the alignment of t. It skips each sample whose stamp does not follow the input's
    /// last, as a stream can repeat the samples that load added. An arrival-timed input
    /// keeps only its newest sample, and push ignores t. With no primary, a sample can
    /// also repeat the last stamp of a push, and the last of the samples at a stamp
    /// counts. The first push of an input then takes the place of the loaded samples
    /// from its first stamp on that next has not passed, so each of its samples can get
    /// an output.
    x::errors::Error
    push(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief appends to out a joined sample for each pushed primary stamp up to until.
    /// A caller passes the newest primary stamp, so no input is waited for. With no
    /// primary, it appends the outputs that AUTOMATIC says, up to until.
    void next(std::int64_t until, Output &out);

    /// @brief returns the stamp up to which next must pass so that no input keeps more
    /// than MOST samples or MOST_BYTES, or the least stamp when none does. A caller
    /// that holds next back passes it as until.
    [[nodiscard]] std::int64_t excess() const;

    /// @brief returns when a join with no primary has an output to make with no further
    /// push, or none. The caller then calls next at that time.
    [[nodiscard]] std::optional<std::int64_t> wake() const {
        return this->automatic ? this->automatic->wake : std::nullopt;
    }
};

}
