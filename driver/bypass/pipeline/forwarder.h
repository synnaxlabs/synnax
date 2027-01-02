// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <deque>
#include <functional>
#include <iterator>
#include <limits>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/thread/thread.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/outage.h"
#include "driver/control/state.h"
#include "driver/pipeline/acquisition.h"
#include "driver/spool/drainer.h"
#include "driver/spool/spool.h"

namespace driver::bypass::pipeline {
/// @brief an estimate of the bookkeeping bytes that one heap allocation costs.
constexpr size_t ALLOCATION_OVERHEAD = 32;
/// @brief the bytes a queued frame holds in addition to its series.
constexpr size_t FRAME_OVERHEAD = sizeof(x::telem::Frame) +
                                  sizeof(std::vector<synnax::channel::Key>) +
                                  sizeof(std::vector<x::telem::Series>) +
                                  4 * ALLOCATION_OVERHEAD;
/// @brief the bytes a queued series holds in addition to its samples.
constexpr size_t SERIES_OVERHEAD = sizeof(x::telem::Series) +
                                   sizeof(synnax::channel::Key) +
                                   2 * ALLOCATION_OVERHEAD;
/// @brief the spool cannot start a segment yet, such as before the Driver gets the
/// channels of the task from the Core. The frames then wait in the queue.
inline const x::errors::Error SPOOL_UNREADY("bypass.spool_unready", "");

/// @brief the bytes a queued authority change holds in addition to its keys and
/// authorities.
constexpr size_t AUTHORITIES_OVERHEAD = sizeof(::driver::pipeline::Authorities) +
                                        2 * ALLOCATION_OVERHEAD;

/// @brief the size of the largest message that the Core receives.
constexpr size_t MAX_MESSAGE_SIZE = size_t{32} * 1024 * 1024;

/// @brief returns the channels of a frame that the subject of a forwarder may write.
/// Called from the forwarder thread and from spill threads, at the same time.
using Filter = std::function<x::telem::Frame(const x::telem::Frame &)>;

/// @brief a frame after the filter of a forwarder, with the channels that the filter
/// dropped from it. The spool keeps both, so the drainer sends whole groups.
struct Kept {
    x::telem::Frame frame;
    std::vector<std::uint32_t> dropped;
};

/// @returns kept, the channels of fr that the filter kept, with the channels of fr
/// that kept lacks.
inline Kept kept_of(const x::telem::Frame &fr, x::telem::Frame kept) {
    Kept out{.frame = std::move(kept)};
    if (out.frame.empty() || out.frame.size() == fr.size()) return out;
    for (const auto key: *fr.channels)
        if (!out.frame.contains(key)) out.dropped.push_back(key);
    return out;
}

/// @returns the later of a and b, or the one that holds a value.
inline std::optional<x::telem::Timestamp> latest(
    const std::optional<x::telem::Timestamp> a,
    const std::optional<x::telem::Timestamp> b
) {
    if (!a) return b;
    if (!b) return a;
    return std::max(*a, *b);
}

/// @brief the frames that a full queue sent to the spool. They go to the Core at the
/// place of their Spill in the queue.
struct Spill {
    std::mutex mu;
    std::condition_variable cv;
    /// @brief a frame of pending.
    struct Pending {
        x::telem::Frame frame;
        /// @brief true when the channels of the frame were checked at its write, so
        /// the spill does not filter it.
        bool filtered = false;
        /// @brief the channels that the task held at the write, when not all of them.
        /// The spill stores these.
        std::optional<x::telem::Frame> held;
        /// @brief the channels that the filter dropped from the frame at its write.
        std::vector<std::uint32_t> dropped;
    };
    /// @brief the frames that the spill thread has not yet stored.
    std::deque<Pending> pending;
    /// @brief the bytes of pending and of the frames the spill thread stores now.
    size_t pending_bytes = 0;
    /// @brief true once the forwarder thread ends the spill. Writes then go to the
    /// queue again.
    bool ending = false;
    /// @brief guards before, and is held while the spill thread filters a frame.
    std::mutex filter_mu;
    /// @brief the filter from before the first authority change after the spill
    /// started, or null before that change. Every frame of the spill came before it.
    Filter before;
    /// @brief the held spool writer of the frames. Only the spill thread uses it.
    std::unique_ptr<spool::Writer> writer;
    /// @brief the error of the first frame that the spool refused since it last took
    /// one. The spill logs it once.
    x::errors::Error err;
    /// @brief the first failed close of a held writer, which the forwarder shows on
    /// the task status once the spill ends.
    x::errors::Error close_err;
    /// @brief the held segments of the closed writer that are not yet sent.
    std::deque<std::uint64_t> keys;
    /// @brief the end of the newest frame in keys, when the forwarder knows it.
    std::optional<x::telem::Timestamp> end;
    /// @brief the frames after keys that the spool refused. They go to the Core after
    /// keys.
    std::deque<Kept> unstored;
    /// @brief true once the spool refuses a frame of the spill. Later writes then go
    /// to the queue, or to a new spill.
    std::atomic<bool> refused = false;
    /// @brief true once the spill thread stores a frame that lacks channels that the
    /// authority filter dropped. Read only after the spill thread ends.
    bool dropped = false;
    /// @brief encodes and stores pending in the spool.
    std::thread thread;
};

/// @brief a held spool segment that the forwarder cannot read yet. The forwarder
/// keeps the segment held, backs off, and reads it again before its next open. After
/// ForwarderConfig::read_attempts failed reads, it gives the segment to the drainer
/// with SPILL_SHARED.
inline const x::errors::Error SPILL_UNREAD("bypass.spill_unread", "");

/// @brief a replayed frame that the Core refused as an overlap, so the Core holds it,
/// or as not valid. The forwarder opens a new writer at once and goes on after it.
/// When the replay does not know which frame the Core holds or refused, it marks the
/// frames since its last commit, and the new writer commits each of them alone.
inline const x::errors::Error SPILL_STORED("bypass.spill_stored", "");

/// @brief a held spool segment that the forwarder gave to the drainer, because it
/// failed to read it ForwarderConfig::read_attempts times. The forwarder opens a new
/// writer that starts at the next frame it sends.
inline const x::errors::Error SPILL_SHARED("bypass.spill_shared", "");

/// @brief a spill with frames that lack channels that the authority filter dropped. The
/// forwarder gives its segments to the backlog writer, which sends whole groups, and
/// opens a new live writer that starts at the next frame it sends. Also a frame of that
/// kind that the spool refused, after the live writer sent a frame, so the new live
/// writer holds no time when the frame goes to the Core through a writer of its own.
/// Also a spill that the Core streamed and did not store, because its disk is full.
inline const x::errors::Error SPILL_BACKLOG("bypass.spill_backlog", "");

/// @brief a backlog replay that sent its slice of frames and committed them, so the
/// forwarder sends live frames before the next slice.
inline const x::errors::Error SPILL_YIELD("bypass.spill_yield", "");

/// @brief the refusals of an open or a commit that reaches a time range another writer
/// holds.
inline const std::vector HELD{x::errors::HELD, x::errors::HELD_WRITE};

/// @returns true when err shows that the spool can never take a frame, as the frame
/// is too large or does not match the channels of its segment.
inline bool never_spooled(const x::errors::Error &err) {
    return err.matches(spool::TOO_LARGE) || err.matches(spool::MISMATCH);
}

/// @brief the bytes a queued Spill holds.
constexpr size_t SPILL_OVERHEAD = sizeof(Spill) + 2 * ALLOCATION_OVERHEAD;

/// @returns bytes as a whole number of the largest unit that holds it, such as
/// "128 KB".
inline std::string format_size(const size_t bytes) {
    constexpr size_t KB = 1024;
    if (bytes >= KB * KB * KB) return std::to_string(bytes / (KB * KB * KB)) + " GB";
    if (bytes >= KB * KB) return std::to_string(bytes / (KB * KB)) + " MB";
    if (bytes >= KB) return std::to_string(bytes / KB) + " KB";
    return std::to_string(bytes) + " B";
}

/// @brief shows a warning on a task status, or stops showing it when message is empty.
using Warn = std::function<
    void(const std::string &message, const std::string &description)>;

/// @brief counts the frames that a Forwarder dropped, by cause.
struct Drops {
    /// @brief frames dropped because the queue budget was full while the Core was
    /// unreachable.
    size_t full = 0;
    /// @brief frames still queued when the task stopped.
    size_t stopped = 0;
    /// @brief frames still queued when a Core error stopped the forwarder.
    size_t failed = 0;
    /// @brief frames that the spool can never take, as they are too large or do not
    /// match the channels of their segment, spilled frames that the spool refused
    /// while the Core was unreachable, and queued frames that lack channels when
    /// neither the full disk of the Core nor the spool takes them.
    size_t unspooled = 0;
    /// @brief replayed frames in a commit that the Core took without control of all
    /// of their channels, so it may have dropped them.
    size_t uncontrolled = 0;
    /// @brief replayed frames that the Core refused as not valid, such as frames older
    /// than ones it holds, and frames that are too large for it.
    size_t refused = 0;
    /// @brief frames that the live writer sent with no confirmed commit when a Core
    /// error ended the writer, which the forwarder cannot send again without a spool.
    /// The Core may hold some of them.
    size_t unconfirmed = 0;

    /// @returns the frames dropped for any cause, which is zero only when
    /// nothing dropped.
    [[nodiscard]] size_t total() const {
        return this->full + this->stopped + this->failed + this->unspooled +
               this->uncontrolled + this->refused + this->unconfirmed;
    }
};

/// @brief returns the header of each spool segment of one forwarder. Called from the
/// forwarder thread, and from a writing thread while the queue is full.
using SegmentHeader = std::function<std::pair<spool::Header, x::errors::Error>()>;

/// @brief reads the time range of the stored data of channels that holds time. A
/// cancel of canceler ends the read with an error.
/// @returns none when no stored data holds time, or an error when the read fails.
using ReadStored = std::function<
    std::pair<std::optional<x::telem::TimeRange>, x::errors::Error>(
        const std::vector<std::uint32_t> &channels,
        x::telem::Timestamp time,
        const std::shared_ptr<freighter::Canceler> &canceler
    )>;

/// @brief reads the times of the samples that the Core stores on each channel of
/// bounds, within its range. types holds the data type of each one. A cancel of
/// canceler ends the read with an error.
using ReadTimes = std::function<std::pair<spool::StoredTimes, x::errors::Error>(
    const spool::ChannelBounds &bounds,
    const std::unordered_map<std::uint32_t, x::telem::DataType> &types,
    const std::shared_ptr<freighter::Canceler> &canceler
)>;

/// @brief receives the holders of the channels of an authority change once the Core
/// applied it. Called from the forwarder thread.
using OnHolders = std::function<
    void(const std::vector<x::control::State<synnax::channel::Key>> &)>;

/// @brief configures a Forwarder.
struct ForwarderConfig {
    /// @brief the bytes that queued frames and authority changes hold, overhead
    /// included. Forwarders that share it share one cap. A write past it goes to the
    /// spool. Without a spool, it waits for space while the Core writer is open, and
    /// otherwise drops its frame, the newest one, and counts it. While the spool
    /// refuses frames, it also waits while the Core writer is open.
    std::shared_ptr<Budget> budget = std::make_shared<Budget>(
        OutageConfig{}.queue_size
    );
    /// @brief the shortest time between two reports of a new drop count. While it backs
    /// off from a transient Core error, the forwarder also reports at this interval.
    x::telem::TimeSpan drop_report_interval = OutageConfig{}.drop_report_interval;
    /// @brief the longest time that close() sends queued ops to the Core. It spools
    /// what is left after it, or drops and counts it without a spool, and ends a write
    /// or close that blocks on the Core.
    x::telem::TimeSpan drain_timeout = OutageConfig{}.drain_timeout;
    /// @brief the shortest time between two commits of a spill replay. Each commit
    /// syncs the read offset to the disk. The live writer also commits once this long
    /// passes and it has sent the frames it took from the queue, so the Core confirms
    /// them.
    x::telem::TimeSpan commit_interval = x::telem::SECOND;
    /// @brief the most frames between two commits of a spill replay or of the live
    /// writer. After a lost Core writer, the Core can hold the frames since the last
    /// commit. The next writer finds the first frame that the Core does not hold by a
    /// binary search, with about log2(commit_frames) opens.
    size_t commit_frames = 65536;
    /// @brief the longest time that the backlog writer sends frames of an outage
    /// before it commits and lets the live writer send new frames.
    x::telem::TimeSpan backlog_slice = 50 * x::telem::MILLISECOND;
    /// @brief how long the backlog writer waits while another writer holds the time
    /// range of its frames. Past it, the forwarder drops and counts those frames. Also
    /// how long it waits for the drainer while the drainer does not move its earliest
    /// mark on the channels. Past it, the backlog writer stops waiting for the drainer.
    x::telem::TimeSpan held_wait = 5 * x::telem::MINUTE;
    /// @brief warns while the queue lags, as report() says. Once a frame drops, it
    /// reports the drop count instead, or with a spool fault that it reports first,
    /// and leaves the final count when the forwarder closes. Called from the
    /// forwarder thread only.
    Warn warn;
    /// @brief called from the forwarder thread once the live Core writer opens with
    /// the newest authorities: at the open, or once it sends the authority changes
    /// that the task queued before the open. The writer opens at the newest authority
    /// of an outage, and sends no authority change of the outage, so the backlog of the
    /// outage does not hold back the call.
    std::function<void()> on_open;
    /// @brief called from the forwarder thread each time a Core writer fails to open,
    /// and each time an open one closes, fails, or loses its stream.
    std::function<void()> on_close;
    /// @brief the backoff from a transient Core error. The forwarder retries with no
    /// limit, so only the intervals apply.
    x::breaker::Config breaker{
        .base_interval = OutageConfig{}.reopen_interval,
        .scale = 1.1f,
        .max_interval = OutageConfig{}.max_reopen_interval,
    };
    /// @brief how long the forwarder reopens a Core writer that the Core refuses
    /// because another writer holds its control subject, from the first refusal. Past
    /// it, the refusal stops the forwarder.
    x::telem::TimeSpan subject_wait = ::driver::pipeline::SUBJECT_WAIT;
    /// @brief stores the frames that the Core cannot take yet. While it backs off from
    /// the Core, the forwarder stores its queued frames there, and after the next open
    /// a backlog writer sends them beside the live writer. While the queue is full,
    /// writes go there, and the forwarder sends them in their place in the queue. When
    /// it stops, a drainer gets what is left. Null drops and counts them.
    std::shared_ptr<spool::Spool> spool;
    /// @brief the header of each segment. Required with a spool.
    SegmentHeader segment_header;
    /// @brief the bytes of frames that a spill holds in memory until its thread
    /// stores them. Past it, a write waits for the disk.
    size_t spill_size = OutageConfig{}.spill_size;
    /// @brief the failed opens or reads of a held spool segment after which the
    /// forwarder gives the segment to the drainer and goes on without it. The next Core
    /// writer then starts at the first frame after the segment, so the drainer can
    /// write the segment in the gap.
    size_t read_attempts = 3;
    /// @brief reads the stored range of a replayed frame that the Core refused, so the
    /// replay skips and counts the spooled frames in that range with one reopen. Null,
    /// or a failed read, skips one frame per reopen.
    ReadStored read_stored;
    /// @brief reads the stored times of a channel, so the forwarder skips only the
    /// spooled frames that the Core stores after the Core refuses a replay as an
    /// overlap, and drops and counts the frames that it refuses. Null takes an overlap
    /// at the start of a frame to mean that the Core holds the frame.
    ReadTimes read_times;
    /// @brief keeps the channels of a frame that the forwarder may write, before the
    /// frame goes to the spool, and before a write queues it while the Core is
    /// unreachable. Null keeps all of them.
    Filter filter;
    /// @brief the least time the Core takes no op before writes stop waiting for it,
    /// once it has sent an op. The bound is longer for a Core slower than an eighth of
    /// it per op.
    x::telem::TimeSpan stall_floor = 2 * x::telem::MILLISECOND;
    /// @brief the bytes of a frame, overhead included, past which a write splits it
    /// between its time groups. The Core refuses a frame that does not fit in one
    /// message.
    size_t max_frame_size = MAX_MESSAGE_SIZE;
    /// @brief how long a task shows that it lags after a write waits for the queue to
    /// drain.
    x::telem::TimeSpan paced_lag = x::telem::SECOND;
    /// @brief the clock that times each op the Core takes, each live commit, the stall
    /// bound, the waits of paced writes, held_wait, the slices of a replay, and the
    /// time between live overlaps.
    std::function<std::chrono::steady_clock::time_point()>
        clock = std::chrono::steady_clock::now;
};

/// @brief delivers a task's frames and authority changes to the Core in order, on its
/// own thread. While the Core writer is open, a task waits on the Core as it would on
/// a direct Core writer while the Core has paced ops to send. It waits for paced ops
/// at most stall(), and not at all on a Core that takes no op for stall(). It opens and
/// reopens the Core writer after a transient Core error, also when the stream of an
/// idle writer fails, and for up to ForwarderConfig::subject_wait while the Core
/// refuses it for its control subject. While it backs off, it stores what the Core did
/// not take in held spool segments. After the next open, a persist-only backlog writer
/// sends them beside the live writer, so newer frames do not wait for them, and the
/// live writer opens at the newest authority of the outage. When it stops, the drainer
/// gets those segments. While the queue is full,
/// writes go to the spool, and the forwarder sends them to the Core in their place in
/// the queue. Without a spool, or while the spool refuses frames, a task also waits on
/// the Core while the queue is full and the Core writer is open. Once the spool
/// refuses frames while the Core is unreachable, writes to a full queue drop until a
/// Core writer opens. Any other Core error stops it, drops and counts what it holds,
/// and its next write returns that error. All methods are safe to call from one task
/// thread.
class Forwarder {
    using Op = std::variant<
        x::telem::Frame,
        ::driver::pipeline::Authorities,
        std::shared_ptr<Spill>>;

    /// @brief the live frames that the forwarder sends before a commit confirms that
    /// the Core took them: at most MAX_UNCONFIRMED_FRAMES, and MAX_UNCONFIRMED_BYTES
    /// and one more frame unless fewer than MIN_UNCONFIRMED_FRAMES. One commit is out
    /// at a time. The frames sent after it have these bounds too, and at a bound the
    /// sends stop until the Core answers. So while the last commit took SLOW_COMMIT, as
    /// when it waits for a disk, the bound is SLOW_UNCONFIRMED_BYTES. A larger bound
    /// cycles through more memory, so it does not pay while commits are fast. The
    /// budget does not count these frames. Once the frames that all forwarders of the
    /// budget hold this way reach a 1/UNCONFIRMED_SHARE part of it,
    /// MAX_UNCONFIRMED_BYTES bounds each forwarder, whatever its commits take and
    /// however few its frames.
    static constexpr size_t MAX_UNCONFIRMED_BYTES = size_t{512} * 1024;
    static constexpr size_t SLOW_UNCONFIRMED_BYTES = size_t{2} * 1024 * 1024;
    static constexpr std::chrono::nanoseconds SLOW_COMMIT{1'000'000};
    static constexpr size_t MAX_UNCONFIRMED_FRAMES = 1024;
    static constexpr size_t MIN_UNCONFIRMED_FRAMES = 16;
    static constexpr size_t UNCONFIRMED_SHARE = 16;
    /// @brief the most bytes of sent frames that wait for the task thread to reuse. A
    /// commit of frames of up to 128 KB fits, so the task thread reuses each of them.
    /// take() moves the confirmed frames into spent up to this bound, and frees the
    /// rest.
    static constexpr size_t MAX_SPENT_BYTES = SLOW_UNCONFIRMED_BYTES +
                                              MAX_UNCONFIRMED_BYTES;
    /// @brief how long the forwarder thread polls for an op before it sleeps. It polls
    /// only while ops come closer together than this.
    static constexpr std::chrono::nanoseconds SPIN = std::chrono::microseconds(50);
    /// @brief what stall() returns before the Core sends its first op, which can take
    /// much longer than the ops after it.
    static constexpr std::chrono::nanoseconds FIRST_STALL = std::chrono::milliseconds(
        50
    );
    /// @brief how many times the average op cost stall() returns, when that is more
    /// than stall_floor.
    static constexpr int64_t STALL_COSTS = 8;
    /// @brief how many ops in a row must take stall() or longer before the Core
    /// counts as slower, not stalled.
    static constexpr int64_t SLOW_RUN = 3;
    /// @brief a live refusal within this time of the last one stops the forwarder, as
    /// the Core then refuses each frame that it sends. A live overlap within this time
    /// of the last one waits before the next open.
    static constexpr std::chrono::nanoseconds REFUSAL_WINDOW = std::chrono::minutes(1);
    /// @brief the description of a lag from a write that waits for the queue to drain.
    static constexpr auto PACED_DESCRIPTION =
        "The Core takes frames more slowly than this task writes them, so the task "
        "waits for the Core.";

    /// @brief the bytes of spooled frames after which one send of missing samples ends,
    /// so the live writer sends new frames between two sends.
    static constexpr size_t MAX_MISSING_BYTES = size_t{4} * 1024 * 1024;

    /// @brief the parts of an entry that most frames do not need.
    struct Extra {
        /// @brief for an authority change, the filter of the frames queued before it.
        /// Null uses the filter of the forwarder.
        Filter before;
        /// @brief for a frame of which the task held some channels at the write,
        /// those channels.
        x::telem::Frame held;
        /// @brief for a frame that the write filtered, the channels that the filter
        /// dropped.
        std::vector<std::uint32_t> dropped;
        /// @brief for an authority change that the Core must confirm, what takes the
        /// holders after it.
        OnHolders on_holders;
    };

    /// @brief which channels of a frame the task held at its write. The spool keeps
    /// those and does not filter the frame, since a hand-off of another task after
    /// the write must not drop it. The Core gets the whole frame.
    enum class Held : std::uint8_t {
        /// @brief the write did not check, so the spool filters the frame.
        UNCHECKED,
        ALL,
        /// @brief the channels in Extra::held.
        SOME,
        NONE,
    };

    struct Entry {
        Op op;
        size_t bytes;
        /// @brief a pointer, so a frame entry stays small and a plain move on the
        /// write path.
        std::unique_ptr<Extra> extra;
        Held held = Held::UNCHECKED;

        [[nodiscard]] const Filter *before() const {
            return this->extra != nullptr && this->extra->before ? &this->extra->before
                                                                 : nullptr;
        }

        [[nodiscard]] bool filtered() const { return this->held != Held::UNCHECKED; }
    };

    std::shared_ptr<::driver::pipeline::WriterFactory> server;
    synnax::framer::WriterConfig config;
    const std::shared_ptr<Budget> budget;
    const std::chrono::nanoseconds drop_report_interval;
    const std::chrono::nanoseconds drain_timeout;
    const std::chrono::nanoseconds commit_interval;
    const size_t commit_frames;
    const std::chrono::nanoseconds backlog_slice;
    const std::chrono::nanoseconds held_wait;
    const Warn warn;
    /// @brief the description of the warning that the queue lags.
    const std::string lag_description;
    const std::function<void()> on_open;
    const std::function<void()> on_close;
    const x::breaker::Config backoff;
    const x::telem::TimeSpan subject_wait;
    const std::shared_ptr<spool::Spool> spool;
    const SegmentHeader segment_header;
    const size_t spill_size;
    const size_t read_attempts;
    const Filter filter;
    const std::chrono::nanoseconds stall_floor;
    const std::chrono::nanoseconds paced_lag;
    const std::function<std::chrono::steady_clock::time_point()> clock;

    // Only the forwarder thread touches these.
    size_t failures = 0;
    ::driver::pipeline::SubjectRefusals refusals;
    bool lagging = false;
    std::string shown_message;
    std::string shown_description;
    std::chrono::steady_clock::time_point drops_shown_at;
    /// @brief the drop count that the task status shows, from drops_description.
    std::string drops_shown;
    /// @brief the held spool segment of the current outage.
    std::unique_ptr<spool::Writer> segment;
    /// @brief the held segments of past outages and spills that the Core has not
    /// taken, as spill runs, and the authority changes between them, oldest first.
    /// Before the next open, the runs move to backlog, and the changes set the
    /// authority of the open.
    std::deque<Op> outage;
    /// @brief the segments of past outages and of the restart claim, oldest first,
    /// which the backlog writer sends beside the live writer. Null when there are none.
    std::shared_ptr<Spill> backlog;
    /// @brief the synnax::framer::PersistOnly writer that sends backlog. Null while
    /// closed.
    std::unique_ptr<::driver::pipeline::Writer> backlog_writer;
    /// @brief the time of the next try of the backlog writer.
    std::chrono::steady_clock::time_point backlog_at;
    /// @brief the tries of the backlog writer in succession that found the disk of the
    /// Core full.
    size_t full_tries = 0;
    /// @brief when another writer began to hold the time range of the backlog, or
    /// none while no writer holds it.
    std::optional<std::chrono::steady_clock::time_point> held_since;
    /// @brief the earliest mark of the drainer that the backlog waits for, and when
    /// the backlog began to wait for it. None while only the drainer does not block it.
    std::optional<x::telem::Timestamp> drainer_mark;
    std::chrono::steady_clock::time_point drainer_since;
    /// @brief true once the drainer kept its mark for held_wait while the backlog
    /// waited for it. The backlog then stops waiting for the drainer until it ends.
    bool drainer_expired = false;
    /// @brief true once a hold outlasted held_wait. The backlog writer then commits
    /// each frame alone, and the forwarder drops each frame that the Core refuses.
    bool held_expired = false;
    /// @brief true once the forwarder dropped a frame of an expired hold, so the next
    /// commit of the backlog writer is past the held range and ends the hold.
    bool held_dropped = false;
    /// @brief the frames that the Core refused at the last hold.
    size_t held_frames = 0;
    /// @brief true once the forwarder claimed the segments of its task.
    bool claimed = false;
    /// @brief the segment header that the claim used.
    std::optional<spool::Header> header;
    /// @brief the error that kept the last frame out of the spool. The task status
    /// shows a refusal until a frame goes to the spool or a Core writer opens.
    x::errors::Error spool_err;
    /// @brief the failed sync or close of a spool segment, after which spooled frames
    /// can be lost. The task status shows it until drop_report_interval passes or a
    /// later segment syncs and closes.
    x::errors::Error sync_err;
    std::chrono::steady_clock::time_point sync_failed_at;
    /// @brief the held segment that failed the last read, and its failed reads.
    std::uint64_t unread_key = 0;
    size_t unread_count = 0;
    /// @brief true when the last search of skip_held ended with no result.
    bool search_failed = false;
    /// @brief the failed close of a spill segment, after which frames written while
    /// the queue was full can be lost. The task status shows it until
    /// drop_report_interval passes.
    x::errors::Error spill_close_err;
    std::chrono::steady_clock::time_point spill_failed_at;
    /// @brief true once a sync of the current segment failed.
    bool segment_failed = false;

    /// @brief the entries that the forwarder thread took from the queue and sends.
    std::deque<Entry> batch;
    /// @brief the frames of batch that went to the Core, which take() moves to spent.
    std::vector<Entry> sent;
    /// @brief the ops that the live writer sent and no commit confirmed. The client
    /// reports a Core error at a later write, and the Core takes no write after the
    /// error, so a live overlap or refusal spools them again.
    std::deque<Entry> unconfirmed;
    /// @brief the bytes of the frames of unconfirmed.
    size_t unconfirmed_bytes = 0;
    /// @brief the ops at the front of unconfirmed that the commit of commit_id covers,
    /// or 0 while no commit is out. Its answer confirms only these.
    size_t committing = 0;
    /// @brief the bytes of the frames of committing.
    size_t committing_bytes = 0;
    /// @brief the count of the commits that confirm_due started.
    std::uint64_t commit_id = 0;
    /// @brief when the commit of commit_id started.
    std::chrono::steady_clock::time_point commit_started;
    /// @brief true once the last commit of the open live writer took SLOW_COMMIT.
    bool slow_commit = false;
    /// @brief when the Core last confirmed a live commit, or the live writer opened.
    std::chrono::steady_clock::time_point confirmed_at;
    /// @brief frames that went to the Core, which writes reuse. Only the task thread
    /// touches it.
    std::vector<x::telem::Frame> reusable;

    std::mutex mu;
    std::condition_variable cv;
    std::deque<Entry> queue;
    /// @brief the commit_id of the last commit that the Core confirmed.
    std::uint64_t answered_id = 0;
    /// @brief when the Core confirmed it.
    std::chrono::steady_clock::time_point answered_at;
    /// @brief frames that went to the Core, which the task thread reuses. The task
    /// thread then allocates and frees its frames, and it alone counts the references
    /// to the series buffers it shares with its caller.
    std::vector<Entry> spent;
    /// @brief the bytes that spent holds, at most MAX_SPENT_BYTES.
    size_t spent_bytes = 0;
    /// @brief true while spent holds frames, so a write skips mu when it holds none.
    std::atomic<bool> has_spent = false;
    /// @brief the bytes that queue and batch hold, which budget also counts. Changed
    /// only under mu, except that the forwarder thread subtracts each op it sends.
    std::atomic<size_t> queue_bytes = 0;
    /// @brief the ops that queue and batch hold, which change with queue_bytes.
    std::atomic<size_t> queue_ops = 0;
    /// @brief the ops at the front of the queue that came while the Core was
    /// unreachable. Their bytes stay stranded in the budget until they are sent, and
    /// writes do not wait for them to drain.
    std::atomic<size_t> backlog_ops = 0;
    /// @brief the bytes of the backlog ops.
    std::atomic<size_t> backlog_bytes = 0;
    /// @brief the ops at the front of the queue that writes do not wait for: the
    /// backlog, and the ops that queue behind it while it drains.
    std::atomic<size_t> unpaced_ops = 0;
    /// @brief true once a write does not fit in the budget, until report() reads it.
    std::atomic<bool> waited = false;
    /// @brief true while the forwarder thread waits for an op.
    bool idle = false;
    /// @brief true while a spooled backoff waits for an op, so the first op wakes it.
    bool spool_waiting = false;
    /// @brief the Spill at the end of the queue, which takes the writes while the
    /// queue is full. Null when writes go to the queue.
    std::shared_ptr<Spill> spill;
    /// @brief true while spill is set, so a write skips mu when it is not. It changes
    /// only under mu with spill, and only the task thread sets it to true.
    std::atomic<bool> spilling = false;
    /// @brief the spills whose spill thread may still filter frames, until end_spill
    /// joins it. An authority change pins its before filter on each of them.
    std::vector<std::shared_ptr<Spill>> filtering;
    /// @brief the open Core writer, which close() cancels at the drain deadline.
    ::driver::pipeline::Writer *current = nullptr;
    /// @brief ends the Core open in progress, which close() cancels at the drain
    /// deadline. Null between opens.
    std::shared_ptr<freighter::Canceler> opening;
    /// @brief ends the open of the backlog writer and each call on it, which close()
    /// cancels at the drain deadline. Null while there is no backlog writer.
    std::shared_ptr<freighter::Canceler> backlog_canceler;
    /// @brief true once the forwarder thread ends.
    bool done = false;
    std::condition_variable done_cv;
    /// @brief true while a Core writer is open, so a write to a full queue waits, or
    /// goes to a spill with a spool. Changed only under mu. While it is false, the
    /// budget counts the bytes of the queue as stranded.
    std::atomic<bool> reachable = false;
    /// @brief true once interrupt() ends the writes that wait for space.
    std::atomic<bool> interrupted = false;
    /// @brief true while a spill holds frames that the spool refused. A write to a full
    /// budget then waits for the Core, as without a spool.
    std::atomic<bool> spill_refused = false;
    /// @brief true once the spool refuses a spill while the Core is unreachable. A
    /// write to a full budget then drops in place of a new spill, until a Core writer
    /// opens.
    std::atomic<bool> spool_refused = false;
    /// @brief true while a write waits for the queue to drain.
    std::atomic<bool> pacing = false;
    /// @brief the steady clock time at which a write last waited for the queue to
    /// drain, in nanoseconds.
    std::atomic<int64_t> paced_at{std::numeric_limits<int64_t>::min() / 2};
    /// @brief signals a write that waits for the queue to drain. Used with mu.
    std::condition_variable paced;
    /// @brief the steady clock time of the last op the Core took, in nanoseconds.
    std::atomic<int64_t> progressed{0};
    /// @brief the average time the Core takes to send one op, in nanoseconds.
    std::atomic<int64_t> op_cost{0};
    /// @brief true until the forwarder thread sends the first op of a Core writer,
    /// which does not count toward op_cost. Only the forwarder thread touches it.
    bool first_op = true;
    /// @brief true once the live writer may have sent a frame. The Core then holds the
    /// time from that frame on for the writer until it closes. Only the forwarder
    /// thread touches it.
    bool live_claimed = false;
    /// @brief the ops in a row that took stall() or longer. Only the forwarder thread
    /// touches it.
    int64_t slow_ops = 0;
    /// @brief how many ops op_cost averages over, about, so one slow op moves it
    /// little.
    static constexpr int64_t COST_WEIGHT = 64;
    /// @brief the time between the last two ops that entered the queue, in nanoseconds.
    std::atomic<int64_t> gap{std::numeric_limits<int64_t>::max()};
    /// @brief when the last op entered the queue. Changed only under mu.
    std::chrono::steady_clock::time_point last_queued;
    Drops drops;
    /// @brief drops.total(), which report() reads without mu.
    std::atomic<size_t> dropped_total = 0;
    /// @brief the frames this forwarder dropped at the cap, for its log.
    size_t cap_drops = 0;
    bool closing = false;
    /// @brief the steady clock time at which close() stops sending, in nanoseconds.
    std::atomic<int64_t> close_deadline{std::numeric_limits<int64_t>::max()};
    /// @brief set once the stream of the open Core writer ends.
    bool lost = false;
    /// @brief set by retry() to end a backoff early.
    bool retrying = false;
    x::errors::Error err = x::errors::NIL;
    bool settled = false;
    std::condition_variable settled_cv;
    /// @brief ends the first open, which opened() waits on. Null after it.
    std::shared_ptr<freighter::Canceler> open_canceler;
    // The members below are off the live path, so they sit after the ones it uses.
    /// @brief the last range that refuse_range recorded for each time group.
    std::vector<std::pair<std::uint32_t, x::telem::TimeRange>> refused_ranges;
    /// @brief the read offset after the last frame that refuse_group counted, by
    /// segment and group, so a frame that goes again counts each group once.
    std::map<std::pair<std::uint64_t, std::uint32_t>, std::uint64_t> refused_ends;
    const ReadStored read_stored;
    const ReadTimes read_times;
    /// @brief orders the frames of an outage on each channel across the forwarders
    /// and the drainer of the spool. Null without a spool.
    spool::Order *const order;
    /// @brief the owner of the marks of this forwarder in order.
    const spool::Order::Owner owner;
    /// @brief the error of the last replay or live frame that the Core refused, which
    /// the task status shows until drop_report_interval passes.
    x::errors::Error refused_err;
    std::chrono::steady_clock::time_point refused_at;
    /// @brief when the Core last refused a live frame.
    std::optional<std::chrono::steady_clock::time_point> refused_live_at;
    /// @brief when the Core last reported a live overlap.
    std::optional<std::chrono::steady_clock::time_point> overlapped_at;
    /// @brief the channels that the authority filter dropped from the frames that the
    /// backlog writer sends, sorted. The writer opens on the channels that the filter
    /// kept, and a change closes it, so the Core gets whole groups.
    std::vector<std::uint32_t> backlog_dropped;
    /// @brief the position in the backlog writer of each time group of the segment
    /// header, from keep_present. Empty while the writer has every group.
    std::vector<std::uint32_t> backlog_map;
    /// @brief true once the backlog replay reaches a frame with other dropped channels,
    /// so the backlog writer closes and opens again on the channels that it keeps.
    bool regroup = false;
    /// @brief true while the backlog waits for earlier frames of another writer.
    bool turn_blocked = false;
    /// @brief the channels and time of the frame that the backlog waits to send.
    std::vector<std::uint32_t> turn_channels;
    x::telem::Timestamp turn_time{0};
    const size_t max_frame_size;
    /// @brief the time groups of the config, which first_part() cuts a frame between.
    const Origin origin;
    std::thread thread;

    /// @brief ends the wait in opened() with the result of the first open.
    void settle() {
        {
            std::lock_guard lock(this->mu);
            if (this->settled) return;
            this->settled = true;
        }
        this->settled_cv.notify_all();
    }

    static size_t frame_bytes(const x::telem::Frame &fr) {
        size_t size = FRAME_OVERHEAD;
        for (const auto &s: *fr.series)
            size += SERIES_OVERHEAD + s.byte_size();
        if (fr.times != nullptr)
            for (const auto &t: *fr.times)
                size += SERIES_OVERHEAD + t.series.byte_size();
        return size;
    }

    static size_t authorities_bytes(const ::driver::pipeline::Authorities &auth) {
        return AUTHORITIES_OVERHEAD + auth.keys.size() * sizeof(synnax::channel::Key) +
               auth.authorities.size() * sizeof(x::control::Authority);
    }

    /// @brief queues entry, whose bytes the budget holds. Requires mu. Returns true
    /// when the forwarder thread waits for an op and must wake for it, or a spooled
    /// backoff waits for its first frame.
    bool push_locked(Entry &&entry) {
        const bool first = this->queue.empty();
        const auto now = std::chrono::steady_clock::now();
        this->gap.store((now - this->last_queued).count(), std::memory_order_relaxed);
        this->last_queued = now;
        if (!this->reachable) {
            this->budget->strand(entry.bytes);
            this->backlog_ops.fetch_add(1, std::memory_order_relaxed);
            this->backlog_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
        }
        if (!this->reachable || this->backlog_ops.load(std::memory_order_relaxed) > 0)
            this->unpaced_ops.fetch_add(1, std::memory_order_relaxed);
        this->queue_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
        this->queue_ops.fetch_add(1, std::memory_order_relaxed);
        this->queue.push_back(std::move(entry));
        return this->idle || (this->spool_waiting && first);
    }

    [[nodiscard]] std::chrono::steady_clock::time_point deadline() const {
        return std::chrono::steady_clock::time_point(
            std::chrono::duration_cast<std::chrono::steady_clock::duration>(
                std::chrono::nanoseconds(
                    this->close_deadline.load(std::memory_order_relaxed)
                )
            )
        );
    }

    [[nodiscard]] bool expired() const {
        return std::chrono::steady_clock::now() >= this->deadline();
    }

    void show(const std::string &message, const std::string &description) {
        if (!this->warn) return;
        if (message == this->shown_message && description == this->shown_description)
            return;
        this->shown_message = message;
        this->shown_description = description;
        this->warn(message, description);
    }

    /// @returns the count of dropped for each cause, for the task status.
    [[nodiscard]] static std::string drops_description(const Drops &dropped) {
        std::string description;
        const auto add = [&description](const size_t count, const std::string &cause) {
            if (count == 0) return;
            if (!description.empty()) description += ' ';
            description += "Dropped " + std::to_string(count) +
                           (count == 1 ? " frame" : " frames") + " because " + cause +
                           ".";
        };
        add(dropped.full, "the Driver's queue for the Core was full");
        add(dropped.stopped, "the task stopped before delivery to the Core");
        add(dropped.failed, "a Core error stopped delivery");
        add(dropped.unspooled, "the Driver could not keep them for the Core");
        add(dropped.uncontrolled, "the task lacked control when it sent them again");
        add(dropped.refused, "the Core refused them");
        add(dropped.unconfirmed, "an error came before the Core confirmed them");
        return description;
    }

    void show_drops(const Drops &dropped) {
        this->drops_shown_at = std::chrono::steady_clock::now();
        this->drops_shown = drops_description(dropped);
        this->show("Dropped frames", this->drops_shown);
    }

    /// @returns description with the drop count after it, once a frame drops, so a
    /// status that shows before the drop count does not hide the loss. The count
    /// changes at most once per drop_report_interval.
    std::string with_drops(const std::string &description) {
        if (this->dropped_total.load(std::memory_order_relaxed) == 0)
            return description;
        const auto now = std::chrono::steady_clock::now();
        if (this->drops_shown.empty() ||
            now - this->drops_shown_at >= this->drop_report_interval) {
            this->drops_shown_at = now;
            this->drops_shown = drops_description(this->dropped());
        }
        return description + " " + this->drops_shown;
    }

    /// @brief shows on the task status whether the queue lags or drops frames. The
    /// queue lags once the budget is half full and either the queue holds a quarter of
    /// the used bytes or a write did not fit. It lags until it empties or the budget
    /// drains below a quarter. A task that keeps up while other tasks fill the budget
    /// does not lag.
    void report() {
        if (!this->warn) return;
        const auto bytes = this->budget->used();
        const auto queued = this->queue_bytes.load(std::memory_order_relaxed);
        // A pace lags only while the queue holds ops or a write waits, so it clears
        // once the queue empties.
        const auto paced = (queued > 0 ||
                            this->pacing.load(std::memory_order_relaxed)) &&
                           this->clock().time_since_epoch().count() -
                                   this->paced_at.load(std::memory_order_relaxed) <
                               this->paced_lag.count();
        if (!paced && (queued == 0 || bytes * 4 < this->budget->size()))
            this->lagging = false;
        else if (
            paced || (bytes * 2 >= this->budget->size() &&
                      (queued * 4 >= bytes || this->waited.exchange(false)))
        )
            this->lagging = true;
        // A failed sync shows for one report interval, before a drop count that
        // stays.
        if (this->sync_err && std::chrono::steady_clock::now() - this->sync_failed_at >=
                                  this->drop_report_interval)
            this->sync_err = x::errors::NIL;
        if (this->sync_err) {
            this->show(
                "Failed to store spooled frames",
                this->with_drops(
                    "Frames from the Core outage can be lost. " + this->sync_err.data()
                )
            );
            return;
        }
        if (this->spill_close_err &&
            std::chrono::steady_clock::now() - this->spill_failed_at >=
                this->drop_report_interval)
            this->spill_close_err = x::errors::NIL;
        if (this->spill_close_err) {
            this->show(
                "Failed to store spooled frames",
                this->with_drops(
                    "Frames written while the queue was full can be lost after a crash. " +
                    this->spill_close_err.data()
                )
            );
            return;
        }
        if (this->refused_err && std::chrono::steady_clock::now() - this->refused_at >=
                                     this->drop_report_interval)
            this->refused_err = x::errors::NIL;
        if (this->refused_err) {
            this->show(
                "The Core refused frames",
                this->with_drops(
                    (this->spool == nullptr ||
                             this->refused_err.matches(freighter::RESOURCE_EXHAUSTED)
                         ? std::string("The Driver goes on with newer frames. ")
                         : "The Driver sends each frame again alone, drops and counts "
                           "the ones the Core refuses, and skips the ones at a time "
                           "that the Core already holds. ") +
                    this->refused_err.data()
                )
            );
            return;
        }
        if (this->spool_err && !this->spool_err.matches(spool::TOO_LARGE) &&
            !this->spool_err.matches(spool::MISMATCH)) {
            this->show(
                "Failed to spool frames",
                this->with_drops(this->spool_description())
            );
            return;
        }
        if (this->held_since && !this->held_expired) {
            this->show(
                "Waiting for another writer",
                this->with_drops(
                    "Another writer holds the time range of frames from the Core "
                    "outage. The task sends them once that writer lets go."
                )
            );
            return;
        }
        if (this->turn_blocked) {
            this->show_turn_wait();
            return;
        }
        if (this->dropped_total.load(std::memory_order_relaxed) > 0) {
            if (this->shown_message != "Dropped frames" ||
                std::chrono::steady_clock::now() - this->drops_shown_at >=
                    this->drop_report_interval)
                this->show_drops(this->dropped());
            return;
        }
        if (!this->lagging) {
            this->show("", "");
            return;
        }
        this->show(
            "Falling behind the Core",
            paced ? PACED_DESCRIPTION : this->lag_description
        );
    }

    /// @returns why the spool refuses frames and what to do, for the task status.
    [[nodiscard]] std::string spool_description() const {
        const std::string held = "The Driver keeps the frames of the Core outage in "
                                 "memory, and drops new frames once its queue is full.";
        if (this->spool_err.matches(spool::FULL))
            return "The Driver's spool for Core outages is full. " + held +
                   " Free disk space, or raise the spool size in the Driver config.";
        return "The Driver cannot write its spool for Core outages. " + held +
               " Check the disk of the spool directory. " + this->spool_err.data();
    }

    /// @brief leaves the final drop count on the task status, which shows it in the
    /// stop status. With no drop, it leaves a failed spool sync, or clears the warning.
    void report_closed() {
        if (!this->warn) return;
        const auto dropped = this->dropped();
        if (dropped.total() > 0)
            this->show_drops(dropped);
        else
            this->report();
    }

    /// @brief waits for ops and moves all of them into batch, so the forwarder thread
    /// sends them without the lock. Ops that come during a send go in the next batch.
    /// Returns false once the Core writer's stream ends, once closing leaves no op, or
    /// once the drain timeout passes. With until, it waits for ops at most until then.
    /// Also returns false once the Core answers the commit that is out.
    bool take(const std::chrono::steady_clock::time_point *until = nullptr) {
        if (this->gap.load(std::memory_order_relaxed) < SPIN.count()) {
            const auto until = std::chrono::steady_clock::now() + SPIN;
            while (this->queue_bytes.load(std::memory_order_relaxed) == 0 &&
                   std::chrono::steady_clock::now() < until)
                std::this_thread::yield();
        }
        bool taken = false;
        {
            std::unique_lock lock(this->mu);
            for (auto &entry: this->sent) {
                if (this->spent_bytes + entry.bytes > MAX_SPENT_BYTES) break;
                this->spent_bytes += entry.bytes;
                this->spent.push_back(std::move(entry));
            }
            if (!this->spent.empty())
                this->has_spent.store(true, std::memory_order_relaxed);
            if (this->queue.empty() && !this->closing && !this->lost &&
                !this->answered()) {
                if (this->pacing) this->paced.notify_all();
                this->idle = true;
                const auto woken = [this] {
                    return this->closing || this->lost || !this->queue.empty() ||
                           this->answered();
                };
                if (until == nullptr)
                    this->cv.wait(lock, woken);
                else
                    this->cv.wait_until(lock, *until, woken);
                this->idle = false;
            }
            if (!this->lost && !this->queue.empty() && !this->expired()) {
                this->batch.swap(this->queue);
                taken = true;
            }
        }
        this->sent.clear();
        return taken;
    }

    /// @returns true once close() begins or the Core writer's stream ends.
    bool ended() {
        std::lock_guard lock(this->mu);
        return this->closing || this->lost;
    }

    /// @returns true once the Core writer's stream ends.
    bool lost_writer() {
        std::lock_guard lock(this->mu);
        return this->lost;
    }

    /// @returns the authority changes in the queue.
    size_t queued_authorities() {
        std::lock_guard lock(this->mu);
        return static_cast<size_t>(
            std::ranges::count_if(this->queue, [](const Entry &entry) {
                return std::holds_alternative<::driver::pipeline::Authorities>(
                    entry.op
                );
            })
        );
    }

    /// @brief puts the ops of batch that were not sent back at the front of the queue.
    void unsent() {
        if (this->batch.empty()) return;
        std::lock_guard lock(this->mu);
        this->queue.insert(
            this->queue.begin(),
            std::make_move_iterator(this->batch.begin()),
            std::make_move_iterator(this->batch.end())
        );
        this->batch.clear();
    }

    /// @brief marks the queue as backlog once the Core is lost, which strands its
    /// bytes in the budget and wakes a write that waits. Once a Core writer opens, the
    /// stall clock starts from the open. Requires mu.
    void set_reachable(const bool value) {
        this->reachable = value;
        if (value) {
            this->spool_refused = false;
            this->progressed.store(
                this->clock().time_since_epoch().count(),
                std::memory_order_relaxed
            );
            return;
        }
        const auto bytes = this->queue_bytes.load();
        this->budget->strand(bytes - this->backlog_bytes.load());
        this->backlog_bytes = bytes;
        this->backlog_ops = this->queue_ops.load();
        this->unpaced_ops = this->queue_ops.load();
        this->paced.notify_all();
        this->budget->wake();
    }

    /// @brief stores fr in the segment of the outage, and starts one when there is
    /// none. Ends the segment when it refuses fr, so the next frame starts a new one.
    x::errors::Error store(const Kept &fr) {
        if (this->segment == nullptr) {
            auto [seg, err] = this->open_segment(true, false);
            if (err) return err;
            this->segment = std::move(seg);
        }
        const auto err = this->segment->write(fr.frame, fr.dropped);
        if (!err) return err;
        // The segment keeps a frame whose sync fails, so the frame is not a drop.
        const bool kept = this->segment->kept_last();
        if (kept) this->failed_sync(err);
        this->close_segment();
        return kept ? x::errors::NIL : err;
    }

    /// @returns the channels of the frames of ops that the forwarder may write, in
    /// the order of ops, with an empty frame for each other op. A frame keeps the
    /// channels from before the next authority change after it.
    std::vector<Kept> kept_frames(const std::deque<Entry> &ops) {
        const auto apply = [](const Filter &filter, const x::telem::Frame &fr) {
            return filter ? kept_of(fr, filter(fr)) : Kept{.frame = fr.shallow_copy()};
        };
        std::vector<Kept> kept(ops.size());
        const Filter *keep = nullptr;
        size_t tail = ops.size();
        for (size_t i = ops.size(); i-- > 0;) {
            if (const auto *before = ops[i].before()) keep = before;
            if (keep == nullptr) tail = i;
            const auto *fr = std::get_if<x::telem::Frame>(&ops[i].op);
            if (fr == nullptr) continue;
            const auto &entry = ops[i];
            if (!entry.filtered())
                kept[i] = apply(keep ? *keep : this->filter, *fr);
            else if (entry.held == Held::SOME)
                kept[i] = kept_of(*fr, entry.extra->held.shallow_copy());
            else if (entry.held == Held::ALL)
                kept[i] = Kept{
                    .frame = fr->shallow_copy(),
                    .dropped = entry.extra != nullptr ? entry.extra->dropped
                                                      : std::vector<std::uint32_t>{},
                };
        }
        // The frames after the last change of the batch keep the channels from before
        // the first change in the queue. The writer queues a change before the
        // authority changes, so with none queued, the live filter above holds.
        // Only this thread removes entries from the queue, so the filter stays.
        const Filter *queued = nullptr;
        {
            std::lock_guard lock(this->mu);
            for (const auto &entry: this->queue)
                if (const auto *before = entry.before()) {
                    queued = before;
                    break;
                }
        }
        if (queued != nullptr)
            for (size_t i = tail; i < ops.size(); i++)
                if (const auto *fr = std::get_if<x::telem::Frame>(&ops[i].op);
                    fr != nullptr && !ops[i].filtered())
                    kept[i] = kept_of(*fr, (*queued)(*fr));
        return kept;
    }

    /// @brief takes entry, which leaves batch, out of the counts of the queue and of
    /// the backlog.
    void unqueue(const Entry &entry) {
        this->queue_bytes.fetch_sub(entry.bytes, std::memory_order_relaxed);
        this->queue_ops.fetch_sub(1, std::memory_order_relaxed);
        if (this->unpaced_ops.load(std::memory_order_relaxed) > 0)
            this->unpaced_ops.fetch_sub(1, std::memory_order_relaxed);
        if (this->backlog_ops.load(std::memory_order_relaxed) > 0) {
            this->backlog_ops.fetch_sub(1, std::memory_order_relaxed);
            this->backlog_bytes.fetch_sub(entry.bytes, std::memory_order_relaxed);
            this->budget->unstrand(entry.bytes);
        }
    }

    /// @brief stores the frames of batch in the spool, drops and counts the ones it
    /// can never take, and adds the segments of its spills and its authority changes
    /// to the outage in order. When the spool cannot take a frame now, as when it is
    /// full, it puts that frame or spill and the rest of batch back in the queue.
    /// @returns true when it put ops back in the queue.
    bool spool_batch() {
        size_t unspooled = 0;
        bool refused = false;
        const auto kept = this->kept_frames(this->batch);
        for (size_t i = 0; i < this->batch.size(); i++) {
            const auto &entry = this->batch[i];
            if (std::holds_alternative<x::telem::Frame>(entry.op)) {
                const auto err = kept[i].frame.empty() ? x::errors::NIL
                                                       : this->spool_frame(kept[i]);
                if (never_spooled(err))
                    unspooled++;
                else if (err)
                    refused = true;
            } else if (
                const auto *run = std::get_if<std::shared_ptr<Spill>>(&entry.op)
            ) {
                this->close_segment();
                this->end_spill(**run);
                this->hold((*run)->keys, (*run)->end);
                (*run)->keys.clear();
                // The frames that the spool refused for the Core go after the keys.
                auto &unstored = (*run)->unstored;
                for (; !unstored.empty(); unstored.pop_front()) {
                    const auto err = this->store(unstored.front());
                    if (err && !never_spooled(err)) {
                        refused = true;
                        break;
                    }
                    if (err) unspooled++;
                }
                if (!refused) this->spill_refused = false;
            } else {
                // The next live writer opens at the authority of the change, and the
                // backlog writer sends the frames before it.
                this->close_segment();
                this->outage.emplace_back(
                    std::get<::driver::pipeline::Authorities>(entry.op)
                );
            }
            if (refused) {
                this->batch.erase(
                    this->batch.begin(),
                    this->batch.begin() + static_cast<std::ptrdiff_t>(i)
                );
                this->unsent();
                break;
            }
            this->unqueue(entry);
            this->budget->release(entry.bytes);
        }
        this->batch.clear();
        if (unspooled == 0) return refused;
        std::lock_guard lock(this->mu);
        this->drops.unspooled += unspooled;
        this->dropped_total = this->drops.total();
        return refused;
    }

    /// @brief stores fr, and keeps an error other than SPOOL_UNREADY for the task
    /// status.
    x::errors::Error spool_frame(const Kept &fr) {
        const auto err = this->store(fr);
        if (!err) {
            this->spool_err = x::errors::NIL;
            return err;
        }
        if (!err.matches(SPOOL_UNREADY)) {
            if (!this->spool_err)
                LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                             << " cannot spool frames: " << err;
            this->spool_err = err;
        }
        return err;
    }

    /// @brief closes the segment of the outage, and keeps its keys in outage.
    void close_segment() {
        if (this->segment == nullptr) return;
        if (const auto err = this->segment->close())
            this->failed_sync(err);
        else if (!this->segment_failed)
            this->sync_err = x::errors::NIL;
        this->hold(this->segment->segments(), this->segment->end());
        this->segment = nullptr;
        this->segment_failed = false;
    }

    /// @brief logs the first failed sync or close of the spool segment, and shows it on
    /// the task status.
    void failed_sync(const x::errors::Error &err) {
        if (this->segment_failed) return;
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " failed to sync its spool segment: " << err;
        this->segment_failed = true;
        this->sync_err = err;
        this->sync_failed_at = std::chrono::steady_clock::now();
    }

    /// @brief holds the shared segments of the same task and channels, in the same data
    /// types and units, that no reader has open, such as those of a run before a Driver
    /// restart, and puts them first in outage. The backlog writer names one type and
    /// one unit per channel, so the drainer sends the other segments, also while the
    /// live writer is open. Runs once, as soon as the header has the channels.
    /// @returns true when it holds at least one segment.
    bool claim() {
        if (this->claimed) return false;
        auto [header, err] = this->segment_header();
        if (err) return false;
        this->claimed = true;
        this->header = header;
        if (header.task.is_nil()) return false;
        const auto types = spool::types_of(header);
        const auto units = spool::units_of(header);
        auto keys = this->spool->claim(
            [&](const spool::Header &h) {
                // A frame names a time group by its position, so the groups must
                // keep their order.
                return h.cluster == header.cluster && h.task == header.task &&
                       spool::types_of(h) == types && spool::units_of(h) == units &&
                       h.time_groups == header.time_groups;
            },
            this->owner
        );
        // A spill opens its segment before the outage segment of the same run, so
        // its key is smaller while its frames are newer.
        std::vector<std::pair<x::telem::Timestamp, std::uint64_t>> firsts;
        firsts.reserve(keys.size());
        for (const auto key: keys)
            firsts.emplace_back(this->first_time(key), key);
        std::ranges::stable_sort(firsts, [](const auto &a, const auto &b) {
            return a.first < b.first;
        });
        for (size_t i = 0; i < keys.size(); i++)
            keys[i] = firsts[i].second;
        if (keys.empty()) return false;
        auto run = std::make_shared<Spill>();
        run->keys.assign(keys.begin(), keys.end());
        run->end = this->newest_end(run->keys);
        this->outage.emplace_front(std::move(run));
        return true;
    }

    /// @returns the first timestamp of the held segment key, or zero when it cannot
    /// be read or has no frame, so peek() handles it first.
    [[nodiscard]] x::telem::Timestamp first_time(const std::uint64_t key) const {
        auto [reader, err] = this->spool->open_reader(key);
        if (err) return x::telem::Timestamp(0);
        const auto [fr, r_err] = reader->read();
        if (r_err || !fr) return x::telem::Timestamp(0);
        return spool::first_timestamp(*fr).value_or(x::telem::Timestamp(0));
    }

    /// @brief adds the held segments keys, whose newest frame ends at end, to the end
    /// of the outage.
    template<typename Keys>
    void hold(const Keys &keys, const std::optional<x::telem::Timestamp> end) {
        if (keys.empty()) return;
        auto *last = this->outage.empty()
                       ? nullptr
                       : std::get_if<std::shared_ptr<Spill>>(&this->outage.back());
        if (last == nullptr) {
            this->outage.emplace_back(std::make_shared<Spill>());
            last = std::get_if<std::shared_ptr<Spill>>(&this->outage.back());
        }
        (*last)->keys.insert((*last)->keys.end(), keys.begin(), keys.end());
        (*last)->end = latest((*last)->end, end);
    }

    /// @returns the end of the newest frame in the segments keys, read from the newest
    /// segment that holds a frame after its read offset, or nullopt when none does or
    /// a read fails.
    [[nodiscard]] std::optional<x::telem::Timestamp>
    newest_end(const std::deque<std::uint64_t> &keys) const {
        for (const auto key: std::views::reverse(keys)) {
            auto [reader, err] = this->spool->open_reader(key);
            if (err) return std::nullopt;
            std::optional<x::telem::Timestamp> end;
            while (true) {
                auto [fr, r_err] = reader->read();
                if (r_err) return std::nullopt;
                if (!fr) break;
                if (const auto e = spool::end_timestamp(*fr))
                    end = std::max(end.value_or(x::telem::Timestamp(0)), *e);
            }
            if (end) return end;
        }
        return std::nullopt;
    }

    /// @brief moves the segments of outage to the end of backlog, oldest first, and
    /// applies its authority changes to config. The backlog writer opens
    /// synnax::framer::PersistOnly, which takes no control, so the changes do not go to
    /// the Core, and the live writer opens with the newest authorities.
    void take_outage() {
        for (auto &op: this->outage) {
            if (const auto *auth = std::get_if<::driver::pipeline::Authorities>(&op)) {
                auth->apply(this->config);
                continue;
            }
            const auto &run = std::get<std::shared_ptr<Spill>>(op);
            this->end_spill(*run);
            if (run->keys.empty()) continue;
            if (this->backlog == nullptr) this->backlog = std::make_shared<Spill>();
            this->backlog->keys
                .insert(this->backlog->keys.end(), run->keys.begin(), run->keys.end());
        }
        this->outage.clear();
    }

    /// @brief gives the segments of outage and of backlog to the drainer of the spool,
    /// and closes the backlog writer. The drainer writes at the lowest authority, so
    /// the authority changes go.
    void share_outage() {
        this->close_backlog();
        if (this->backlog != nullptr) {
            this->share(*this->backlog);
            this->end_backlog();
        }
        for (const auto &op: this->outage)
            if (const auto *run = std::get_if<std::shared_ptr<Spill>>(&op))
                for (const auto key: (*run)->keys)
                    this->spool->share(key);
        this->outage.clear();
    }

    /// @brief closes the segment of the outage, and logs the next spool error again.
    void end_segment() {
        this->close_segment();
        this->spool_err = x::errors::NIL;
    }

    /// @brief stores the queue in the spool when spooled, then drops and counts what is
    /// left as stopped.
    void stop_queue(const bool spooled) {
        if (spooled) {
            {
                std::lock_guard lock(this->mu);
                this->batch.swap(this->queue);
            }
            static_cast<void>(this->spool_batch());
            this->end_segment();
        }
        this->drop_queue(&Drops::stopped);
    }

    /// @brief why wait_batch returned.
    enum class Woke { TIME, STOP, RETRY };

    /// @brief waits until until, a stop, a retry, or, when spooled, an op. When
    /// spooled, it moves the queue into batch.
    Woke
    wait_batch(const std::chrono::steady_clock::time_point until, const bool spooled) {
        std::unique_lock lock(this->mu);
        auto wake = std::min(
            until,
            std::chrono::steady_clock::now() + this->drop_report_interval
        );
        if (this->segment != nullptr)
            wake = std::min(
                wake,
                std::chrono::steady_clock::now() +
                    this->segment->sync_interval().chrono()
            );
        this->spool_waiting = spooled;
        this->cv.wait_until(lock, wake, [this, spooled] {
            return this->closing || this->retrying || (spooled && !this->queue.empty());
        });
        this->spool_waiting = false;
        if (this->closing) return Woke::STOP;
        if (spooled) this->batch.swap(this->queue);
        if (!this->retrying) return Woke::TIME;
        this->retrying = false;
        return Woke::RETRY;
    }

    /// @brief moves the frames that the live writer sent to sent, once the Core took
    /// them.
    void confirm() { this->confirm(this->unconfirmed.size()); }

    /// @brief confirms the first n ops of unconfirmed as confirm() does. No commit is
    /// out after it.
    void confirm(const size_t n) {
        size_t bytes = 0;
        for (size_t i = 0; i < n; i++) {
            auto &entry = this->unconfirmed.front();
            bytes += entry.bytes;
            if (std::holds_alternative<x::telem::Frame>(entry.op))
                this->sent.push_back(std::move(entry));
            this->unconfirmed.pop_front();
        }
        this->budget->release_sent(bytes);
        this->unconfirmed_bytes -= bytes;
        this->committing = 0;
        this->committing_bytes = 0;
        this->confirmed_at = std::chrono::steady_clock::now();
    }

    /// @returns true once the Core confirmed the commit that is out. The caller holds
    /// mu.
    [[nodiscard]] bool answered() const {
        return this->committing > 0 && this->answered_id == this->commit_id;
    }

    /// @brief confirms the ops of the commit that is out, once the Core confirmed it.
    /// @returns false while the commit has no answer.
    bool settle_commit() {
        if (this->committing == 0) return true;
        {
            std::lock_guard lock(this->mu);
            if (!this->answered()) return false;
            this->slow_commit = this->answered_at - this->commit_started >= SLOW_COMMIT;
        }
        this->confirm(this->committing);
        return true;
    }

    /// @brief waits for the answer to the commit that is out, and settles it.
    /// @returns WRITER_CLOSED when the stream of the writer ends first.
    x::errors::Error await_commit() {
        if (this->committing > 0) {
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [this] { return this->lost || this->answered(); });
        }
        return this->settle_commit() ? x::errors::NIL : synnax::framer::WRITER_CLOSED;
    }

    /// @returns when take() stops waiting for ops: once the backlog writer has a slice
    /// to send, or the frames sent since the last commit are due for one. None are due
    /// while a commit is out, and its answer ends the wait.
    [[nodiscard]] std::optional<std::chrono::steady_clock::time_point>
    take_deadline() const {
        std::optional<std::chrono::steady_clock::time_point> until;
        if (this->backlog != nullptr) until = this->backlog_at;
        if (this->unconfirmed.empty() || this->committing > 0) return until;
        const auto
            due = this->confirmed_at +
                  std::chrono::duration_cast<std::chrono::steady_clock::duration>(
                      this->commit_interval
                  );
        return until ? std::min(*until, due) : due;
    }

    /// @returns true once the frames that all forwarders of the budget sent and did not
    /// commit reach a 1/UNCONFIRMED_SHARE part of it.
    [[nodiscard]] bool share_reached() const {
        return this->budget->held_sent() >= this->budget->size() / UNCONFIRMED_SHARE;
    }

    /// @brief starts a commit of writer once commit_interval passes since the last one
    /// ended, or once the ops sent since then reach the bounds of
    /// MAX_UNCONFIRMED_BYTES, so the Core confirms that it took the ops that the live
    /// writer sent. Sends go on while the commit is out. At a bound, it first waits for
    /// the answer to the commit that is out.
    /// @param more true while batch holds ops to send. commit_interval then waits for
    /// them, since an older Core holds back each op after the commit until it answers.
    x::errors::Error
    confirm_due(::driver::pipeline::Writer &writer, const bool more = false) {
        const bool out = !this->settle_commit();
        const auto frames = this->unconfirmed.size() - this->committing;
        if (frames == 0) return x::errors::NIL;
        const auto bytes = this->unconfirmed_bytes - this->committing_bytes;
        if (frames < std::min(this->commit_frames, MAX_UNCONFIRMED_FRAMES) &&
            (bytes < MAX_UNCONFIRMED_BYTES ||
             (!this->share_reached() &&
              (frames < MIN_UNCONFIRMED_FRAMES ||
               (this->slow_commit && bytes < SLOW_UNCONFIRMED_BYTES)))) &&
            (out || more ||
             std::chrono::steady_clock::now() - this->confirmed_at <
                 this->commit_interval))
            return x::errors::NIL;
        if (const auto err = this->await_commit()) return err;
        this->committing = this->unconfirmed.size();
        this->committing_bytes = this->unconfirmed_bytes;
        this->commit_started = this->clock();
        const auto err = writer.start_commit([this, id = ++this->commit_id] {
            const auto at = this->clock();
            {
                std::lock_guard lock(this->mu);
                this->answered_id = id;
                this->answered_at = at;
            }
            this->cv.notify_one();
        });
        if (err) return err;
        // A writer that waits for the Core in start_commit has the answer now.
        this->settle_commit();
        return x::errors::NIL;
    }

    /// @brief stores the ops that the live writer sent since its last commit in the
    /// segment of the outage, before the queue. The backlog writer then skips the
    /// frames that the Core holds and sends the rest. Drops and counts the frames that
    /// the spool can never take. When the spool cannot take a frame now, as when it is
    /// full, it puts that frame and the ops after it back at the front of the queue
    /// when requeued, or drops and counts them.
    /// @param requeued is false once the Core reports a sent frame again, so the next
    /// writer does not send it again.
    void spool_sent(const bool requeued) {
        const auto kept = this->kept_frames(this->unconfirmed);
        size_t unspooled = 0;
        size_t i = 0;
        for (; i < this->unconfirmed.size(); i++) {
            const auto *auth = std::get_if<::driver::pipeline::Authorities>(
                &this->unconfirmed[i].op
            );
            if (auth != nullptr) {
                this->close_segment();
                this->outage.emplace_back(*auth);
                continue;
            }
            if (kept[i].frame.empty()) continue;
            const auto err = this->spool_frame(kept[i]);
            if (never_spooled(err) || (err && !requeued))
                unspooled++;
            else if (err)
                break;
        }
        this->requeue(i);
        this->confirm();
        if (unspooled == 0) return;
        std::lock_guard lock(this->mu);
        this->drops.unspooled += unspooled;
        this->dropped_total = this->drops.total();
    }

    /// @brief drops and counts under cause the frames that the live writer sent since
    /// its last commit, after a Core error ended the writer.
    void drop_unconfirmed(size_t Drops::*cause) {
        const auto frames = std::ranges::count_if(this->unconfirmed, [](const auto &e) {
            return std::holds_alternative<x::telem::Frame>(e.op);
        });
        this->confirm();
        if (frames == 0) return;
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " dropped " << frames
                     << " frames that the Core did not confirm before an error";
        std::lock_guard lock(this->mu);
        this->drops.*cause += static_cast<size_t>(frames);
        this->dropped_total = this->drops.total();
    }

    /// @brief keeps the frames that the live writer sent since its last commit after a
    /// Core error ended the writer. The spool takes them before the queue, so the
    /// backlog writer skips the frames that the Core stores and sends the rest. Without
    /// a spool, it drops and counts them.
    void keep_unconfirmed() {
        if (this->spool == nullptr) {
            this->drop_unconfirmed(&Drops::unconfirmed);
            return;
        }
        this->spool_sent(true);
    }

    /// @brief puts the ops of unconfirmed from first on back at the front of the
    /// queue, in order, and holds their bytes in the budget again.
    void requeue(const size_t first) {
        if (first >= this->unconfirmed.size()) return;
        std::lock_guard lock(this->mu);
        for (size_t i = this->unconfirmed.size(); i-- > first;) {
            auto &entry = this->unconfirmed[i];
            this->budget->reserve(entry.bytes, true);
            if (!this->reachable) {
                this->budget->strand(entry.bytes);
                this->backlog_ops.fetch_add(1, std::memory_order_relaxed);
                this->backlog_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
            }
            if (!this->reachable ||
                this->backlog_ops.load(std::memory_order_relaxed) > 0)
                this->unpaced_ops.fetch_add(1, std::memory_order_relaxed);
            this->queue_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
            this->queue_ops.fetch_add(1, std::memory_order_relaxed);
            this->unconfirmed_bytes -= entry.bytes;
            this->budget->release_sent(entry.bytes);
            this->queue.push_front(std::move(entry));
        }
        this->unconfirmed.erase(
            this->unconfirmed.begin() + static_cast<std::ptrdiff_t>(first),
            this->unconfirmed.end()
        );
    }

    /// @brief stores the queue in the segment of the outage and syncs it, so the next
    /// Core writer sends it first.
    void spool_queue() {
        {
            std::lock_guard lock(this->mu);
            this->batch.swap(this->queue);
        }
        this->spool_batch();
        if (this->segment == nullptr) return;
        if (const auto err = this->segment->sync()) this->failed_sync(err);
    }

    /// @brief drops every waiting frame and counts it under cause.
    void drop_queue(size_t Drops::*cause) {
        std::vector<std::shared_ptr<Spill>> spills;
        {
            std::lock_guard lock(this->mu);
            for (const auto &entry: this->queue)
                if (std::holds_alternative<x::telem::Frame>(entry.op))
                    ++(this->drops.*cause);
                else if (
                    const auto *run = std::get_if<std::shared_ptr<Spill>>(&entry.op)
                )
                    spills.push_back(*run);
            this->dropped_total = this->drops.total();
            this->queue.clear();
            const auto bytes = this->queue_bytes.exchange(0);
            this->queue_ops = 0;
            this->backlog_ops = 0;
            this->unpaced_ops = 0;
            this->budget->unstrand(this->backlog_bytes.exchange(0));
            this->budget->release(bytes);
        }
        for (const auto &run: spills)
            this->share(*run);
    }

    /// @brief how long the backlog writer waits before it checks again for the frames
    /// of another writer that come before its next frame.
    static constexpr std::chrono::nanoseconds ORDER_POLL = std::chrono::milliseconds(
        50
    );

    /// @brief shows on the task status that the backlog waits for the frames of
    /// another writer.
    void show_turn_wait() {
        this->show(
            "Waiting for frames from another task",
            "Another task wrote these channels earlier during the Core outage. This "
            "task sends its outage once the Core has those. New frames go to the Core "
            "now."
        );
    }

    /// @brief true when the Core refused the frames of a replay as not valid, such as
    /// frames older than ones it holds, or as too large for it to receive.
    [[nodiscard]] static bool refused(const x::errors::Error &err) {
        return (err.matches(x::errors::VALIDATION) &&
                !err.matches(x::errors::OVERLAP)) ||
               err.matches(freighter::RESOURCE_EXHAUSTED);
    }

    /// @returns the first channel of the time group of channel in header, which names
    /// the group, or channel itself when it is in no group.
    [[nodiscard]] static std::uint32_t
    group_of(const spool::Header &header, const std::uint32_t channel) {
        for (const auto &group: header.time_groups)
            if (std::ranges::find(group, channel) != group.end()) return group.front();
        return channel;
    }

    /// @returns the time groups of the channels of fr, in the order of fr.
    [[nodiscard]] static std::vector<std::uint32_t>
    groups_of(const spool::Header &header, const x::telem::Frame &fr) {
        std::vector<std::uint32_t> groups;
        for (size_t i = 0; i < fr.size(); i++) {
            const auto group = group_of(header, fr.channels->at(i));
            if (std::ranges::find(groups, group) == groups.end())
                groups.push_back(group);
        }
        return groups;
    }

    /// @returns the series of fr on the channels of group.
    [[nodiscard]] static x::telem::Frame group_frame(
        const spool::Header &header,
        const x::telem::Frame &fr,
        const std::uint32_t group
    ) {
        return fr
            .keep([&](const std::uint32_t key) {
                return group_of(header, key) == group;
            })
            .deep_copy();
    }

    /// @brief a replayed frame of several time groups that the Core refused. The next
    /// writers send it one group at a time, each with its own commit, so the Core
    /// refuses only the groups that are not valid.
    struct Split {
        /// @brief the segment of the frame.
        std::uint64_t key;
        /// @brief the read offset after the frame.
        std::uint64_t end;
        /// @brief the groups that the Core took, refused, or holds.
        std::set<std::uint32_t> done;
    };
    std::optional<Split> split;

    /// @brief records err as the last refusal of a replay, so the task status shows
    /// it, and counts frames refused drops.
    void note_refused(const x::errors::Error &err, const size_t frames) {
        this->refused_err = err;
        this->refused_at = std::chrono::steady_clock::now();
        std::lock_guard lock(this->mu);
        this->drops.refused += frames;
        this->dropped_total = this->drops.total();
    }

    /// @returns the range of the data that the Core stores on the time group of fr, a
    /// frame of one group, that holds time, or nullopt without read_stored, when the
    /// read fails, or when no stored data holds time. It reads a channel that fr holds,
    /// as another writer can store the ones that the authority filter dropped.
    std::optional<x::telem::TimeRange>
    stored_range(const x::telem::Frame &fr, const x::telem::Timestamp time) {
        if (this->read_stored == nullptr || fr.empty()) return std::nullopt;
        const auto at = fr.groups == nullptr
                          ? std::nullopt
                          : spool::group_channel(fr, fr.groups->front());
        const std::vector channels{fr.channels->at(at.value_or(0))};
        // The close cancels a read that outlasts the drain deadline, as for an open.
        auto canceler = std::make_shared<freighter::Canceler>();
        {
            std::lock_guard lock(this->mu);
            if (this->closing && this->expired()) canceler->cancel();
            this->opening = canceler;
        }
        const auto [range, err] = this->read_stored(channels, time, canceler);
        {
            std::lock_guard lock(this->mu);
            this->opening = nullptr;
        }
        if (err) {
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to read the stored data of a refused frame: "
                         << err;
            return std::nullopt;
        }
        if (!range || time < range->start || time >= range->end) return std::nullopt;
        return range;
    }

    /// @brief records the stored range of group that holds the time of fr, a frame or a
    /// part of one whose group the Core refused, so strip_refused drops the group from
    /// the later frames in it.
    void refuse_range(
        const spool::Header &header,
        const x::telem::Frame &fr,
        const std::uint32_t group
    ) {
        const auto frame = group_frame(header, fr, group);
        const auto time = spool::first_timestamp(frame);
        if (!time) return;
        const auto range = this->stored_range(frame, *time);
        if (!range) return;
        std::erase_if(this->refused_ranges, [group](const auto &r) {
            return r.first == group;
        });
        this->refused_ranges.emplace_back(group, *range);
    }

    /// @returns true when a refused stored range of group holds time.
    [[nodiscard]] bool
    in_refused(const std::uint32_t group, const x::telem::Timestamp time) const {
        return std::ranges::any_of(this->refused_ranges, [&](const auto &r) {
            return r.first == group && time >= r.second.start && time < r.second.end;
        });
    }

    /// @brief records err as the last refusal of a replay, and counts group of the
    /// frame of the segment key that ends at end as refused, unless it already does.
    void refuse_group(
        const std::uint64_t key,
        const std::uint64_t end,
        const std::uint32_t group,
        const x::errors::Error &err
    ) {
        const auto [it, added] = this->refused_ends.try_emplace({key, group}, end);
        const bool counts = added || it->second < end;
        if (counts) it->second = end;
        this->note_refused(err, counts ? 1 : 0);
    }

    /// @brief removes from fr, the last frame that reader read, the channels of each
    /// time group whose refused stored range holds the time of that group in fr, as
    /// the Core refuses them too, and counts each group as refuse_group does.
    void strip_refused(
        const std::uint64_t key,
        const spool::Reader &reader,
        x::telem::Frame &fr
    ) {
        if (this->refused_ranges.empty()) return;
        const auto &header = reader.header;
        std::vector<std::uint32_t> refused;
        for (const auto group: groups_of(header, fr)) {
            const auto time = spool::first_timestamp(group_frame(header, fr, group));
            if (time && this->in_refused(group, *time)) refused.push_back(group);
        }
        if (refused.empty()) return;
        const auto last = this->refused_err;
        for (const auto group: refused)
            this->refuse_group(key, reader.offset(), group, last);
        fr = fr.keep([&](const std::uint32_t channel) {
            return std::ranges::find(refused, group_of(header, channel)) ==
                   refused.end();
        });
    }

    /// @brief skips the frames after fr, a frame of reader that the Core refused, that
    /// are in the stored range of its time group that holds its time, and moves the
    /// read offset to the first frame after them. Without read_stored, or when the read
    /// fails or no stored data holds the time, it moves the read offset past fr only.
    /// @returns the frames it skipped, and the error of the read offset store.
    std::pair<size_t, x::errors::Error>
    skip_stored(spool::Reader &reader, const x::telem::Frame &fr) {
        const auto groups = groups_of(reader.header, fr);
        const auto time = spool::first_timestamp(fr);
        if (groups.size() != 1 || !time) return {0, reader.commit()};
        const auto range = this->stored_range(fr, *time);
        if (!range) return {0, reader.commit()};
        const auto holds = [&range](const x::telem::Timestamp t) {
            return t >= range->start && t < range->end;
        };
        size_t skipped = 0;
        while (true) {
            const auto before = reader.offset();
            const auto [next, r_err] = reader.read();
            if (r_err || !next) return {skipped, reader.commit(before)};
            const auto t = spool::first_timestamp(*next);
            if (!t || !holds(*t) || groups_of(reader.header, *next) != groups)
                return {skipped, reader.commit(before)};
            skipped++;
        }
    }

    /// @brief handles a refusal at err of the frames that reader sent since its last
    /// commit. It marks them as sent, so the next writer commits each of them alone and
    /// the Core takes the valid ones in order. When reader sent one marked frame fr,
    /// the Core refused that frame. A frame of several time groups then goes to the
    /// next writer one group at a time. Otherwise it moves the read offset past fr and
    /// the frames after it in the same stored range, and counts them as dropped. The
    /// task status shows the refusal.
    /// @returns SPILL_STORED, so the forwarder opens a new Core writer at once, or
    /// SPILL_UNREAD when the read offset fails to store.
    x::errors::Error refuse(
        std::unique_ptr<spool::Reader> &reader,
        const bool marked,
        const std::uint64_t key,
        const x::errors::Error &err,
        const x::telem::Frame *fr = nullptr
    ) {
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " sends spool segment " << key
                     << " again frame by frame, since the Core refused it: " << err;
        const auto message = "segment " + std::to_string(key) + ": " + err.message();
        if (!marked) {
            this->note_refused(err, 0);
            reader->mark_sent();
            reader.reset();
            return x::errors::Error(SPILL_STORED, message);
        }
        if (fr != nullptr && groups_of(reader->header, *fr).size() > 1) {
            this->note_refused(err, 0);
            this->split = Split{.key = key, .end = reader->offset(), .done = {}};
            reader.reset();
            return x::errors::Error(SPILL_STORED, message);
        }
        auto [skipped, o_err] = fr != nullptr ? this->skip_stored(*reader, *fr)
                                              : std::pair<size_t, x::errors::Error>{
                                                    0,
                                                    reader->commit()
                                                };
        this->note_refused(err, 1 + skipped);
        reader.reset();
        if (o_err)
            // A backoff keeps a failing disk from a reopen loop.
            return x::errors::Error(
                SPILL_UNREAD,
                message + ": failed to store the read offset: " + o_err.message()
            );
        return x::errors::Error(SPILL_STORED, message);
    }

    /// @brief sends fr, the frame of the split, one time group at a time with a
    /// commit after each, and moves the read offset of reader past fr once each group
    /// is done.
    /// @returns SPILL_STORED once the Core refuses a group, so the next writer or the
    /// search of skip_held sends the rest, or the Core error that ends the replay.
    x::errors::Error send_split(
        ::driver::pipeline::Writer &writer,
        std::unique_ptr<spool::Reader> &reader,
        const x::telem::Frame &fr,
        const std::uint64_t key
    ) {
        if (!this->split) return x::errors::NIL;
        auto &done = this->split->done;
        for (const auto group: groups_of(reader->header, fr)) {
            if (done.contains(group)) continue;
            auto err = writer.write(group_frame(reader->header, fr, group));
            if (!err) err = commit_stored(writer);
            if (!err) {
                done.insert(group);
                continue;
            }
            // Another writer holds the range of the group, so it waits as a held
            // backlog does, and the group goes again once the hold ends.
            if (err.matches(HELD)) {
                this->held_frames = 1;
                reader.reset();
                return err;
            }
            if (err.matches(x::errors::UNAUTHORIZED)) {
                done.insert(group);
                std::lock_guard lock(this->mu);
                this->drops.uncontrolled++;
                this->dropped_total = this->drops.total();
                continue;
            }
            const bool overlap = err.matches(x::errors::OVERLAP);
            if (overlap && this->read_times != nullptr) {
                auto at = sent_of(fr, reader->offset());
                if (!at.times.empty()) {
                    // The Core can hold only a part of the group, so the search sends
                    // what it lacks of each group that is not done.
                    std::vector<Sent> sent;
                    sent.push_back(std::move(at));
                    return this->defer_held(
                        std::move(reader),
                        std::move(sent),
                        true,
                        key,
                        err
                    );
                }
            }
            const auto message = "segment " + std::to_string(key) + ": " +
                                 err.message();
            if (refused(err) || overlap) {
                // With no times to read, the Core holds a group that it refuses as an
                // overlap.
                done.insert(group);
                if (refused(err)) {
                    this->refuse_group(key, reader->offset(), group, err);
                    this->refuse_range(reader->header, fr, group);
                }
                reader.reset();
                return x::errors::Error(SPILL_STORED, message);
            }
            reader.reset();
            return err;
        }
        this->split.reset();
        if (const auto o_err = reader->commit()) {
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to store the read offset of spill segment " << key
                         << ": " << o_err;
            reader->mark_sent();
        }
        return x::errors::NIL;
    }

    /// @brief opens a spool writer with the segment header of this forwarder.
    [[nodiscard]] std::pair<std::unique_ptr<spool::Writer>, x::errors::Error>
    open_segment(const bool held, const bool buffered) const {
        auto [header, err] = this->segment_header();
        if (err) return {nullptr, err};
        return this->spool->open_writer(std::move(header), held, buffered, this->owner);
    }

    /// @brief hands fr to the spill thread of run. While the frames that run has not
    /// stored hold spill_size bytes or more, it waits for the disk until interrupt().
    /// @returns false when the forwarder thread ended run first, so fr goes to the
    /// queue again. fr is unchanged then.
    bool spill_to(
        Spill &run,
        x::telem::Frame &fr,
        const size_t bytes,
        const bool filtered,
        std::optional<x::telem::Frame> &held,
        std::vector<std::uint32_t> &dropped
    ) {
        std::unique_lock lock(run.mu);
        run.cv.wait(lock, [&] {
            return run.ending || run.pending_bytes == 0 ||
                   run.pending_bytes + bytes <= this->spill_size || this->interrupted;
        });
        if (run.ending) return false;
        run.pending.push_back(
            {std::move(fr), filtered, std::move(held), std::move(dropped)}
        );
        run.pending_bytes += bytes;
        lock.unlock();
        run.cv.notify_all();
        return true;
    }

    /// @brief stores the frames of run in its held spool writer until the forwarder
    /// ends run, then closes the writer into run.keys. Runs on the spill thread.
    void store_spill(Spill &run) {
        x::thread::set_name("spill:" + this->config.subject.name);
        std::deque<Spill::Pending> frames;
        std::unique_lock lock(run.mu);
        while (true) {
            run.cv.wait(lock, [&] { return run.ending || !run.pending.empty(); });
            if (run.pending.empty()) break;
            frames.swap(run.pending);
            lock.unlock();
            size_t stored = 0;
            size_t refused = 0;
            for (const auto &[fr, filtered, held, dropped]: frames) {
                stored += frame_bytes(fr);
                Kept kept;
                const auto *out = &fr;
                const auto *drops = &dropped;
                if (this->filter && !filtered) {
                    {
                        // An authority change sets before under the lock before the
                        // authority changes, so the live filter reads the old one.
                        std::lock_guard filter_lock(run.filter_mu);
                        kept = kept_of(
                            fr,
                            run.before ? run.before(fr) : this->filter(fr)
                        );
                    }
                    out = &kept.frame;
                    drops = &kept.dropped;
                } else if (held) {
                    kept = kept_of(fr, held->shallow_copy());
                    out = &kept.frame;
                    drops = &kept.dropped;
                }
                if (out->empty()) continue;
                const auto unstore = [&] {
                    run.unstored.push_back(
                        out == &fr
                            ? Kept{.frame = fr.shallow_copy(), .dropped = dropped}
                            : std::move(kept)
                    );
                };
                // The frames after a refused one stay in memory, in order. Only the
                // frames handed to the spill before the refusal come here.
                if (!drops->empty()) run.dropped = true;
                if (!run.unstored.empty()) {
                    unstore();
                    continue;
                }
                x::errors::Error err;
                if (run.writer == nullptr)
                    std::tie(run.writer, err) = this->open_segment(true, true);
                if (!err) err = run.writer->write(*out, *drops);
                if (!err) {
                    run.err = x::errors::NIL;
                    continue;
                }
                // The segment keeps a frame whose sync fails, so the frame is stored,
                // and the next frame starts a new segment.
                if (run.writer != nullptr && run.writer->kept_last()) {
                    if (!run.close_err) run.close_err = err;
                    refused += this->close_spill_writer(run);
                    continue;
                }
                // A reachable Core can take the frame, so the spill keeps it for the
                // Core, and later writes wait for the Core. Otherwise, later writes
                // to a full queue drop until a Core writer opens.
                if (this->reachable) {
                    unstore();
                    this->spill_refused = true;
                } else {
                    this->spool_refused = true;
                    refused++;
                }
                // Set last, since a write that sees it reads the flags above. With
                // neither set, the write starts a spill that the spool refuses too.
                run.refused = true;
                // The next frame starts a new segment, so the spill takes frames
                // again once the spool does.
                refused += this->close_spill_writer(run);
                if (run.err) continue;
                run.err = err;
                LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                             << " cannot spool frames: " << err;
            }
            frames.clear();
            if (refused > 0) this->count_unspooled(refused);
            lock.lock();
            run.pending_bytes -= stored;
            run.cv.notify_all();
        }
        lock.unlock();
        if (const auto lost = this->close_spill_writer(run); lost > 0)
            this->count_unspooled(lost);
    }

    /// @brief closes the held spool writer of run, if any, into run.keys.
    /// @returns the frames that the writer took but lost to a failed write of its
    /// buffer.
    size_t close_spill_writer(Spill &run) const {
        if (run.writer == nullptr) return 0;
        if (const auto err = run.writer->close()) {
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to close its spill segment: " << err;
            if (!run.close_err) run.close_err = err;
        }
        run.keys.insert(
            run.keys.end(),
            run.writer->segments().begin(),
            run.writer->segments().end()
        );
        run.end = latest(run.end, run.writer->end());
        const auto lost = static_cast<size_t>(run.writer->lost());
        run.writer = nullptr;
        return lost;
    }

    void count_unspooled(const size_t frames) {
        std::lock_guard lock(this->mu);
        this->drops.unspooled += frames;
        this->dropped_total = this->drops.total();
    }

    /// @brief stops run from taking writes, and waits for its spill thread to store
    /// its frames and close its writer into run.keys.
    void end_spill(Spill &run) {
        {
            std::lock_guard lock(this->mu);
            if (this->spill.get() == &run) {
                this->spill = nullptr;
                this->spilling.store(false, std::memory_order_relaxed);
            }
        }
        {
            std::lock_guard lock(run.mu);
            run.ending = true;
        }
        run.cv.notify_all();
        if (run.thread.joinable()) run.thread.join();
        {
            std::lock_guard lock(this->mu);
            std::erase_if(this->filtering, [&](const auto &s) {
                return s.get() == &run;
            });
        }
        if (!run.close_err) return;
        this->spill_close_err = run.close_err;
        this->spill_failed_at = std::chrono::steady_clock::now();
        run.close_err = x::errors::NIL;
    }

    /// @brief gives the segment key, which the forwarder cannot send, to the drainer
    /// while the forwarder goes on. The drainer writes it in the gap before the next
    /// Core writer, so no writer waits for it.
    void give_up(const std::uint64_t key) {
        this->spool->share(key);
        this->order->remove_segment(key);
    }

    /// @brief gives the segments of run to the drainer of the spool.
    void share(Spill &run) {
        this->end_spill(run);
        for (const auto key: run.keys)
            this->spool->share(key);
        run.keys.clear();
        this->spool_unstored(run);
    }

    /// @brief stores the frames of run that the spool refused in the segment of the
    /// outage, and drops and counts the ones that it refuses again.
    void spool_unstored(Spill &run) {
        size_t unspooled = 0;
        for (const auto &fr: run.unstored)
            if (this->store(fr)) unspooled++;
        run.unstored.clear();
        this->spill_refused = false;
        if (unspooled > 0) this->count_unspooled(unspooled);
    }

    /// @brief sets aside the spill segment key when err shows that it fails its
    /// checks, and gives key to the drainer once it fails read_attempts times.
    /// @returns NIL when it sets key aside, SPILL_SHARED when it gives key to the
    /// drainer, and SPILL_UNREAD otherwise, so the replay stops at key.
    x::errors::Error unreadable(const std::uint64_t key, const x::errors::Error &err) {
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " cannot read its spill segment " << key << ": " << err;
        if (spool::is_bad(err)) {
            if (const auto aside_err = this->spool->set_aside(key, err))
                LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                             << " failed to set aside spill segment " << key << ": "
                             << aside_err;
            return x::errors::NIL;
        }
        if (key != this->unread_key) {
            this->unread_key = key;
            this->unread_count = 0;
        }
        const auto message = "segment " + std::to_string(key) + ": " + err.message();
        if (++this->unread_count < this->read_attempts)
            return x::errors::Error(SPILL_UNREAD, message);
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " gave spill segment " << key << " to the drainer after "
                     << this->unread_count << " failed reads";
        this->give_up(key);
        return x::errors::Error(SPILL_SHARED, message);
    }

    /// @brief reads the first frame of the held segments keys that the backlog writer
    /// can send, oldest first, and sets the channels that the backlog writer opens on
    /// from the channels that the authority filter dropped from it. Removes from keys
    /// each segment that unreadable() sets aside or gives to the drainer.
    /// @returns the first timestamp of the frame, or zero when it has none. Nullopt
    /// when keys hold no frame. SPILL_UNREAD when a segment cannot be read yet.
    std::pair<std::optional<x::telem::Timestamp>, x::errors::Error>
    peek(std::deque<std::uint64_t> &keys) {
        for (auto it = keys.begin(); it != keys.end();) {
            const auto key = *it;
            auto [reader, err] = this->spool->open_reader(key);
            std::optional<x::telem::Frame> fr;
            if (!err) std::tie(fr, err) = reader->read();
            if (!err && fr) {
                this->backlog_dropped = reader->dropped();
                std::ranges::sort(this->backlog_dropped);
                return {
                    spool::first_timestamp(*fr).value_or(x::telem::Timestamp(0)),
                    x::errors::NIL,
                };
            }
            reader.reset();
            if (!err) {
                ++it;
                continue;
            }
            if (auto un_err = this->unreadable(key, err); un_err.matches(SPILL_UNREAD))
                return {std::nullopt, un_err};
            it = keys.erase(it);
        }
        return {std::nullopt, x::errors::NIL};
    }

    /// @brief makes the backlog wait before the frame of the segment key at time, as
    /// another writer has earlier spooled frames for channels.
    void wait_turn(
        const std::uint64_t key,
        const std::vector<std::uint32_t> &channels,
        const x::telem::Timestamp time
    ) {
        this->order->advance(key, time);
        this->order->set_waiting(this->owner, time);
        this->turn_blocked = true;
        this->turn_channels = channels;
        this->turn_time = time;
    }

    /// @brief a frame that a replay sent since its last commit.
    struct Sent {
        /// @brief the first timestamp of the frame, if it has one.
        std::optional<x::telem::Timestamp> start;
        /// @brief the read offset after the frame.
        std::uint64_t end = 0;
        /// @brief the times that show whether the Core holds the frame.
        std::vector<spool::ChannelTime> times;
    };

    /// @returns the Sent of fr, a frame of a segment whose read offset after it is end.
    [[nodiscard]] static Sent
    sent_of(const x::telem::Frame &fr, const std::uint64_t end) {
        return {
            .start = spool::first_timestamp(fr),
            .end = end,
            .times = spool::frame_times(fr),
        };
    }

    /// @brief a replay that the Core refused as an overlap, which waits for the
    /// search of skip_held.
    struct Search {
        std::unique_ptr<spool::Reader> reader;
        std::vector<Sent> sent;
        bool marked = false;
        std::uint64_t key = 0;
        x::errors::Error err;
    };

    /// @brief the replay that waits for its search. The search runs once the replay
    /// writer closes, as the Core checks no open for an overlap while the claim of
    /// another writer of the channels covers it.
    std::optional<Search> search;

    /// @brief keeps the search of a replay that the Core refused as an overlap for
    /// after the replay writer closes.
    /// @returns SPILL_STORED, so the writer closes.
    x::errors::Error defer_held(
        std::unique_ptr<spool::Reader> reader,
        std::vector<Sent> sent,
        const bool marked,
        const std::uint64_t key,
        const x::errors::Error &err
    ) {
        this->search = Search{
            .reader = std::move(reader),
            .sent = std::move(sent),
            .marked = marked,
            .key = key,
            .err = err,
        };
        return x::errors::Error(SPILL_STORED, err.message());
    }

    /// @brief runs the search of the replay that waits for it, once no writer of the
    /// forwarder is open.
    /// @param ordered true for the replay of the backlog writer, as for replay.
    /// @returns err, or the result of the search.
    x::errors::Error search_held(const x::errors::Error &err, const bool ordered) {
        if (!this->search) return err;
        auto h = std::move(*this->search);
        this->search.reset();
        const auto
            s_err = this->skip_held(*h.reader, h.sent, h.marked, h.key, h.err, ordered);
        // Only the backlog waits for a hold, and the backoff gives it the segment.
        if (!ordered && s_err.matches(HELD))
            return x::errors::Error(SPILL_UNREAD, s_err.message());
        return s_err;
    }

    /// @returns what the Core stores at the times of sent, a replay of a segment with
    /// header. None without read_times, or when the first frame has no time to read.
    /// SPILL_UNREAD past the drain deadline or when a read fails.
    std::pair<std::optional<spool::HeldTimes>, x::errors::Error>
    held_times(const spool::Header &header, const std::vector<Sent> &sent) {
        if (this->read_times == nullptr || sent.empty() || sent.front().times.empty())
            return {std::nullopt, x::errors::NIL};
        std::vector<std::vector<spool::ChannelTime>> times;
        times.reserve(sent.size());
        for (const auto &s: sent)
            times.push_back(s.times);
        auto [held, err] = spool::HeldTimes::read(
            times,
            [this, &header](const spool::ChannelBounds &bounds) {
                return this->read_held(bounds, spool::types_of(header));
            }
        );
        if (err) return {std::nullopt, err};
        return {std::move(held), x::errors::NIL};
    }

    /// @returns the times that the Core stores on each channel of bounds, within its
    /// range, or SPILL_UNREAD past the drain deadline or when the read fails.
    std::pair<spool::StoredTimes, x::errors::Error> read_held(
        const spool::ChannelBounds &bounds,
        const std::unordered_map<std::uint32_t, x::telem::DataType> &types
    ) {
        if (this->expired())
            return {
                {},
                x::errors::Error(
                    SPILL_UNREAD,
                    "the drain deadline passed before the read of stored samples"
                ),
            };
        // The close cancels a read that outlasts the drain deadline, as for an open.
        auto canceler = std::make_shared<freighter::Canceler>();
        {
            std::lock_guard lock(this->mu);
            if (this->closing && this->expired()) canceler->cancel();
            this->opening = canceler;
        }
        auto [times, err] = this->read_times(bounds, types, canceler);
        {
            std::lock_guard lock(this->mu);
            this->opening = nullptr;
        }
        if (!err) return {std::move(times), x::errors::NIL};
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " failed to read the stored samples of spooled frames: " << err;
        return {
            {},
            x::errors::Error(
                SPILL_UNREAD,
                "failed to read stored samples: " + err.message()
            ),
        };
    }

    /// @brief drops and counts as refused the spooled frame of sent after the Core
    /// refused, with err, samples of it that it does not store, such as ones that fall
    /// inside other data that the Core stores.
    void drop_refused(const Sent &sent, const x::errors::Error &err) {
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " dropped samples of a spooled frame at "
                     << sent.start.value_or(x::telem::Timestamp(0))
                     << ", since the Core refused them: " << err;
        this->note_refused(err, 1);
    }

    /// @returns the config of a writer that only stores spooled frames from start. It
    /// names the unit of each channel of the segments, also no unit, as the channel can
    /// get another one before the replay.
    [[nodiscard]] synnax::framer::WriterConfig
    backlog_config(const x::telem::Timestamp start) const {
        auto config = this->config;
        config.mode = synnax::framer::PersistOnly;
        config.on_late = nullptr;
        config.start = start;
        config.enable_auto_commit = false;
        if (!this->header) return config;
        for (const auto &[channel, unit]: spool::units_of(*this->header))
            config.units.try_emplace(channel, unit);
        return config;
    }

    /// @returns true when the Core refuses a writer that starts at start as an overlap,
    /// so it holds a frame at start, and any other open error.
    std::pair<bool, x::errors::Error> held_at(const x::telem::Timestamp start) {
        auto config = this->config;
        config.start = start;
        // The check must not take a channel from another writer.
        config.authorities = {0};
        config.err_on_unauthorized = false;
        // A persist only check claims only its start, so it does not join the claim of
        // the live writer, and the Core gives it a subject of its own.
        config.mode = synnax::framer::PersistOnly;
        config.on_late = nullptr;
        // close() cancels the check at the drain deadline, as it does a main open.
        auto canceler = std::make_shared<freighter::Canceler>();
        {
            std::lock_guard lock(this->mu);
            if (this->closing && this->expired()) canceler->cancel();
            this->opening = canceler;
        }
        x::defer::defer done([this] {
            std::lock_guard lock(this->mu);
            this->opening = nullptr;
        });
        auto [writer, err] = this->server->open_writer(config, canceler);
        if (err) {
            if (err.matches(x::errors::OVERLAP)) return {true, x::errors::NIL};
            return {false, err};
        }
        if (const auto c_err = writer->close())
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to close a writer that checked the Core: "
                         << c_err;
        return {false, x::errors::NIL};
    }

    /// @brief sends the samples that the Core lacks of the first frames of sent, a
    /// replay of the segment key, with one writer for the channels of a time group that
    /// lack the same ones, and drops and counts the frames with samples that the Core
    /// refuses. Calls refuse_range for samples of one frame that the Core refuses alone
    /// as not valid. Sends at most count frames, and stops after MAX_MISSING_BYTES of
    /// them.
    /// @param ordered stops before a frame that another forwarder or the drainer has
    /// earlier spooled frames for. When that is the first one, the backlog waits for
    /// its turn.
    /// Once a hold expires, an ordered send drops and counts as uncontrolled the
    /// samples that another writer holds, and ends the hold past them.
    /// @returns the frames it handled, or the error after which they must go again.
    std::pair<size_t, x::errors::Error> send_missing(
        const std::uint64_t key,
        const spool::HeldTimes &held,
        const std::vector<Sent> &sent,
        const size_t count,
        const bool ordered,
        const x::errors::Error &refusal
    ) {
        // The reader of the replay is past these frames.
        auto [reader, err] = this->spool->open_reader(key);
        if (err) return {0, x::errors::Error(SPILL_UNREAD, err.message())};
        std::vector<x::telem::Frame> frames;
        size_t bytes = 0;
        while (frames.size() < count && bytes < MAX_MISSING_BYTES) {
            auto [fr, read_err] = reader->read();
            if (read_err)
                return {0, x::errors::Error(SPILL_UNREAD, read_err.message())};
            if (!fr) break;
            const auto &at = sent[frames.size()];
            if (reader->offset() != at.end) continue;
            if (ordered && at.start &&
                this->order->blocked(
                    this->owner,
                    *fr->channels,
                    *at.start,
                    !this->drainer_expired
                )) {
                if (!frames.empty()) break;
                this->wait_turn(key, *fr->channels, *at.start);
                return {0, x::errors::Error(SPILL_STORED, refusal.message())};
            }
            if (this->split && this->split->key == key && this->split->end == at.end)
                *fr = fr->keep([&](const std::uint32_t channel) {
                    return !this->split->done.contains(
                        group_of(reader->header, channel)
                    );
                });
            this->strip_refused(key, *reader, *fr);
            bytes += frame_bytes(*fr);
            frames.push_back(std::move(*fr));
        }
        std::set<size_t> uncontrolled;
        const bool drop_held = ordered && this->held_expired;
        bool held_run = false;
        auto cause = refusal;
        const auto [lost, write_err] = spool::write_missing(
            held.missing(frames, 0, frames.size()),
            [&](
                const spool::MissingRun &run,
                const std::span<spool::MissingRun::Part> parts
            ) -> std::pair<bool, x::errors::Error> {
                const auto group = group_of(reader->header, run.channels.front());
                if (this->in_refused(group, parts.front().start))
                    return {false, x::errors::NIL};
                const auto w_err = this->write_run(run, parts);
                if (!w_err) return {true, x::errors::NIL};
                const bool is_held = w_err.matches(HELD);
                if (is_held && !drop_held) return {false, w_err};
                held_run = held_run || is_held;
                if (is_held || w_err.matches(x::errors::UNAUTHORIZED)) {
                    for (const auto &part: parts)
                        uncontrolled.insert(part.frame);
                    return {true, x::errors::NIL};
                }
                if (refused(w_err) || w_err.matches(x::errors::OVERLAP)) {
                    cause = w_err;
                    if (refused(w_err) && parts.size() == 1)
                        this->refuse_range(
                            reader->header,
                            parts.front().samples,
                            group
                        );
                    return {false, x::errors::NIL};
                }
                return {false, w_err};
            }
        );
        if (write_err) return {0, write_err};
        if (held_run)
            this->held_dropped = true;
        else if (ordered && (!this->held_expired || this->held_dropped))
            this->end_hold();
        for (const auto i: lost) {
            uncontrolled.erase(i);
            this->drop_refused(sent[i], cause);
        }
        std::lock_guard lock(this->mu);
        this->drops.uncontrolled += uncontrolled.size();
        this->dropped_total = this->drops.total();
        return {frames.size(), x::errors::NIL};
    }

    /// @brief writes and commits parts of run through a writer on the channels of run.
    x::errors::Error write_run(
        const spool::MissingRun &run,
        const std::span<const spool::MissingRun::Part> parts
    ) {
        std::vector<std::uint32_t> others;
        for (const auto channel: this->config.channels)
            if (!run.writes(channel)) others.push_back(channel);
        std::ranges::sort(others);
        std::vector<x::telem::Frame> frames;
        frames.reserve(parts.size());
        for (const auto &part: parts)
            frames.push_back(part.samples.shallow_copy());
        return this->write_spooled(parts.front().start, others, frames);
    }

    /// @brief writes and commits frames through a synnax::framer::PersistOnly writer
    /// that starts at start, on the channels of the config that are not in dropped.
    /// @param dropped sorted.
    x::errors::Error write_spooled(
        const x::telem::Timestamp start,
        const std::vector<std::uint32_t> &dropped,
        const std::vector<x::telem::Frame> &frames
    ) {
        auto config = this->backlog_config(start);
        const auto map = keep_present(config, dropped);
        // The canceler ends the writer too, so a close at the drain deadline does not
        // wait for its commit.
        auto canceler = std::make_shared<freighter::Canceler>();
        {
            std::lock_guard lock(this->mu);
            if (this->closing && this->expired()) canceler->cancel();
            this->opening = canceler;
        }
        x::defer::defer done([this] {
            std::lock_guard lock(this->mu);
            this->opening = nullptr;
        });
        auto [writer, err] = this->server->open_writer(config, canceler);
        if (err) return err;
        for (const auto &fr: frames) {
            err = map.empty() ? writer->write(fr)
                              : writer->write(spool::remap(fr, map));
            if (err) break;
        }
        if (!err) err = writer->commit();
        if (const auto c_err = writer->close(); !err) err = c_err;
        return err;
    }

    /// @brief handles an overlap that the Core reported for sent, the frames that
    /// reader sent since the last commit. With read_times, it reads which samples the
    /// Core stores, sends what it lacks of a refused first frame and of the frames
    /// after it that it stores in part, and moves the read offset past them. A failed
    /// read, or one past the drain deadline, changes nothing, so the next reopen reads
    /// again after a backoff. Without read_times, or for a first frame with no time
    /// to read, the Core holds a prefix of them and of the marked frames after them,
    /// such as after a lost writer or a Driver restart. A binary search over writer
    /// opens finds the first frame that it does not hold, and the read offset moves
    /// before it, so the next writer starts there. Without timestamps, past the drain
    /// deadline, after an open error, or when the search finds no held frame, the
    /// next writer commits each marked frame alone.
    /// @param marked true when sent is one frame that an earlier writer sent.
    /// @param ordered as for replay.
    /// @param opened true when the Core refused an open at the first frame of sent.
    /// @returns SPILL_STORED, SPILL_UNREAD when the read offset fails to store or the
    /// read of stored samples fails, or the error of a writer of missing samples.
    x::errors::Error skip_held(
        spool::Reader &reader,
        std::vector<Sent> &sent,
        const bool marked,
        const std::uint64_t key,
        const x::errors::Error &err,
        const bool ordered,
        const bool opened = false
    ) {
        this->search_failed = false;
        const auto stored = [&](const size_t held) {
            if (held > 0)
                if (const auto o_err = reader.commit(sent[held - 1].end))
                    // A backoff keeps a failing disk from a reopen loop.
                    return x::errors::Error(
                        SPILL_UNREAD,
                        "segment " + std::to_string(key) +
                            ": failed to store the read offset: " + o_err.message()
                    );
            return x::errors::Error(
                SPILL_STORED,
                "segment " + std::to_string(key) + ": " + err.message()
            );
        };
        const auto fallback = [&] {
            if (!marked) reader.mark_sent();
            this->search_failed = true;
            return stored(marked ? 1 : 0);
        };
        // The marked frames after a marked one go into the search too.
        if (marked)
            while (true) {
                auto [fr, read_err] = reader.read();
                if (read_err || !fr || !reader.sent(reader.offset())) break;
                sent.push_back(sent_of(*fr, reader.offset()));
            }
        const auto [held, read_err] = this->held_times(reader.header, sent);
        // A guess could skip frames that the Core lost, so the next reopen reads the
        // samples again after a backoff.
        if (read_err)
            return x::errors::Error(
                SPILL_UNREAD,
                "segment " + std::to_string(key) + ": " + read_err.message()
            );
        if (held) {
            const auto part = [&held](const Sent &s) { return held->part(s.times); };
            const auto none = [&part](const Sent &s) {
                return part(s) == spool::HeldPart::NONE;
            };
            // The Core refused the first frame, so it holds the frame or takes only
            // some of it.
            const auto unheld = std::ranges::find_if(
                sent.begin() + (marked || opened ? 1 : 0),
                sent.end(),
                none
            );
            auto lo = static_cast<size_t>(unheld - sent.begin());
            // The Core holds none of the frames, so the next writer commits each one
            // alone, and the refusal names the frame.
            if (lo == 0) {
                reader.mark_sent();
                return stored(0);
            }
            if (!std::ranges::all_of(sent.begin(), unheld, [&part](const Sent &s) {
                    return part(s) == spool::HeldPart::ALL;
                })) {
                // After a hold expires, a refusal must name one frame.
                const auto [handled, s_err] = this->send_missing(
                    key,
                    *held,
                    sent,
                    ordered && this->held_expired ? 1 : lo,
                    ordered,
                    err
                );
                if (s_err) return s_err;
                lo = handled;
            }
            const auto s_err = stored(lo);
            if (s_err.matches(SPILL_UNREAD)) return s_err;
            // Each frame after a frame that the Core does not hold goes alone, so a
            // refusal of one skips only it.
            if (std::ranges::all_of(
                    sent.begin() + static_cast<std::ptrdiff_t>(lo),
                    sent.end(),
                    none
                ))
                reader.clear_sent();
            else if (!marked)
                reader.mark_sent();
            this->search_failed = false;
            return s_err;
        }
        // The Core holds a marked frame that it refused.
        size_t lo = marked ? 1 : 0;
        size_t hi = sent.size();
        while (lo < hi) {
            // A stop must not wait on the opens of the search.
            if (this->expired()) return fallback();
            const auto mid = lo + (hi - lo) / 2;
            const auto start = sent[mid].start;
            if (!start) return fallback();
            const auto [held, open_err] = this->held_at(*start);
            // The next open reports the error, and the reopen goes on as without the
            // search.
            if (open_err) return fallback();
            if (held)
                lo = mid + 1;
            else
                hi = mid;
        }
        if (lo == 0) return fallback();
        const auto s_err = stored(lo);
        if (s_err.matches(SPILL_UNREAD)) return s_err;
        // The Core holds none of the frames after the read offset, so the next writer
        // starts at the first of them and sends them together.
        reader.clear_sent();
        this->search_failed = false;
        return s_err;
    }

    /// @brief gives the drainer a segment that the Core holds all of but that failed
    /// to remove, such as one that another process holds open on Windows. It stores
    /// the read offset at end first, so the drainer reads no frame and removes it. Only
    /// logs err when the remove already forgot the segment.
    void hand_off_sent(
        const std::uint64_t key,
        const std::uint64_t end,
        const x::errors::Error &err
    ) {
        if (!this->spool->is_closed(key)) {
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " removed spill segment " << key
                         << ", but a later step failed: " << err;
            return;
        }
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " failed to remove spill segment " << key
                     << ", so the drainer removes it: " << err;
        auto [reader, o_err] = this->spool->open_reader(key);
        if (!o_err) o_err = reader->commit(end);
        reader.reset();
        if (o_err)
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to store the read offset of spill segment " << key
                         << ": " << o_err;
        this->spool->share(key);
    }

    /// @brief commits the replayed frames of writer.
    /// @returns synnax::errors::DISK_FULL when the Core did not store one of them, so
    /// the replay keeps them.
    static x::errors::Error commit_stored(::driver::pipeline::Writer &writer) {
        const auto err = writer.commit();
        if (writer.unsaved()) return synnax::errors::DISK_FULL;
        return err;
    }

    /// @brief sends the frames of run to writer in order. Once commit_interval passes
    /// or commit_frames frames go out, and at the end of each segment, it commits on
    /// the Core, then stores the read offset, so a reader of the segment starts after
    /// the frames that the Core confirmed. It removes each segment once the Core
    /// confirms all of it, and gives what is left to the drainer once the drain timeout
    /// passes. When a commit lacks control, it counts the frames of the commit as
    /// Drops::uncontrolled and goes on. When the Core refuses frames as not valid, the
    /// next writer sends them again one by one and drops the refused ones.
    /// @returns the Core error, SPILL_UNREAD, SPILL_SHARED, or SPILL_STORED that
    /// stopped it. run keeps the unsent segments then. The spool marks the unconfirmed
    /// frames as sent, or, after an overlap at a marked frame, stores the read offset
    /// past it.
    /// @param alone commits each frame alone, so a refusal of a commit names one frame.
    /// @param ordered yields with SPILL_YIELD and sets turn_blocked at a frame that
    /// another forwarder or the drainer has earlier spooled frames for. Only the
    /// backlog writer waits, so a replay on the live writer does not hold back newer
    /// frames. It also yields and sets regroup at a frame whose dropped channels are
    /// not backlog_dropped.
    /// @param writer sits at a commit, since a commit reports each write that the Core
    /// refused since the last one, and the replay counts only its own frames.
    /// @param deadline the time on clock after which it yields with SPILL_YIELD at the
    /// next commit.
    x::errors::Error replay(
        ::driver::pipeline::Writer &writer,
        Spill &run,
        const std::chrono::steady_clock::time_point deadline =
            std::chrono::steady_clock::time_point::max(),
        const bool alone = false,
        const bool ordered = false
    ) {
        this->end_spill(run);
        while (!run.keys.empty()) {
            if (this->expired()) {
                this->share(run);
                return x::errors::NIL;
            }
            const auto key = run.keys.front();
            auto [reader, err] = this->spool->open_reader(key);
            if (err) {
                const auto un_err = this->unreadable(key, err);
                if (!un_err || un_err.matches(SPILL_SHARED)) run.keys.pop_front();
                if (un_err) return un_err;
                continue;
            }
            size_t unconfirmed = 0;
            size_t frames = 0;
            std::vector<Sent> sent;
            auto committed_at = this->clock();
            // Commits the frames before offset at, so the marks of the segment can
            // move past them. Returns the error that ends the replay, if any.
            const auto confirm = [&](const std::uint64_t at) -> x::errors::Error {
                if (const auto c_err = commit_stored(writer)) {
                    if (c_err.matches(HELD)) {
                        this->held_frames = std::max<size_t>(frames, 1);
                        reader.reset();
                        return c_err;
                    }
                    if (c_err.matches(x::errors::OVERLAP))
                        return this->defer_held(
                            std::move(reader),
                            std::move(sent),
                            false,
                            key,
                            c_err
                        );
                    if (!c_err.matches(x::errors::UNAUTHORIZED)) {
                        if (refused(c_err))
                            return this->refuse(reader, false, key, c_err);
                        reader->mark_sent();
                        reader.reset();
                        return c_err;
                    }
                    std::lock_guard lock(this->mu);
                    this->drops.uncontrolled += frames;
                    this->dropped_total = this->drops.total();
                }
                unconfirmed = 0;
                frames = 0;
                sent.clear();
                committed_at = this->clock();
                if (const auto o_err = reader->commit(at)) {
                    LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                                 << " failed to store the read offset of spill segment "
                                 << key << ": " << o_err;
                    reader->mark_sent();
                }
                return x::errors::NIL;
            };
            while (true) {
                const auto before = reader->offset();
                auto [fr, read_err] = reader->read();
                if (read_err) {
                    if (unconfirmed > 0) {
                        // No later replay sends the frames of a segment set aside.
                        if (spool::is_bad(read_err)) {
                            if (const auto c_err = confirm(before)) return c_err;
                        } else
                            reader->mark_sent();
                    }
                    reader.reset();
                    const auto un_err = this->unreadable(key, read_err);
                    if (un_err.matches(SPILL_SHARED)) run.keys.pop_front();
                    if (un_err) return un_err;
                    break;
                }
                if (fr && ordered) {
                    auto dropped = reader->dropped();
                    std::ranges::sort(dropped);
                    if (dropped != this->backlog_dropped) {
                        if (unconfirmed > 0) {
                            if (const auto c_err = confirm(before)) return c_err;
                        } else if (const auto o_err = reader->commit(before))
                            LOG(WARNING)
                                << "[bypass.forwarder] " << this->config.subject.name
                                << " failed to store the read offset of spill segment "
                                << key << ": " << o_err;
                        this->regroup = true;
                        reader.reset();
                        return SPILL_YIELD;
                    }
                    if (!this->backlog_map.empty())
                        *fr = spool::remap(*fr, this->backlog_map);
                }
                // An earlier writer sent a marked frame, so the replay commits each one
                // alone to learn whether the Core holds it.
                const bool marked = fr && reader->sent(reader->offset());
                // The marks of the segment stay at its first frame that the Core has
                // not confirmed, so a later replay of that frame keeps its place.
                // Before the replay yields to an earlier writer, it confirms its
                // frames, or that writer would wait for this mark. The backlog writer
                // then closes, so its claim leaves the gap free for that writer.
                const auto time = fr && this->order != nullptr
                                    ? spool::first_timestamp(*fr)
                                    : std::nullopt;
                if (ordered && time &&
                    this->order->blocked(
                        this->owner,
                        *fr->channels,
                        *time,
                        !this->drainer_expired
                    )) {
                    if (unconfirmed > 0)
                        if (const auto c_err = confirm(before)) return c_err;
                    this->wait_turn(key, *fr->channels, *time);
                    reader.reset();
                    return SPILL_YIELD;
                }
                if (time && unconfirmed == 0) this->order->advance(key, *time);
                if (fr && marked && this->split && this->split->key == key &&
                    this->split->end == reader->offset()) {
                    if (unconfirmed > 0)
                        if (const auto c_err = confirm(before)) return c_err;
                    if (const auto s_err = this->send_split(writer, reader, *fr, key))
                        return s_err;
                    sent.clear();
                    continue;
                }
                if (fr && !fr->empty()) {
                    this->strip_refused(key, *reader, *fr);
                    if (fr->empty()) continue;
                }
                if (fr) {
                    if (const auto w_err = writer.write(*fr)) {
                        if (w_err.matches(HELD)) {
                            this->held_frames = frames + 1;
                            reader.reset();
                            return w_err;
                        }
                        // With auto-commit, the Core reports an overlap at a write.
                        if (w_err.matches(x::errors::OVERLAP)) {
                            sent.push_back(sent_of(*fr, reader->offset()));
                            return this->defer_held(
                                std::move(reader),
                                std::move(sent),
                                marked,
                                key,
                                w_err
                            );
                        }
                        if (refused(w_err))
                            return this->refuse(reader, marked, key, w_err, &*fr);
                        reader->mark_sent();
                        reader.reset();
                        return w_err;
                    }
                    sent.push_back(sent_of(*fr, reader->offset()));
                    unconfirmed += frame_bytes(*fr);
                    frames++;
                    const auto now = this->clock();
                    if (!marked && !alone && frames < this->commit_frames &&
                        now - committed_at < this->commit_interval && now < deadline)
                        continue;
                }
                // The end of a segment with no frame since the last commit has nothing
                // to confirm.
                const auto c_err = frames > 0 ? commit_stored(writer) : x::errors::NIL;
                if (c_err) {
                    if (c_err.matches(HELD)) {
                        this->held_frames = std::max<size_t>(frames, 1);
                        reader.reset();
                        return c_err;
                    }
                    if (c_err.matches(x::errors::OVERLAP))
                        return this->defer_held(
                            std::move(reader),
                            std::move(sent),
                            marked,
                            key,
                            c_err
                        );
                    if (!c_err.matches(x::errors::UNAUTHORIZED)) {
                        if (refused(c_err))
                            return this->refuse(
                                reader,
                                marked,
                                key,
                                c_err,
                                fr ? &*fr : nullptr
                            );
                        reader->mark_sent();
                        reader.reset();
                        return c_err;
                    }
                    std::lock_guard lock(this->mu);
                    this->drops.uncontrolled += frames;
                    this->dropped_total = this->drops.total();
                }
                unconfirmed = 0;
                frames = 0;
                sent.clear();
                committed_at = this->clock();
                if (fr) {
                    if (const auto o_err = reader->commit()) {
                        LOG(WARNING)
                            << "[bypass.forwarder] " << this->config.subject.name
                            << " failed to store the read offset of spill segment "
                            << key << ": " << o_err;
                        // A later reader then sends confirmed frames again.
                        reader->mark_sent();
                    } else {
                        // The Core holds a prefix of the marked frames, so it holds
                        // none after one that it took.
                        if (marked && !c_err) reader->clear_sent();
                    }
                    if (this->clock() >= deadline) {
                        reader.reset();
                        return SPILL_YIELD;
                    }
                    continue;
                }
                const auto end = reader->offset();
                reader.reset();
                if (const auto rm_err = this->spool->remove(key))
                    this->hand_off_sent(key, end, rm_err);
                // The commit can pass the deadline on a slow link, and one more frame
                // would then cost one more commit.
                if (run.keys.size() > 1 && this->clock() >= deadline) {
                    run.keys.pop_front();
                    return SPILL_YIELD;
                }
                break;
            }
            run.keys.pop_front();
        }
        if (const auto err = this->replay_unstored(writer, run)) return err;
        this->spill_refused = false;
        return x::errors::NIL;
    }

    /// @brief sends the frames of run that the spool refused, and removes them from
    /// run. Sends a run of frames that lack the same channels through one writer. When
    /// the Core refuses that writer as not valid, it sends each of them alone, so only
    /// the refused frame stops it. requeue() can force the frames since the last commit
    /// into the budget, so the live writer commits after MAX_UNCONFIRMED_FRAMES, or
    /// after MAX_UNCONFIRMED_BYTES once the frames that all forwarders of the budget
    /// hold this way reach a 1/UNCONFIRMED_SHARE part of it.
    /// @returns synnax::errors::DISK_FULL when the Core did not store one of them. The
    /// frames since the last commit then stay in run. After any other Core error, they
    /// go to unconfirmed, so wait() keeps or counts them as other live frames.
    x::errors::Error replay_unstored(::driver::pipeline::Writer &writer, Spill &run) {
        std::deque<Kept> sent;
        size_t sent_bytes = 0;
        // The frames at the front of run that go alone.
        size_t alone = 0;
        const auto confirm = [&]() -> x::errors::Error {
            if (sent.empty()) return x::errors::NIL;
            auto err = commit_stored(writer);
            if (err.matches(synnax::errors::DISK_FULL))
                run.unstored.insert(
                    run.unstored.begin(),
                    std::make_move_iterator(sent.begin()),
                    std::make_move_iterator(sent.end())
                );
            else if (err.matches(x::errors::UNAUTHORIZED)) {
                this->count_uncontrolled(sent.size());
                err = x::errors::NIL;
            } else if (err) {
                this->keep_sent(sent);
                return err;
            }
            sent.clear();
            this->budget->release_sent(sent_bytes);
            sent_bytes = 0;
            return err;
        };
        while (!run.unstored.empty()) {
            auto &kept = run.unstored.front();
            if (kept.dropped.empty()) {
                this->live_claimed = true;
                if (const auto w_err = writer.write(kept.frame)) {
                    this->keep_sent(sent);
                    return w_err;
                }
                const auto bytes = frame_bytes(kept.frame);
                sent_bytes += bytes;
                this->budget->hold_sent(bytes);
                sent.push_back(std::move(kept));
                run.unstored.pop_front();
                if (sent.size() <
                        std::min(this->commit_frames, MAX_UNCONFIRMED_FRAMES) &&
                    (sent_bytes < MAX_UNCONFIRMED_BYTES || !this->share_reached()))
                    continue;
                if (const auto c_err = confirm()) return c_err;
                continue;
            }
            if (const auto c_err = confirm()) return c_err;
            if (const auto l_err = this->finish_live(writer)) return l_err;
            auto n = alone > 0 ? 1 : this->unstored_run(run.unstored);
            std::vector<x::telem::Frame> frames;
            frames.reserve(n);
            for (size_t i = 0; i < n; i++)
                frames.push_back(run.unstored[i].frame.shallow_copy());
            const auto err = this->write_kept(kept.dropped, frames);
            if (err.matches(x::errors::UNAUTHORIZED)) {
                // The Core refuses the open for the start of the first frame alone.
                if (err.matches(x::errors::HELD)) n = 1;
                this->count_uncontrolled(n);
            } else if (err && n > 1 && err.matches(x::errors::VALIDATION)) {
                alone = n;
                continue;
            } else if (err)
                return err;
            if (alone > 0) alone--;
            run.unstored.erase(
                run.unstored.begin(),
                run.unstored.begin() + static_cast<std::ptrdiff_t>(n)
            );
        }
        return confirm();
    }

    /// @brief adds frames, which the live writer sent since its last commit, to
    /// unconfirmed. The budget counts them as sent already.
    void keep_sent(std::deque<Kept> &frames) {
        for (auto &[frame, dropped]: frames) {
            const auto bytes = frame_bytes(frame);
            std::optional<x::telem::Frame> held;
            this->unconfirmed.push_back(frame_entry(frame, bytes, true, held, dropped));
            this->unconfirmed_bytes += bytes;
        }
    }

    /// @returns the number of frames at the front of frames that lack the same channels
    /// that the authority filter dropped, up to MAX_UNCONFIRMED_FRAMES. Returns 1 when
    /// they do not keep exactly one time group, since the Core commits each group on
    /// its own, and could store a part of the frames that it refuses.
    [[nodiscard]] size_t unstored_run(const std::deque<Kept> &frames) const {
        const auto &dropped = frames.front().dropped;
        const auto groups = std::ranges::count_if(
            this->config.time_groups,
            [&dropped](const auto &group) {
                return std::ranges::any_of(group, [&dropped](const auto key) {
                    return std::ranges::find(dropped, key) == dropped.end();
                });
            }
        );
        if (groups != 1) return 1;
        size_t n = 1;
        while (n < std::min(frames.size(), MAX_UNCONFIRMED_FRAMES) &&
               frames[n].dropped == dropped)
            n++;
        return n;
    }

    /// @returns the channels that the authority filter dropped from the frame of
    /// entry, or null when the frame lacks none.
    [[nodiscard]] static const std::vector<std::uint32_t> *
    dropped_of(const Entry &entry) {
        if (entry.held != Held::ALL || entry.extra == nullptr ||
            entry.extra->dropped.empty())
            return nullptr;
        return &entry.extra->dropped;
    }

    /// @brief commits writer, so that a writer of kept frames can open.
    /// @returns SPILL_BACKLOG when writer sent a frame, since the Core refuses another
    /// writer in the time that the live writer holds. A new live writer then opens
    /// first and sends frames.
    x::errors::Error finish_live(::driver::pipeline::Writer &writer) const {
        if (const auto c_err = writer.commit();
            c_err && !c_err.matches(x::errors::UNAUTHORIZED))
            return c_err;
        return this->live_claimed ? SPILL_BACKLOG : x::errors::NIL;
    }

    /// @brief calls finish_live, and then sends frames as send_kept does.
    x::errors::Error send_after_live(
        ::driver::pipeline::Writer &writer,
        const std::vector<std::uint32_t> &dropped,
        std::vector<x::telem::Frame> frames
    ) {
        if (const auto err = this->finish_live(writer)) return err;
        return this->send_kept(dropped, std::move(frames));
    }

    /// @brief sends frames as write_kept does. Counts frames as uncontrolled when the
    /// Core refuses them for control.
    x::errors::Error send_kept(
        const std::vector<std::uint32_t> &dropped,
        std::vector<x::telem::Frame> frames
    ) {
        std::erase_if(frames, [](const x::telem::Frame &fr) { return fr.empty(); });
        if (frames.empty()) return x::errors::NIL;
        const auto err = this->write_kept(dropped, frames);
        if (!err.matches(x::errors::UNAUTHORIZED)) return err;
        this->count_uncontrolled(frames.size());
        return x::errors::NIL;
    }

    /// @brief sends frames, which lack the channels in dropped that the authority
    /// filter dropped, through a writer on the channels they keep.
    x::errors::Error write_kept(
        std::vector<std::uint32_t> dropped,
        const std::vector<x::telem::Frame> &frames
    ) {
        std::ranges::sort(dropped);
        return this->write_spooled(
            spool::first_timestamp(frames.front()).value_or(x::telem::Timestamp(0)),
            dropped,
            frames
        );
    }

    void count_uncontrolled(const size_t frames) {
        std::lock_guard lock(this->mu);
        this->drops.uncontrolled += frames;
        this->dropped_total = this->drops.total();
    }

    /// @brief drops backlog, which holds no frame to send, and the state of its hold.
    void end_backlog() {
        this->backlog = nullptr;
        this->backlog_dropped.clear();
        this->backlog_map.clear();
        this->regroup = false;
        this->refused_ranges.clear();
        std::erase_if(this->refused_ends, [this](const auto &r) {
            return !this->spool->is_closed(r.first.first);
        });
        this->end_hold();
        this->end_turn_wait();
        this->drainer_expired = false;
    }

    /// @brief ends the wait of the backlog for earlier frames of another writer.
    void end_turn_wait() {
        this->drainer_mark.reset();
        if (!std::exchange(this->turn_blocked, false)) return;
        this->order->set_done(this->owner);
    }

    /// @returns true while the backlog still waits for its turn. A wait for the drainer
    /// alone ends once the drainer keeps its earliest mark for held_wait, as when it
    /// cannot send a segment, so the backlog never waits on it for good.
    bool turn_waits() {
        const bool drainer = !this->drainer_expired;
        const auto &channels = this->turn_channels;
        if (!this->order->blocked(this->owner, channels, this->turn_time, drainer))
            return false;
        if (!drainer ||
            this->order->blocked(this->owner, channels, this->turn_time, false)) {
            this->drainer_mark.reset();
            return true;
        }
        const auto mark = this->order->first_drainer(channels);
        const auto now = this->clock();
        if (!this->drainer_mark || mark != this->drainer_mark) {
            this->drainer_mark = mark;
            this->drainer_since = now;
            return true;
        }
        if (now - this->drainer_since < this->held_wait) return true;
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " stopped waiting for the drainer, which kept its mark for "
                     << std::chrono::duration<double>(this->held_wait).count() << " s";
        this->drainer_expired = true;
        return false;
    }

    /// @brief forgets a hold of the backlog, so the next one waits held_wait again.
    void end_hold() {
        this->held_since.reset();
        this->held_expired = false;
        this->held_dropped = false;
    }

    /// @brief closes the backlog writer, which sits at a commit between slices.
    void close_backlog() {
        if (this->backlog_writer == nullptr) return;
        // The close repeats the error of a refused write, which backlog_failed logs.
        const auto err = this->backlog_writer->close();
        if (err && !err.matches(synnax::errors::DISK_FULL))
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " failed to close its backlog writer: " << err;
        this->backlog_writer = nullptr;
        std::lock_guard lock(this->mu);
        this->backlog_canceler = nullptr;
    }

    /// @brief removes the segment key, which holds no frame after its read offset,
    /// and gives it to the drainer when the removal fails. The Core holds its frames,
    /// so no backlog writer waits for it.
    void remove_read(const std::uint64_t key) {
        auto [reader, err] = this->spool->open_reader(key);
        std::uint64_t end = 0;
        while (!err) {
            auto [fr, r_err] = reader->read();
            err = r_err;
            if (!fr) break;
        }
        if (!err) end = reader->offset();
        reader.reset();
        if (err) {
            this->spool->share(key);
            this->order->remove_segment(key);
            return;
        }
        if (const auto rm_err = this->spool->remove(key))
            this->hand_off_sent(key, end, rm_err);
    }

    /// @brief opens the backlog writer at the first frame of backlog. Ends backlog
    /// when it holds no frame.
    x::errors::Error open_backlog() {
        auto [start, err] = this->peek(this->backlog->keys);
        if (err) return err;
        if (!start) {
            for (const auto key: this->backlog->keys)
                this->remove_read(key);
            this->end_backlog();
            return x::errors::NIL;
        }
        auto config = this->backlog_config(*start);
        this->backlog_map.clear();
        if (!this->backlog_dropped.empty())
            this->backlog_map = keep_present(config, this->backlog_dropped);
        auto canceler = std::make_shared<freighter::Canceler>();
        {
            std::lock_guard lock(this->mu);
            if (this->closing && this->expired()) canceler->cancel();
            this->backlog_canceler = canceler;
        }
        auto [writer, open_err] = this->server->open_writer(config, canceler);
        if (open_err) {
            {
                std::lock_guard lock(this->mu);
                this->backlog_canceler = nullptr;
            }
            this->held_frames = 1;
            // The Core holds the first frames of the backlog, such as after a lost
            // commit response.
            if (open_err.matches(x::errors::OVERLAP)) return this->skip_held_start();
            return open_err;
        }
        this->backlog_writer = std::move(writer);
        return x::errors::NIL;
    }

    /// @brief removes from config the channels of dropped, with their authorities, data
    /// types, and units, and from its time groups, with the groups that lose every
    /// channel.
    /// @param dropped sorted.
    /// @returns the new position of each time group of config, or x::telem::NO_GROUP
    /// for a group it removed, as spool::remap takes it.
    static std::vector<std::uint32_t> keep_present(
        synnax::framer::WriterConfig &config,
        const std::vector<std::uint32_t> &dropped
    ) {
        const bool each = config.authorities.size() == config.channels.size() &&
                          config.authorities.size() > 1;
        std::vector<synnax::channel::Key> channels;
        std::vector<x::control::Authority> authorities;
        for (std::size_t i = 0; i < config.channels.size(); i++) {
            const auto key = config.channels[i];
            if (std::ranges::binary_search(dropped, key)) continue;
            channels.push_back(key);
            if (each) authorities.push_back(config.authorities[i]);
        }
        config.channels = std::move(channels);
        if (each) config.authorities = std::move(authorities);
        // The Core refuses a writer with the type or the unit of a channel that it does
        // not open.
        const auto gone = [&config](const auto &named) {
            return std::ranges::find(config.channels, named.first) ==
                   config.channels.end();
        };
        std::erase_if(config.data_types, gone);
        std::erase_if(config.units, gone);
        std::vector<std::uint32_t> map;
        std::vector<std::vector<synnax::channel::Key>> groups;
        for (const auto &group: config.time_groups) {
            std::vector<synnax::channel::Key> keys;
            for (const auto key: group)
                if (std::ranges::find(config.channels, key) != config.channels.end())
                    keys.push_back(key);
            if (keys.empty()) {
                map.push_back(x::telem::NO_GROUP);
                continue;
            }
            map.push_back(static_cast<std::uint32_t>(groups.size()));
            groups.push_back(std::move(keys));
        }
        config.time_groups = std::move(groups);
        return map;
    }

    /// @brief moves the read offset of the first segment of backlog with an unread
    /// frame past the frames at its start that the Core holds, with the search of
    /// skip_held. Removes the segments before it.
    x::errors::Error skip_held_start() {
        std::uint64_t key = 0;
        std::unique_ptr<spool::Reader> reader;
        std::vector<Sent> sent;
        while (sent.empty()) {
            if (this->backlog->keys.empty()) return x::errors::Error(SPILL_STORED, "");
            key = this->backlog->keys.front();
            auto [opened, err] = this->spool->open_reader(key);
            if (err) return x::errors::Error(SPILL_UNREAD, err.message());
            reader = std::move(opened);
            while (sent.size() < this->commit_frames) {
                auto [fr, r_err] = reader->read();
                if (r_err && sent.empty())
                    return x::errors::Error(SPILL_UNREAD, r_err.message());
                // The next open sets the segment aside at a frame that fails its
                // checks, once the frames before it are done.
                if (r_err || !fr) break;
                sent.push_back(sent_of(*fr, reader->offset()));
            }
            if (!sent.empty()) break;
            reader.reset();
            this->remove_read(key);
            this->backlog->keys.pop_front();
        }
        const auto s_err = this->skip_held(
            *reader,
            sent,
            false,
            key,
            x::errors::OVERLAP,
            true,
            true
        );
        // Without a result of the search, the next open waits out a backoff.
        if (std::exchange(this->search_failed, false))
            return x::errors::Error(SPILL_UNREAD, s_err.message());
        return s_err;
    }

    /// @brief drops and counts as Drops::uncontrolled the next frames frames of
    /// backlog, which another writer holds the time range of.
    void drop_backlog(size_t frames) {
        size_t dropped = 0;
        while (frames > 0 && this->backlog != nullptr && !this->backlog->keys.empty()) {
            const auto key = this->backlog->keys.front();
            auto [reader, err] = this->spool->open_reader(key);
            if (err) break;
            bool end = false;
            while (frames > 0) {
                auto [fr, r_err] = reader->read();
                if (r_err) break;
                if (!fr) {
                    end = true;
                    break;
                }
                frames--;
                dropped++;
            }
            if (!end) {
                if (const auto o_err = reader->commit())
                    LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                                 << " failed to store the read offset of spill segment "
                                 << key << ": " << o_err;
                break;
            }
            reader.reset();
            this->remove_read(key);
            this->backlog->keys.pop_front();
        }
        std::lock_guard lock(this->mu);
        this->drops.uncontrolled += dropped;
        this->dropped_total = this->drops.total();
    }

    /// @brief handles err, which stopped the backlog writer.
    /// @returns the error that ends the live writer too, or NIL.
    x::errors::Error backlog_failed(const x::errors::Error &err) {
        const auto now = std::chrono::steady_clock::now();
        if (err.matches(HELD)) {
            const auto held_now = this->clock();
            if (!this->held_since) this->held_since = held_now;
            if (this->held_expired) {
                this->drop_backlog(this->held_frames);
                this->held_dropped = true;
                this->backlog_at = now;
            } else if (held_now - *this->held_since >= this->held_wait) {
                // The refused commit can hold frames from before the held range.
                this->held_expired = true;
                this->backlog_at = now;
            } else
                this->backlog_at = now + this->backoff.base_interval.chrono();
            this->report();
            return x::errors::NIL;
        }
        if (err.matches(SPILL_STORED) || err.matches(SPILL_SHARED)) {
            this->backlog_at = now;
            if (this->turn_blocked) this->report();
            return x::errors::NIL;
        }
        if (err.matches(SPILL_UNREAD)) {
            this->backlog_at = now + this->backoff.base_interval.chrono();
            return x::errors::NIL;
        }
        // The live writer goes on while the disk of the Core is full.
        if (err.matches(synnax::errors::DISK_FULL)) {
            this->full_tries++;
            const auto interval = this->backoff.interval(this->full_tries);
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " backlog retry " << this->full_tries << " in "
                         << interval.seconds() << " s: " << err;
            this->backlog_at = now + interval.chrono();
            return x::errors::NIL;
        }
        // A lost Core ends the live writer too, and both open again after the backoff.
        // The Core can hold the frames of a commit that the link lost, so its disk had
        // room.
        this->full_tries = 0;
        return err;
    }

    /// @brief sends one slice of backlog on the backlog writer, opening it first.
    /// @returns the error that ends the live writer too, or NIL.
    x::errors::Error step_backlog() {
        if (this->backlog == nullptr) return x::errors::NIL;
        const auto now = std::chrono::steady_clock::now();
        if (now < this->backlog_at) return x::errors::NIL;
        // The backlog opens no writer until its turn comes.
        if (this->turn_blocked && this->turn_waits()) {
            this->backlog_at = now + ORDER_POLL;
            return x::errors::NIL;
        }
        this->end_turn_wait();
        if (this->backlog_writer == nullptr) {
            if (const auto err = this->open_backlog()) return this->backlog_failed(err);
            if (this->backlog == nullptr) return x::errors::NIL;
        }
        // After a hold expires, each commit finds whether the Core holds its frame.
        auto err = this->replay(
            *this->backlog_writer,
            *this->backlog,
            this->clock() + this->backlog_slice,
            this->held_expired,
            true
        );
        if (this->turn_blocked) {
            // The other writer sends in the gap, which the claim of this writer would
            // reach, so the next turn opens a new writer.
            this->close_backlog();
            this->backlog_at = now + ORDER_POLL;
            this->report();
        }
        if (std::exchange(this->regroup, false)) {
            this->close_backlog();
            this->backlog_at = now;
        }
        if (!err || err.matches(SPILL_YIELD)) {
            this->full_tries = 0;
            // Frames before the held range commit too, so only a commit after a drop
            // is past it.
            if (!this->held_expired || this->held_dropped) this->end_hold();
            if (!err) {
                this->close_backlog();
                if (this->backlog->keys.empty()) this->end_backlog();
            }
            return x::errors::NIL;
        }
        this->close_backlog();
        return this->backlog_failed(this->search_held(err, true));
    }

    /// @returns true while the backlog writer has a slice to send now.
    [[nodiscard]] bool backlog_due() const {
        return this->backlog != nullptr &&
               std::chrono::steady_clock::now() >= this->backlog_at;
    }

    /// @brief drops and counts as refused the largest of the live frames that the Core
    /// has not confirmed, after it refused one of them for its size with err. They are
    /// the frames sent since the last commit and the ones at the front of the queue
    /// that one send takes. The largest one is always over the limit, as one of them
    /// is.
    /// @returns false when there is no such frame.
    bool drop_largest(const x::errors::Error &err) {
        const auto bytes_of = [](const Entry &entry) {
            const auto *fr = std::get_if<x::telem::Frame>(&entry.op);
            return fr == nullptr ? size_t{0} : frame_bytes(*fr);
        };
        const auto sent = std::ranges::max_element(this->unconfirmed, {}, bytes_of);
        const size_t largest = sent == this->unconfirmed.end() ? 0 : bytes_of(*sent);
        size_t dropped = 0;
        {
            std::lock_guard lock(this->mu);
            if (!this->queue.empty()) {
                const auto n = std::max<size_t>(lacking_run(this->queue), 1);
                const auto entry = std::ranges::max_element(
                    this->queue.begin(),
                    this->queue.begin() + static_cast<std::ptrdiff_t>(n),
                    {},
                    bytes_of
                );
                if (const auto bytes = bytes_of(*entry); bytes > largest) {
                    dropped = bytes;
                    this->unqueue(*entry);
                    this->budget->release(entry->bytes);
                    this->queue.erase(entry);
                } else if (
                    const auto *run = std::get_if<std::shared_ptr<Spill>>(&entry->op);
                    // A spill whose thread runs was not sent yet.
                    run != nullptr && !(*run)->thread.joinable()
                ) {
                    auto &unstored = (*run)->unstored;
                    const auto kept = std::ranges::max_element(
                        unstored,
                        {},
                        [](const Kept &k) { return frame_bytes(k.frame); }
                    );
                    if (kept != unstored.end() && frame_bytes(kept->frame) > largest) {
                        dropped = frame_bytes(kept->frame);
                        unstored.erase(kept);
                    }
                }
            }
        }
        if (dropped == 0) {
            if (largest == 0) return false;
            dropped = largest;
            this->unconfirmed_bytes -= sent->bytes;
            this->budget->release_sent(sent->bytes);
            this->unconfirmed.erase(sent);
        }
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                     << " dropped a frame of " << format_size(dropped)
                     << ", which is too large for the Core: " << err;
        this->note_refused(err, 1);
        return true;
    }

    /// @brief waits out the backoff after a Core error, or until retry(), and reports
    /// the queue while it waits. When spooled, it spools the queue and returns true
    /// with the queue spooled and synced, so the backlog writer of the next open sends
    /// the outage. Returns false once close() begins, so a stop never waits it
    /// out.
    bool back_off(const x::errors::Error &err, const bool spooled) {
        this->failures++;
        const auto interval = this->backoff.interval(this->failures);
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name << " retry "
                     << this->failures << " in " << interval.seconds() << " s: " << err;
        const auto until = std::chrono::steady_clock::now() + interval.chrono();
        // The queue keeps the frames that the spool cannot take now.
        bool spooling = spooled;
        while (true) {
            const auto woke = this->wait_batch(until, spooling);
            if (woke == Woke::STOP) return false;
            if (spooling && this->spool_batch()) spooling = false;
            const bool done = woke == Woke::RETRY ||
                              std::chrono::steady_clock::now() >= until;
            // The next open can block for longer than the sync interval.
            if (this->segment != nullptr) {
                const auto err = done ? this->segment->sync()
                                      : this->segment->sync_if_due();
                if (err) this->failed_sync(err);
            }
            if (done) return true;
            this->report();
        }
    }

    /// @brief backs off after a transient Core error, or a refusal for the control
    /// subject within subject_wait. After a live overlap it always reopens, after a
    /// wait when overlaps repeat within REFUSAL_WINDOW. It drops a live frame that is
    /// too large for the Core, and always reopens at once. It also reopens after the
    /// first live refusal within REFUSAL_WINDOW. With a spool, it spools the queue
    /// first. Any other Core error stops the forwarder. After each live error, it keeps
    /// the frames sent since the last commit in the spool, or drops and counts them.
    /// Returns false when the forwarder must stop.
    /// @param live is true for an error from the frames or changes that the forwarder
    /// sent to an open writer, not from an open or a claim.
    bool wait(const x::errors::Error &err, const bool live = false) {
        if ((err.matches(SPILL_STORED) || err.matches(SPILL_SHARED) ||
             err.matches(SPILL_BACKLOG)) &&
            !this->expired())
            return true;
        // The Core takes the frames around one that is too large for it, so the
        // forwarder goes on without that frame, however often one comes.
        if (live && err.matches(freighter::RESOURCE_EXHAUSTED) && !this->expired() &&
            this->drop_largest(err)) {
            this->settle();
            this->keep_unconfirmed();
            if (this->spool != nullptr) this->spool_queue();
            return true;
        }
        // The Core holds a live frame, such as one that a lost writer sent. The live
        // writer claims no time before its first frame, so the Core reports this at
        // a write and not at the open. The backlog writer skips the frames that the
        // Core holds. Overlaps that go on, as while the clock of the host is behind the
        // stamps of another writer, show on the task status. Each one waits the base
        // interval, because the open before it succeeded. They never stop the
        // forwarder, as that would stop the control of the task.
        if (live && err.matches(x::errors::OVERLAP) && !this->expired()) {
            const auto now = this->clock();
            const bool repeated = this->overlapped_at.has_value() &&
                                  now - *this->overlapped_at < REFUSAL_WINDOW;
            this->overlapped_at = now;
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " reopens its writer, since the Core holds a frame: "
                         << err;
            this->settle();
            const bool spooled = this->spool != nullptr;
            if (spooled)
                this->spool_sent(!repeated);
            else
                this->drop_unconfirmed(&Drops::unconfirmed);
            if (repeated || !spooled) {
                this->refused_err = err;
                this->refused_at = std::chrono::steady_clock::now();
            }
            if (!repeated) {
                if (spooled) this->spool_queue();
                return true;
            }
            if (this->back_off(err, spooled)) return true;
            this->stop_queue(spooled);
            return false;
        }
        // The Core refused a live frame, such as one older than the last one that this
        // writer sent, as after the clock of the host steps back. The frames sent since
        // the last commit and the queue go to the spool, so the replay drops the
        // refused frames, and the frames after them go on. Without a spool, the frames
        // sent since the last commit drop. A second refusal within REFUSAL_WINDOW stops
        // the forwarder, as the Core refuses what it sends. The client reports a
        // refusal at a later write, so the count of frames sent since the last refusal
        // cannot tell the cases apart.
        if (live && refused(err) && !this->expired()) {
            const bool spooled = this->spool != nullptr;
            const auto now = std::chrono::steady_clock::now();
            const bool repeated = this->refused_live_at.has_value() &&
                                  now - *this->refused_live_at < REFUSAL_WINDOW;
            this->refused_live_at = now;
            if (!repeated) {
                LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                             << " reopens its writer, since the Core refused a frame: "
                             << err;
                this->refused_err = err;
                this->refused_at = now;
                this->settle();
                if (spooled) {
                    this->spool_sent(false);
                    this->spool_queue();
                } else
                    this->drop_unconfirmed(&Drops::unconfirmed);
                return true;
            }
            // With no spool, a second refusal stops below as any other error does.
            if (spooled) {
                LOG(ERROR) << "[bypass.forwarder] " << this->config.subject.name
                           << " stopped: " << err;
                {
                    std::lock_guard lock(this->mu);
                    this->err = err;
                }
                this->spool_sent(true);
                this->stop_queue(true);
                this->settle();
                return false;
            }
        }
        const bool transient = err.matches(SPILL_UNREAD) || err.matches(SPILL_SHARED) ||
                               err.matches(SPILL_STORED) ||
                               err.matches(SPILL_BACKLOG) ||
                               synnax::errors::classify(err) ==
                                   synnax::errors::Kind::TRANSIENT;
        // A refusal for the subject keeps the queue for the Core.
        const bool spooled = transient && this->spool != nullptr;
        if (this->expired()) {
            // The close cancels a Core open or write at the drain deadline, which
            // says nothing about the Core, so the queue goes to the spool too.
            const bool kept = (transient || err.matches(x::errors::CANCELLED)) &&
                              this->spool != nullptr;
            if (live) {
                if (kept)
                    this->spool_sent(true);
                else
                    this->drop_unconfirmed(&Drops::stopped);
            }
            this->stop_queue(kept);
            this->settle();
            return false;
        }
        if (this->refusals.record(err)) this->failures = 0;
        const bool refused = err.matches(x::errors::SUBJECT_TAKEN) &&
                             this->refusals.within(this->subject_wait);
        if (refused || transient) {
            this->settle();
            if (live) this->keep_unconfirmed();
            if (this->back_off(err, spooled)) return true;
            this->stop_queue(spooled);
            return false;
        }
        LOG(ERROR) << "[bypass.forwarder] " << this->config.subject.name
                   << " stopped: " << err;
        {
            std::lock_guard lock(this->mu);
            this->err = err;
        }
        if (live) this->drop_unconfirmed(&Drops::failed);
        this->drop_queue(&Drops::failed);
        this->settle();
        return false;
    }

    /// @brief sends the frames of run to the live writer. When the spill thread stored
    /// a frame that lacks channels that the authority filter dropped, it commits the
    /// live writer, and gives the segments of run to the backlog writer, which sends
    /// whole groups. It also gives them the frames that the Core did not store, because
    /// its disk is full, and counts the ones that the spool refuses.
    /// @returns SPILL_BACKLOG then, so a new live writer opens after the frames of run.
    x::errors::Error replay_live(::driver::pipeline::Writer &writer, Spill &run) {
        this->end_spill(run);
        if (!run.keys.empty()) this->live_claimed = true;
        // The commit confirms the live frames before the replay, so a later Core
        // error does not spool them again.
        if (const auto c_err = writer.commit();
            c_err && !c_err.matches(x::errors::UNAUTHORIZED))
            return c_err;
        this->confirm();
        bool full = false;
        if (!run.dropped || run.keys.empty()) {
            const auto err = this->replay(writer, run);
            if (!err.matches(synnax::errors::DISK_FULL)) return err;
            full = true;
        }
        this->hold(run.keys, run.end);
        run.keys.clear();
        if (full) {
            this->spool_unstored(run);
            this->close_segment();
        }
        // With nothing for the backlog writer, the live writer keeps its control.
        return this->outage.empty() ? x::errors::NIL : SPILL_BACKLOG;
    }

    /// @brief applies the op of entry to writer, and keeps the authorities that a
    /// reopened writer needs.
    x::errors::Error apply(::driver::pipeline::Writer &writer, const Entry &entry) {
        const auto &op = entry.op;
        if (const auto *fr = std::get_if<x::telem::Frame>(&op)) {
            this->live_claimed = true;
            return writer.write(*fr);
        }
        if (const auto *run = std::get_if<std::shared_ptr<Spill>>(&op))
            return this->replay_live(writer, **run);
        const auto &auth = std::get<::driver::pipeline::Authorities>(op);
        if (entry.extra != nullptr && entry.extra->on_holders) {
            const auto [holders, err] = writer.confirm_authority(auth);
            if (err) return err;
            entry.extra->on_holders(holders);
        } else if (const auto err = writer.set_authority(auth))
            return err;
        auth.apply(this->config);
        return x::errors::NIL;
    }

    /// @brief sends batch to writer, and gives back the bytes of each op it sends.
    /// Commits writer as each live frame makes the frames sent since the last commit
    /// due for one. Reports the open once it sends the last of the stale authority
    /// changes.
    x::errors::Error send(::driver::pipeline::Writer &writer, size_t &stale) {
        while (!this->batch.empty() && !this->expired()) {
            const auto &op = this->batch.front().op;
            // A replay sends many frames as one op, and the frames that lack channels
            // go together through a writer of their own, so their time is not the
            // cost of one op. Both commit.
            const size_t lacking = lacking_run(this->batch);
            const bool replay = lacking > 0 ||
                                std::holds_alternative<std::shared_ptr<Spill>>(op);
            const auto start = this->clock();
            const auto err = lacking > 0 ? this->send_lacking(writer, lacking)
                                         : this->apply(writer, this->batch.front());
            if (err) return err;
            const auto end = this->clock();
            this->progressed.store(
                end.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            if (!replay) {
                const auto cost = this->op_cost.load(std::memory_order_relaxed);
                const auto took = (end - start).count();
                // A stalled op stays out of the average, so the stall bound does not
                // grow with each stall. A run of SLOW_RUN stalled ops is a slower Core,
                // and the last of them replaces the average.
                const bool slow = cost != 0 && took >= this->stall().count();
                this->slow_ops = slow ? this->slow_ops + 1 : 0;
                if (this->first_op)
                    this->first_op = false;
                else if (!slow)
                    this->op_cost.store(
                        cost == 0 ? took : cost + (took - cost) / COST_WEIGHT,
                        std::memory_order_relaxed
                    );
                else if (this->slow_ops >= SLOW_RUN)
                    this->op_cost.store(took, std::memory_order_relaxed);
            }
            if (stale > 0 &&
                std::holds_alternative<::driver::pipeline::Authorities>(op)) {
                stale--;
                if (stale == 0 && this->on_open) this->on_open();
            }
            for (size_t i = 0; i < std::max<size_t>(lacking, 1); i++) {
                auto &entry = this->batch.front();
                this->unqueue(entry);
                this->budget->release(entry.bytes);
                if (!replay) {
                    this->unconfirmed_bytes += entry.bytes;
                    this->budget->hold_sent(entry.bytes);
                    this->unconfirmed.push_back(std::move(entry));
                }
                this->batch.pop_front();
            }
            if (this->pacing.load(std::memory_order_relaxed) && !this->late()) {
                { std::lock_guard lock(this->mu); }
                this->paced.notify_all();
            }
            // A replay commits, so the Core took every op before it.
            if (replay) this->confirm();
            this->report();
            if (!replay) {
                if (const auto err = this->confirm_due(writer, !this->batch.empty()))
                    return err;
            }
        }
        return x::errors::NIL;
    }

    /// @returns the number of frames at the front of entries that lack the same
    /// channels that the authority filter dropped, up to MAX_UNCONFIRMED_FRAMES. The
    /// live writer opens on all channels, so it cannot send them.
    [[nodiscard]] static size_t lacking_run(const std::deque<Entry> &entries) {
        const auto *first = dropped_of(entries.front());
        if (first == nullptr) return 0;
        size_t n = 1;
        while (n < std::min(entries.size(), MAX_UNCONFIRMED_FRAMES)) {
            const auto *dropped = dropped_of(entries[n]);
            if (dropped == nullptr || *dropped != *first) break;
            n++;
        }
        return n;
    }

    /// @brief sends the first n frames of batch, which lacking_run() counts, after the
    /// frames that writer sent, as send_after_live does. Gives them to the backlog
    /// writer when the Core does not store them, because its disk is full, and counts
    /// the ones that the spool refuses.
    x::errors::Error send_lacking(::driver::pipeline::Writer &writer, const size_t n) {
        std::vector<x::telem::Frame> frames;
        frames.reserve(n);
        for (size_t i = 0; i < n; i++)
            frames.push_back(
                std::get<x::telem::Frame>(this->batch[i].op).shallow_copy()
            );
        const auto err = this->send_after_live(
            writer,
            *dropped_of(this->batch.front()),
            std::move(frames)
        );
        if (!err.matches(synnax::errors::DISK_FULL)) return err;
        Spill run;
        for (size_t i = 0; i < n; i++) {
            const auto &fr = std::get<x::telem::Frame>(this->batch[i].op);
            if (fr.empty()) continue;
            run.unstored.push_back(
                {.frame = fr.shallow_copy(), .dropped = *dropped_of(this->batch[i])}
            );
        }
        if (this->spool == nullptr) {
            this->count_unspooled(run.unstored.size());
            return x::errors::NIL;
        }
        // The live writer holds no time yet, so the backlog writer can send the frames
        // while it is open.
        this->spool_unstored(run);
        this->close_segment();
        this->close_backlog();
        this->take_outage();
        return x::errors::NIL;
    }

    /// @brief returns how long the Core takes no op, or a write waits, before the
    /// Core counts as stalled.
    [[nodiscard]] std::chrono::nanoseconds stall() const {
        const auto cost = this->op_cost.load(std::memory_order_relaxed);
        if (cost == 0) return std::max(FIRST_STALL, this->stall_floor);
        return std::max(
            this->stall_floor,
            std::chrono::nanoseconds(STALL_COSTS * cost)
        );
    }

    /// @brief returns true when the Core has taken no op for stall().
    [[nodiscard]] bool stalled() const {
        return this->clock().time_since_epoch().count() -
                   this->progressed.load(std::memory_order_relaxed) >=
               this->stall().count();
    }

    /// @brief returns true when the queue holds ops past its unpaced ops.
    [[nodiscard]] bool late() const {
        return this->queue_ops.load(std::memory_order_relaxed) >
               this->unpaced_ops.load(std::memory_order_relaxed);
    }

    /// @brief waits while the queue is late, as a write to a direct Core writer waits
    /// for the Core. It polls for SPIN before it sleeps. It does not wait once the Core
    /// takes no op for stall(), loses the writer, or interrupt() runs. After stall() in
    /// all, it stops waiting and stops pacing the queue, so no later write waits on it.
    void wait_for_pace() {
        if (!this->late() || this->stalled()) return;
        const auto began = this->clock();
        const auto spun = std::chrono::steady_clock::now();
        while (this->late() && std::chrono::steady_clock::now() - spun < SPIN)
            std::this_thread::yield();
        if (!this->late()) return;
        std::unique_lock lock(this->mu);
        this->pacing = true;
        x::defer::defer done([this] { this->pacing = false; });
        while (this->late() && this->reachable && !this->interrupted &&
               !this->closing && !this->err) {
            const auto now = this->clock();
            const auto stall = this->stall();
            if (now - began >= stall) {
                this->unpaced_ops = this->queue_ops.load();
                return;
            }
            const auto last = std::chrono::steady_clock::time_point(
                std::chrono::steady_clock::duration(
                    this->progressed.load(std::memory_order_relaxed)
                )
            );
            if (now - last >= stall) return;
            this->paced_at.store(
                now.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            this->paced.wait_for(lock, std::min(last, began) + stall - now);
        }
    }

    /// @returns a cleared frame that went to the Core, or an empty frame when none is
    /// left.
    x::telem::Frame reuse() {
        auto fr = this->take_spent();
        fr.clear();
        return fr;
    }

    /// @returns a frame that went to the Core, with its old series but no groups and no
    /// writer, or an empty frame when none is left.
    x::telem::Frame take_spent() {
        if (this->reusable.empty()) {
            if (!this->has_spent.load(std::memory_order_relaxed)) return {};
            {
                std::lock_guard lock(this->mu);
                for (auto &entry: this->spent)
                    this->reusable.push_back(
                        std::move(std::get<x::telem::Frame>(entry.op))
                    );
                this->spent.clear();
                this->spent_bytes = 0;
                this->has_spent.store(false, std::memory_order_relaxed);
            }
        }
        if (this->reusable.empty()) return {};
        auto fr = std::move(this->reusable.back());
        this->reusable.pop_back();
        // A frame with groups gives each emplaced series no group, so a frame filled
        // again by emplace would lose the time of its groups.
        fr.groups.reset();
        fr.writer = 0;
        return fr;
    }

    void run() {
        x::thread::set_name("fwd:" + this->config.subject.name);
        x::defer::defer settle([this] {
            this->end_segment();
            if (this->spool != nullptr) this->share_outage();
            this->settle();
            this->report_closed();
            {
                std::lock_guard lock(this->mu);
                this->done = true;
            }
            this->done_cv.notify_all();
        });
        while (true) {
            this->report();
            if (this->spool != nullptr) {
                this->claim();
                this->end_segment();
                this->take_outage();
            }
            auto canceler = std::exchange(this->open_canceler, nullptr);
            if (canceler == nullptr) canceler = std::make_shared<freighter::Canceler>();
            {
                std::lock_guard lock(this->mu);
                if (this->closing && this->expired()) canceler->cancel();
                this->opening = canceler;
            }
            // With no start, the writer claims no time until its first frame, so the
            // backlog of this and other tasks stays free.
            auto [writer, open_err] = this->server->open_writer(this->config, canceler);
            {
                std::lock_guard lock(this->mu);
                this->opening = nullptr;
                // Set here, since the claim below can outlast the drain deadline.
                if (!open_err) this->current = writer.get();
            }
            if (open_err) {
                {
                    std::lock_guard lock(this->mu);
                    if (this->reachable) this->set_reachable(false);
                }
                if (this->on_close) this->on_close();
                if (this->wait(open_err)) continue;
                return;
            }
            // A hold from before the open may have ended while the Core was away.
            this->end_hold();
            // The first open gets the channels of the claim.
            if (this->spool != nullptr && this->claim()) this->take_outage();
            {
                std::lock_guard lock(this->mu);
                this->retrying = false;
                this->set_reachable(true);
            }
            this->report();
            // The writer opens with the authorities sent so far, so it is current only
            // once it sends the changes queued before the open.
            size_t stale = this->queued_authorities();
            if (stale == 0 && this->on_open) this->on_open();
            this->first_op = true;
            this->live_claimed = false;
            this->slow_ops = 0;
            this->slow_commit = false;
            this->settle();
            this->failures = 0;
            this->refusals.record(x::errors::NIL);
            this->confirmed_at = std::chrono::steady_clock::now();
            std::thread watcher([this, w = writer.get()] {
                if (!w->wait()) return;
                {
                    std::lock_guard lock(this->mu);
                    this->lost = true;
                }
                this->cv.notify_one();
            });
            x::errors::Error op_err;
            // A slice holds back live frames for a round trip, and a commit can too, at
            // a bound. So the frames queued meanwhile go before the next slice. That
            // slice then runs even after another commit, so the backlog always moves.
            bool live_first = false;
            auto confirmed = this->confirmed_at;
            while (!op_err) {
                live_first = !live_first && this->confirmed_at != confirmed;
                confirmed = this->confirmed_at;
                if (!live_first) op_err = this->step_backlog();
                if (op_err) break;
                const auto until = this->take_deadline();
                if (this->take(until ? &*until : nullptr)) {
                    op_err = this->send(*writer, stale);
                    this->unsent();
                    continue;
                }
                // A pause after a send still commits the frames sent before it.
                op_err = this->confirm_due(*writer);
                if (op_err) break;
                // A stop sends the backlog until the drain deadline.
                if (this->ended() &&
                    (!this->backlog_due() || this->expired() || this->lost_writer()))
                    break;
            }
            this->close_backlog();
            bool lost = false;
            {
                std::lock_guard lock(this->mu);
                lost = this->lost;
                // The Core is still reachable through a reopen for a spill, so writes
                // in the meantime queue for the next live writer.
                if (!op_err.matches(SPILL_BACKLOG) || lost || this->expired())
                    this->set_reachable(false);
            }
            const auto close_err = writer->close();
            {
                std::lock_guard lock(this->mu);
                this->current = nullptr;
            }
            watcher.join();
            // The Core can confirm a commit just before the stream ends.
            this->settle_commit();
            if (this->on_close) this->on_close();
            {
                std::lock_guard lock(this->mu);
                this->lost = false;
            }
            op_err = this->search_held(op_err, false);
            // A spill error tells wait how to go on. The writer closes with the commit
            // error that caused it, so that close error must not replace it.
            const bool spill_err = op_err.matches(SPILL_STORED) ||
                                   op_err.matches(SPILL_UNREAD) ||
                                   op_err.matches(SPILL_SHARED) ||
                                   op_err.matches(SPILL_BACKLOG);
            auto err = close_err && !spill_err ? close_err : op_err;
            // The Core ends a writer's stream with an error unless the writer closes.
            if (!err && lost) err = synnax::framer::WRITER_CLOSED;
            if (!err) {
                this->confirm();
                this->stop_queue(this->spool != nullptr);
                return;
            }
            const bool go_on = this->wait(err, true);
            this->confirm();
            if (!go_on) return;
        }
    }

public:
    Forwarder(
        std::shared_ptr<::driver::pipeline::WriterFactory> server,
        synnax::framer::WriterConfig config,
        const ForwarderConfig &cfg = {},
        std::shared_ptr<freighter::Canceler> open_canceler = nullptr
    ):
        server(std::move(server)),
        config(std::move(config)),
        budget(cfg.budget),
        drop_report_interval(cfg.drop_report_interval.chrono()),
        drain_timeout(cfg.drain_timeout.chrono()),
        commit_interval(cfg.commit_interval.chrono()),
        commit_frames(cfg.commit_frames),
        backlog_slice(cfg.backlog_slice.chrono()),
        held_wait(cfg.held_wait.chrono()),
        warn(cfg.warn),
        lag_description(
            "More than " + format_size(this->budget->size() / 2) +
            " of frames from this Driver wait for the Core. " +
            (cfg.spool != nullptr
                 ? "Frames past the " + format_size(this->budget->size()) +
                       " queue that all tasks share go to the disk first."
                 : "Tasks wait when they fill the " +
                       format_size(this->budget->size()) +
                       " queue that all tasks share.")
        ),
        on_open(cfg.on_open),
        on_close(cfg.on_close),
        backoff(cfg.breaker),
        subject_wait(cfg.subject_wait),
        spool(cfg.spool),
        segment_header(cfg.segment_header),
        spill_size(cfg.spill_size),
        read_attempts(cfg.read_attempts),
        filter(cfg.filter),
        stall_floor(cfg.stall_floor.chrono()),
        paced_lag(cfg.paced_lag.chrono()),
        clock(cfg.clock),
        open_canceler(std::move(open_canceler)),
        read_stored(cfg.read_stored),
        read_times(cfg.read_times),
        order(cfg.spool != nullptr ? &cfg.spool->order() : nullptr),
        owner(this->order != nullptr ? this->order->owner() : spool::Order::DRAINER),
        max_frame_size(cfg.max_frame_size),
        origin(0, this->config.time_groups) {
        this->thread = std::thread([this] { this->run(); });
    }

    Forwarder(const Forwarder &) = delete;
    Forwarder &operator=(const Forwarder &) = delete;

    ~Forwarder() {
        static_cast<void>(this->close());
        // Ends the spills of writes after the close.
        this->drop_queue(&Drops::stopped);
    }

    /// @brief waits for the first open of the Core writer.
    /// @returns the error that stopped the forwarder before its first open, or NIL once
    /// a writer opens or the first open fails with a transient error. It never waits
    /// through retries.
    x::errors::Error opened() {
        std::unique_lock lock(this->mu);
        this->settled_cv.wait(lock, [this] { return this->settled; });
        return this->err;
    }

    /// @brief queues fr for the Core. When it keeps fr, it gives fr a frame that went
    /// to the Core, if it has one, with its old series. The caller must clear fr before
    /// it fills it again. The refill then needs no new vectors. When the budget is
    /// full, fr and the frames after it go to the spool until the forwarder thread
    /// reaches them. The spill thread writes them to disk, and the task waits only
    /// while spill_size bytes of them wait for the disk. Without a spool, it waits for
    /// space while a Core writer is open, and drops and counts fr while none is. While
    /// the spool refuses frames, it also waits while a Core writer is open. interrupt()
    /// ends either wait. A frame larger than the whole budget goes through when the
    /// queue of this forwarder is empty. A frame over max_frame_size goes as several
    /// frames, each with whole time groups. A single group over it still goes alone.
    /// @param routed tells which channels of fr the task held at the write, when the
    /// control state could tell. The spool then keeps those instead of filtering fr.
    /// @returns the Core error that stopped the forwarder, if any. fr then holds only
    /// what the forwarder did not take.
    x::errors::Error write(x::telem::Frame &fr, control::Routed routed = {}) {
        if (auto err = this->write_frame(fr, std::move(routed))) return err;
        if (fr.channels == nullptr) fr = this->take_spent();
        return x::errors::NIL;
    }

private:
    /// @brief queues fr as write(x::telem::Frame &) does, but leaves fr empty once it
    /// takes it.
    x::errors::Error write_frame(x::telem::Frame &fr, control::Routed routed = {}) {
        // The Core ignores the channels that a writer does not control. While it is
        // unreachable, the filter tells which those are, as the hand-offs of the
        // outage happen in this Driver.
        auto held = std::move(routed.kept);
        bool filtered = routed.checked;
        std::vector<std::uint32_t> dropped;
        if (!this->reachable.load(std::memory_order_relaxed)) {
            if (held) {
                auto kept = kept_of(fr, std::move(*held));
                fr = std::move(kept.frame);
                dropped = std::move(kept.dropped);
                held.reset();
                if (fr.empty()) {
                    std::lock_guard lock(this->mu);
                    return this->err;
                }
            }
            if (this->filter && !filtered) {
                auto kept = kept_of(fr, this->filter(fr));
                fr = std::move(kept.frame);
                dropped.insert(dropped.end(), kept.dropped.begin(), kept.dropped.end());
                filtered = true;
                if (fr.empty()) {
                    std::lock_guard lock(this->mu);
                    return this->err;
                }
            }
        }
        auto bytes = frame_bytes(fr);
        if (bytes <= this->max_frame_size)
            return this->enqueue(fr, bytes, filtered, held, dropped);
        const bool grouped = fr.groups != nullptr;
        if (!grouped) {
            const auto writer = fr.writer;
            this->origin.group(fr);
            fr.writer = writer;
        }
        // The caller can keep fr, on an error or when the queue is full. Groups left on
        // it would give each series that the caller emplaces next no group.
        x::defer::defer ungroup([&fr, grouped] {
            if (!grouped) fr.groups.reset();
        });
        while (bytes > this->max_frame_size) {
            const auto first = this->first_part(fr);
            if (first.empty()) break;
            const auto in = [&first](const std::uint32_t key) {
                return first.contains(key);
            };
            const auto out = [&first](const std::uint32_t key) {
                return !first.contains(key);
            };
            auto part = fr.keep(in);
            std::optional<x::telem::Frame> part_held;
            if (held) part_held = held->keep(in);
            auto part_dropped = dropped;
            if (auto err = this->enqueue(
                    part,
                    frame_bytes(part),
                    filtered,
                    part_held,
                    part_dropped
                ))
                return err;
            fr = std::move(fr).keep(out);
            if (held) held = std::move(*held).keep(out);
            bytes = frame_bytes(fr);
        }
        return this->enqueue(fr, bytes, filtered, held, dropped);
    }

    /// @brief finds the first time groups of fr that fit in max_frame_size together, or
    /// the first group alone when it does not fit. The Core stores each group under its
    /// own clock, so groups can go in separate frames. The series in no group stay
    /// together.
    /// @param fr holds the group of each of its series.
    /// @returns the channels of those groups, or none when they are all of fr.
    [[nodiscard]] std::unordered_set<std::uint32_t>
    first_part(const x::telem::Frame &fr) const {
        std::vector<std::uint32_t> order;
        std::unordered_map<std::uint32_t, size_t> sizes;
        for (size_t i = 0; i < fr.size(); i++) {
            const auto [size, added] = sizes.try_emplace(fr.groups->at(i), 0);
            if (added) order.push_back(size->first);
            size->second += SERIES_OVERHEAD + fr.series->at(i).byte_size();
        }
        if (fr.times != nullptr)
            for (const auto &t: *fr.times)
                if (const auto size = sizes.find(t.group); size != sizes.end())
                    size->second += SERIES_OVERHEAD + t.series.byte_size();
        std::unordered_set<std::uint32_t> groups;
        size_t bytes = FRAME_OVERHEAD;
        for (const auto group: order) {
            bytes += sizes.at(group);
            if (!groups.empty() && bytes > this->max_frame_size) break;
            groups.insert(group);
        }
        std::unordered_set<std::uint32_t> channels;
        if (groups.size() == order.size()) return channels;
        for (size_t i = 0; i < fr.size(); i++)
            if (groups.contains(fr.groups->at(i))) channels.insert(fr.channels->at(i));
        return channels;
    }

    /// @brief hands fr to the queue, or to a spill when the budget is full. filtered,
    /// held, and dropped are as queue_frame takes them.
    x::errors::Error enqueue(
        x::telem::Frame &fr,
        const size_t bytes,
        const bool filtered,
        std::optional<x::telem::Frame> &held,
        std::vector<std::uint32_t> &dropped
    ) {
        this->wait_for_pace();
        while (true) {
            std::shared_ptr<Spill> run;
            if (this->spilling.load(std::memory_order_relaxed)) {
                std::lock_guard lock(this->mu);
                if (this->err) return this->err;
                run = this->spill;
            }
            // A spill that the spool refused takes no more frames.
            if (run == nullptr || run->refused) {
                auto [started, err] = this->queue_frame(
                    fr,
                    bytes,
                    filtered,
                    held,
                    dropped
                );
                if (err || started == nullptr) return err;
                run = std::move(started);
            }
            if (this->spill_to(*run, fr, bytes, filtered, held, dropped))
                return x::errors::NIL;
        }
    }

    /// @brief the queue entry of fr. filtered, held, and dropped are as queue_frame
    /// takes them.
    static Entry frame_entry(
        x::telem::Frame &fr,
        const size_t bytes,
        const bool filtered,
        std::optional<x::telem::Frame> &held,
        std::vector<std::uint32_t> &dropped
    ) {
        Entry entry{.op = std::move(fr), .bytes = bytes};
        if (!filtered) return entry;
        if (!held) {
            entry.held = Held::ALL;
            if (!dropped.empty())
                entry.extra = std::make_unique<Extra>(
                    Extra{.dropped = std::move(dropped)}
                );
        } else if (held->empty())
            entry.held = Held::NONE;
        else {
            entry.held = Held::SOME;
            entry.extra = std::make_unique<Extra>(Extra{.held = std::move(*held)});
        }
        return entry;
    }

    /// @brief queues fr, or starts a spill when the budget is full.
    /// @returns the new spill, which fr goes to, and the Core error that stopped the
    /// forwarder, if any.
    std::pair<std::shared_ptr<Spill>, x::errors::Error> queue_frame(
        x::telem::Frame &fr,
        const size_t bytes,
        const bool filtered,
        std::optional<x::telem::Frame> &held,
        std::vector<std::uint32_t> &dropped
    ) {
        const auto fits = [&] {
            // With a spool, a frame that finds the queue of this forwarder empty goes
            // through, so other forwarders that fill the budget start no spill here.
            if ((bytes > this->budget->size() || this->spool != nullptr) &&
                this->queue_bytes.load(std::memory_order_relaxed) == 0)
                return this->budget->reserve(bytes, true);
            if (this->reachable) return this->budget->reserve_live(bytes);
            return this->budget->reserve(bytes);
        };
        bool reserved = fits();
        if (!reserved) this->waited = true;
        if (!reserved && (this->spool == nullptr || this->spill_refused) &&
            this->reachable) {
            const auto need = bytes > this->budget->size() ? 0 : bytes;
            this->budget->wait(need, [&] {
                reserved = fits();
                return reserved || !this->reachable || this->interrupted;
            });
            if (!reserved && this->interrupted && this->reachable)
                reserved = this->budget->reserve(bytes, true);
        }
        bool wake = false;
        size_t logged_drops = 0;
        std::shared_ptr<Spill> run;
        {
            std::lock_guard lock(this->mu);
            if (this->err) {
                if (reserved) this->budget->release(bytes);
                return {nullptr, this->err};
            }
            if (reserved)
                wake = this->push_locked(
                    frame_entry(fr, bytes, filtered, held, dropped)
                );
            else if (
                this->spool != nullptr && (!this->spool_refused || this->reachable)
            ) {
                this->spill = std::make_shared<Spill>();
                this->spilling.store(true, std::memory_order_relaxed);
                run = this->spill;
                // Started before the forwarder thread can reach the spill to end it.
                run->thread = std::thread([this, r = run.get()] {
                    this->store_spill(*r);
                });
                this->filtering.push_back(run);
                this->budget->reserve(SPILL_OVERHEAD, true);
                wake = this->push_locked({.op = this->spill, .bytes = SPILL_OVERHEAD});
            } else {
                this->drops.full++;
                this->dropped_total = this->drops.total();
                if (++this->cap_drops % 1000 == 1) logged_drops = this->cap_drops;
            }
        }
        if (wake) this->cv.notify_one();
        if (logged_drops > 0)
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " dropped " << logged_drops
                         << " frames: the Driver's queue for the Core is full";
        return {run, x::errors::NIL};
    }

public:
    /// @brief ends a write that waits for space, and keeps later writes from waiting.
    /// Safe to call from any thread.
    void interrupt() {
        this->interrupted = true;
        this->budget->wake();
        { std::lock_guard lock(this->mu); }
        this->paced.notify_all();
        std::shared_ptr<Spill> run;
        {
            std::lock_guard lock(this->mu);
            run = this->spill;
        }
        if (run == nullptr) return;
        { std::lock_guard lock(run->mu); }
        run->cv.notify_all();
    }

    /// @brief queues a copy of fr for the Core, as write(x::telem::Frame &) does. The
    /// copy shares the series buffers of fr.
    x::errors::Error write(const x::telem::Frame &fr, control::Routed routed = {}) {
        auto copy = this->reuse();
        if (copy.channels == nullptr || copy.series == nullptr ||
            fr.channels == nullptr || fr.series == nullptr)
            copy = fr.shallow_copy();
        else {
            *copy.channels = *fr.channels;
            for (const auto &s: *fr.series)
                copy.series->push_back(s.shallow_copy());
            copy.writer = fr.writer;
            if (fr.groups != nullptr)
                copy.groups = std::make_unique<std::vector<std::uint32_t>>(*fr.groups);
            if (fr.times != nullptr) {
                if (copy.times == nullptr)
                    copy.times = std::make_unique<std::vector<x::telem::GroupTime>>();
                for (const auto &t: *fr.times)
                    copy.times->push_back(
                        {.group = t.group, .series = t.series.shallow_copy()}
                    );
            }
        }
        return this->write_frame(copy, std::move(routed));
    }

    /// @brief queues fr for the Core, as write(x::telem::Frame &) does.
    x::errors::Error write(x::telem::Frame &&fr, control::Routed routed = {}) {
        auto owned = std::move(fr);
        return this->write_frame(owned, std::move(routed));
    }

    /// @brief queues authorities for the Core, in order with the frames. It never drops
    /// them, but they count toward the budget.
    /// @param before keeps the channels that the forwarder may write before the
    /// change, for the frames queued before it. Null uses ForwarderConfig::filter.
    /// @param on_holders if set, the forwarder waits until the Core applied the change,
    /// and passes it the holders. An outage or a stop before that skips the call.
    /// @returns the Core error that stopped the forwarder, if any.
    x::errors::Error set_authority(
        const ::driver::pipeline::Authorities &authorities,
        Filter before = nullptr,
        OnHolders on_holders = nullptr
    ) {
        Entry entry{
            .op = authorities,
            .bytes = authorities_bytes(authorities),
            .extra = before || on_holders ? std::make_unique<Extra>(Extra{
                                                .before = std::move(before),
                                                .on_holders = std::move(on_holders),
                                            })
                                          : nullptr,
        };
        bool wake = false;
        Filter kept = entry.before() != nullptr ? *entry.before() : nullptr;
        std::vector<std::shared_ptr<Spill>> runs;
        {
            std::lock_guard lock(this->mu);
            if (this->err) return this->err;
            this->budget->reserve(entry.bytes, true);
            this->spill = nullptr;
            this->spilling.store(false, std::memory_order_relaxed);
            if (kept) runs = this->filtering;
            wake = this->push_locked(std::move(entry));
        }
        if (wake) this->cv.notify_one();
        // The caller changes the authority after this returns. Every frame of a spill
        // that still filters came before the first change after it.
        for (const auto &run: runs) {
            std::lock_guard lock(run->filter_mu);
            if (!run->before) run->before = kept;
        }
        return x::errors::NIL;
    }

    /// @brief ends the current backoff from a transient Core error, or the next one, so
    /// the forwarder opens the Core writer again at once. Does nothing while a Core
    /// writer is open.
    /// @returns false when the forwarder stopped, so it will not open again.
    bool retry() {
        {
            std::lock_guard lock(this->mu);
            if (this->err || this->done) return false;
            if (this->current != nullptr) return true;
            this->retrying = true;
        }
        this->cv.notify_one();
        return true;
    }

    /// @brief sends what the queue holds while the Core is reachable, for at most
    /// ForwarderConfig::drain_timeout, then closes the Core writer. Spools what is
    /// left, and all of the queue while it backs off from a transient error. Without a
    /// spool, or when the spool refuses them, it drops and counts those frames.
    /// @returns the Core error that stopped the forwarder, if any.
    x::errors::Error close() {
        {
            std::unique_lock lock(this->mu);
            if (!this->closing) {
                this->closing = true;
                const auto deadline = std::chrono::steady_clock::now() +
                                      this->drain_timeout;
                this->close_deadline.store(
                    std::chrono::duration_cast<std::chrono::nanoseconds>(
                        deadline.time_since_epoch()
                    )
                        .count(),
                    std::memory_order_relaxed
                );
            }
            this->cv.notify_one();
            if (!this->done_cv.wait_until(lock, this->deadline(), [this] {
                    return this->done;
                })) {
                if (this->current != nullptr) this->current->cancel();
                if (this->opening != nullptr) this->opening->cancel();
                if (this->backlog_canceler != nullptr) this->backlog_canceler->cancel();
            }
        }
        if (this->thread.joinable()) this->thread.join();
        std::lock_guard lock(this->mu);
        return this->err;
    }

    /// @brief the frames dropped.
    [[nodiscard]] Drops dropped() {
        std::lock_guard lock(this->mu);
        return this->drops;
    }
};
}
