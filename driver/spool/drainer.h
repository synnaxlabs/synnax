// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <thread>
#include <unordered_map>
#include <vector>

#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/spool/spool.h"

namespace synnax {
class Synnax;
}

namespace driver::spool {
/// @brief the default encoded frame bytes between two commits of a drain.
constexpr std::uint64_t DEFAULT_COMMIT_BYTES = 4ULL * 1000 * 1000;

/// @brief counts the frames, segments, and samples of deleted channels that a Drainer
/// did not deliver.
struct Losses {
    /// @brief frames with a sample that the Core neither stores nor takes, most often
    /// because it stores other data at their times, and frames with no timestamp.
    std::uint64_t frames = 0;
    /// @brief segments of another cluster, which the drainer deleted.
    std::uint64_t segments = 0;
    /// @brief samples of channels that the Core deleted, which the drainer dropped
    /// while it sent the other channels of their frames. A frame that counts in frames
    /// counts only there.
    std::uint64_t deleted_samples = 0;
    /// @brief samples of channels whose index the writer did not control during the
    /// outage, which the drainer dropped so that it never writes a channel without its
    /// index. A frame that counts in frames counts only there.
    std::uint64_t uncontrolled_samples = 0;

    bool operator==(const Losses &) const = default;
};

/// @brief the configuration of a Drainer.
struct DrainerConfig {
    /// @brief the spool to drain.
    std::shared_ptr<Spool> spool;
    /// @brief the client that writes the frames to the Core.
    std::shared_ptr<synnax::Synnax> client;
    /// @brief the cluster of the Core. The drainer deletes segments of other clusters,
    /// sets aside segments with no cluster, and sends nothing to a Core of another
    /// cluster.
    x::uuid::UUID cluster;
    /// @brief the encoded frame bytes that the drainer writes to the Core before it
    /// commits them and moves the read offset of the segment.
    std::uint64_t commit_bytes = DEFAULT_COMMIT_BYTES;
    /// @brief the time between two checks of the spool for closed segments.
    x::telem::TimeSpan poll_interval = x::telem::SECOND;
    /// @brief the backoff after the Core fails to take a segment. The drainer retries
    /// with no limit, so only the intervals apply.
    x::breaker::Config retry{
        .name = "spool.drainer",
        .base_interval = x::telem::SECOND,
        .scale = 1.1f,
        .max_interval = x::telem::MINUTE,
    };
    /// @brief called on the drain thread with each segment whose next frame the
    /// drainer reads to order the segments, while it has the segment open.
    std::function<void(std::uint64_t)> on_peek = [](std::uint64_t) {};
    /// @brief called on the drain thread with what the drainer lost since it started
    /// and the segments the spool set aside, each time either grows or the spool cuts
    /// more bytes from a damaged segment.
    std::function<void(const Losses &, const std::vector<BadSegment> &)> on_loss =
        [](const Losses &, const std::vector<BadSegment> &) {};
};

/// @brief reads the times of the samples that the Core stores on a channel within
/// bounds. The samples of an index channel are times.
/// @param client the client that reads the samples.
/// @param channel the key of the channel.
/// @param bounds the time range to read.
/// @param canceler ends the read from another thread with x::errors::CANCELLED.
/// @returns the times in order, and the error of the read.
std::pair<std::vector<x::telem::Timestamp>, x::errors::Error> read_samples(
    const synnax::framer::Client &client,
    std::uint32_t channel,
    x::telem::TimeRange bounds,
    const std::shared_ptr<freighter::Canceler> &canceler = nullptr
);

/// @brief sends the closed segments of a spool to the Core on its own thread, oldest
/// first, whenever the Core is reachable. When the channels that the authority filter
/// dropped from a frame change, it closes its writer and opens one on the channels
/// that the filter kept, so the Core gets whole groups. It drops and counts the
/// samples of a channel whose index the filter dropped. When segments share a channel,
/// it sends their frames in time order, and switches between their writers where their
/// times cross. It also stops before the frames that are later than the earliest mark
/// of a forwarder on the channels of a segment, until that forwarder sends. It writes
/// each segment through a PersistOnly writer that starts at the first timestamp of the
/// segment, with auto commit off, and moves the read offset of the segment only after
/// a commit succeeds. It removes each segment once the Core has all of it.
///
/// It retries a transient or interrupted Core error, and a refusal for control that an
/// old live writer holds, with no limit. When the Core refuses a commit because it
/// stores data at those times, it skips, with no loss, the frames that the Core stores,
/// as for frames that a live writer sent before an outage. Of a frame that the Core
/// stores in part, it sends the samples that the Core lacks, one writer for each index
/// or channel with no index. It sends each set of consecutive other frames through one
/// writer. When the Core refuses the commit of such a set, or a commit for another
/// reason, it sends those frames one at a time, and drops and counts the ones with
/// samples that the Core refuses. When the Core deleted some channels of a
/// segment, it sends the other channels, and drops and counts the samples of the
/// deleted ones. It deletes and counts a segment of another cluster, and sets aside a
/// segment that fails its checks.
class Drainer {
    DrainerConfig cfg;
    const std::shared_ptr<freighter::Canceler>
        canceler = std::make_shared<freighter::Canceler>();
    std::mutex mu;
    std::condition_variable cv;
    bool stopped = false;
    Losses losses;
    /// @brief the samples that a drain removed from frames, by cause.
    struct Removed {
        std::uint64_t deleted = 0;
        std::uint64_t uncontrolled = 0;
        Removed &operator+=(const Removed &other);
    };
    std::thread thread;
    /// @brief the index of each channel that find_indexes looked up, by key. A
    /// channel never changes its index. Only the drain thread uses it.
    mutable std::unordered_map<std::uint32_t, std::uint32_t> index_of;

    void run();
    /// @brief waits for span or a stop. Returns false on a stop.
    bool wait(x::telem::TimeSpan span);
    /// @brief the channels of a segment, which tell the segments and forwarders that
    /// it waits for, and the time of its next frame to send.
    struct Head {
        std::vector<std::uint32_t> channels;
        std::optional<x::telem::Timestamp> next;
    };

    /// @returns the head of each segment of keys that the drainer can read now.
    [[nodiscard]] std::map<std::uint64_t, Head>
    heads(const std::vector<std::uint64_t> &keys) const;
    /// @brief sends the segment, and removes or sets it aside when done. Stops before
    /// the first frame later than bound, and sets paused to its time.
    x::errors::Error drain(
        std::uint64_t key,
        std::optional<x::telem::Timestamp> bound,
        std::optional<x::telem::Timestamp> &paused
    );
    /// @returns an error when the Core that the client reaches is not the cluster of
    /// the drainer.
    [[nodiscard]] x::errors::Error check_cluster() const;
    /// @brief writes frames through writer and commits them, and opens writer at the
    /// first timestamp of the frames when it is not open. Drops and counts the frames
    /// it cannot deliver, and sends no empty frame. ends holds the read offset of
    /// reader after each frame, and stripped the samples of uncontrolled channels that
    /// the drain removed from each frame. Adds to pruned the samples removed from the
    /// frames that the Core committed and whose read offset the caller still has to
    /// commit.
    x::errors::Error flush(
        Header &header,
        std::optional<synnax::framer::Writer> &writer,
        std::vector<x::telem::Frame> &frames,
        const std::vector<std::uint64_t> &ends,
        const std::vector<std::uint64_t> &stripped,
        Reader &reader,
        Removed &pruned
    );
    /// @brief sends each frame of frames from from to to through its own writer, and
    /// after an overlap only the samples that the Core lacks. Drops and counts the
    /// frames with samples that the Core refuses, and commits the read offset after
    /// each frame. removed holds the samples that the drain already removed from each
    /// frame.
    x::errors::Error flush_each(
        Header &header,
        std::vector<x::telem::Frame> &frames,
        const std::vector<std::uint64_t> &ends,
        Reader &reader,
        std::vector<Removed> &removed,
        std::size_t from,
        std::size_t to
    );
    /// @brief sends the samples of frames from from to to that the Core lacks. Adds the
    /// samples of deleted channels that it removes to removed.
    /// @returns the positions of the frames that lost a sample, or an error when the
    /// frames must go again later.
    std::pair<std::set<std::size_t>, x::errors::Error> flush_missing(
        const Header &header,
        const Reader &reader,
        std::vector<x::telem::Frame> &frames,
        std::vector<Removed> &removed,
        std::size_t from,
        std::size_t to,
        const HeldTimes &held
    ) const;
    /// @brief sends frames after the Core refused them for err. After an overlap, it
    /// skips the samples that the Core stores, and sends each set of consecutive frames
    /// that the Core holds no part of through one writer. Else, it sends the frames one
    /// at a time.
    x::errors::Error flush_refused(
        Header &header,
        std::vector<x::telem::Frame> &frames,
        const std::vector<std::uint64_t> &ends,
        Reader &reader,
        std::vector<Removed> &removed,
        const x::errors::Error &err
    );
    /// @brief writes the frames of frames from from to to through writer, and commits
    /// them. Adds the samples of deleted channels that it removes to removed.
    x::errors::Error write_frames(
        synnax::framer::Writer &writer,
        const Header &header,
        const Reader &reader,
        std::vector<x::telem::Frame> &frames,
        std::vector<Removed> &removed,
        std::size_t from,
        std::size_t to
    ) const;
    /// @returns the times of each frame of frames from from to to, as frame_times gives
    /// them, without the channels that prune removed from header.
    [[nodiscard]] static std::vector<std::vector<ChannelTime>> times_of(
        const Header &header,
        const Reader &reader,
        const std::vector<x::telem::Frame> &frames,
        std::size_t from,
        std::size_t to
    );
    /// @returns what the Core stores at times, from times_of.
    [[nodiscard]] std::pair<HeldTimes, x::errors::Error> held_times(
        const Header &header,
        const std::vector<std::vector<ChannelTime>> &times
    ) const;
    /// @brief opens a writer for the channels of header at start. When the Core has
    /// deleted some of the channels, it removes them from header and opens a writer for
    /// the rest.
    [[nodiscard]] std::pair<synnax::framer::Writer, x::errors::Error>
    open(Header &header, x::telem::Timestamp start) const;
    [[nodiscard]] std::pair<synnax::framer::Writer, x::errors::Error>
    open_writer(const Header &header, x::telem::Timestamp start) const;
    /// @brief removes from header each channel that the Core does not have, and each
    /// channel whose index the Core does not have.
    /// @returns true if it removed a channel.
    bool prune(Header &header) const;
    /// @brief looks up the index of each channel of header that index_of does not hold.
    [[nodiscard]] x::errors::Error find_indexes(const Header &header) const;
    /// @returns the index channels of each time group of header, as
    /// spool::group_indexes gives them, or none when header has no time groups.
    [[nodiscard]] std::pair<std::vector<std::vector<std::uint32_t>>, x::errors::Error>
    group_indexes(const Header &header) const;
    /// @brief writes fr, whose times name the time groups of reader by position, to a
    /// writer that opened on header. The time of each group with an index goes under
    /// its indexes, as open_writer opened the writer.
    /// @param map the position in header of each time group of reader, from group_map.
    [[nodiscard]] x::errors::Error write_placed(
        synnax::framer::Writer &writer,
        const Header &header,
        const Reader &reader,
        const std::vector<std::uint32_t> &map,
        const x::telem::Frame &fr
    ) const;
    void count(std::uint64_t Losses::*cause, std::uint64_t n);
    void count(const Removed &removed);

public:
    /// @brief starts the drain thread.
    explicit Drainer(DrainerConfig cfg);

    Drainer(const Drainer &) = delete;
    Drainer &operator=(const Drainer &) = delete;

    /// @brief stops the drain thread, and cancels a call to the Core that it waits on.
    /// The read offsets keep what the Core committed.
    ~Drainer();

    /// @returns what the drainer did not deliver since it started.
    [[nodiscard]] Losses lost();
};
}
