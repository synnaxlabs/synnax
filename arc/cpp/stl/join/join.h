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
#include <cstdint>
#include <memory>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

/// @brief pairs the inputs of a calculation by sample time. The output takes the stamps
/// and alignments of a primary input. Each other input holds its last sample at or
/// before each stamp, whatever the age of that sample. A primary stamp gets no output
/// while an input has no sample at or before it.
///
/// The join is live: it waits for no input, so a sample that arrives late counts only
/// for the primary stamps that come after it.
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

/// @brief configures a Join.
struct Config {
    /// @brief the inputs, in input order.
    std::vector<Input> inputs;
    /// @brief the index of the input whose stamps time the output.
    size_t primary = 0;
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
        /// passed, from first on. Only the primary keeps alignments.
        std::vector<std::byte> data;
        std::vector<std::int64_t> stamps;
        std::vector<std::uint64_t> alignments;
        size_t first = 0;
        /// @brief the last stamp added, valid when added is true.
        std::int64_t last = 0;
        bool added = false;
        /// @brief the last stamp that load added before a push, valid when loaded is
        /// true.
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
        [[nodiscard]] size_t start(size_t k) const;
        /// @brief reports whether the input holds a sample at or before stamp.
        [[nodiscard]] bool holds(std::int64_t stamp) const;
        /// @brief passes the next n samples and holds the last of them.
        void pass(size_t n);
        void bound();
        void compact();
        void set_newest(const x::telem::Series &data);
    };

    std::vector<In> inputs;
    size_t primary;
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
    void start_run(Output &out, std::uint64_t alignment, std::int64_t stamp) const;

public:
    /// @brief returns a Join of cfg, or a validation error when cfg is not complete.
    static std::pair<std::unique_ptr<Join>, x::errors::Error> create(Config cfg);

    /// @brief adds stored samples of input i, with their stamps in t. It skips each
    /// sample whose stamp is before the newest one. After a push of the input, it adds
    /// only the samples before the first pushed one, and none once next passed that
    /// one. A stored sample of the primary never gets an output. The join loads no
    /// samples for an arrival-timed input, and none for the primary after its first
    /// push.
    x::errors::Error
    load(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief adds the samples of input i, with their stamps in t. The samples take
    /// the alignment of t. It skips each sample whose stamp does not follow the input's
    /// last, as a stream can repeat the samples that load added. An arrival-timed input
    /// keeps only its newest sample, and push ignores t.
    x::errors::Error
    push(size_t i, const x::telem::Series &data, const x::telem::Series &t);

    /// @brief appends to out a joined sample for each pushed primary stamp up to until.
    /// A caller passes the newest primary stamp, so no input is waited for.
    void next(std::int64_t until, Output &out);
};

}
