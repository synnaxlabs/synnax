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
#include <cstdint>
#include <filesystem>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "x/cpp/control/control.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/file.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/journal/journal.h"
#include "driver/spool/order.h"

namespace driver::spool {
/// @brief the default byte cap of a spool.
constexpr std::uint64_t DEFAULT_CAP = 10ULL * 1000 * 1000 * 1000;
/// @brief the default number of bytes a spool leaves free on its disk.
constexpr std::uint64_t DEFAULT_MIN_FREE = 1000ULL * 1000 * 1000;
/// @brief the default number of written bytes that starts a sync of a segment.
constexpr std::uint64_t DEFAULT_SYNC_BYTES = 64ULL * 1000 * 1000;
/// @brief the default largest byte size of one segment, below the 4 GiB file limit of
/// FAT32.
constexpr std::uint64_t DEFAULT_SEGMENT_BYTES = 1ULL << 30;
/// @brief the default number of reserved bytes between two checks of the free space.
constexpr std::uint64_t DEFAULT_SPACE_CHECK_BYTES = 64ULL * 1000 * 1000;
/// @brief the magic at the start of each segment file.
constexpr journal::Magic SEGMENT_MAGIC = {'S', 'Y', 'S', 'P', 'L', 'S', 'E', 'G'};
/// @brief the magic at the start of each read offset file.
constexpr journal::Magic OFFSET_MAGIC = {'S', 'Y', 'S', 'P', 'L', 'O', 'F', 'F'};

inline const x::errors::Error BASE_ERROR = x::errors::Error("spool", "");
/// @brief the spool has no room for a frame.
inline const x::errors::Error FULL = BASE_ERROR.sub("full");
/// @brief a record passes its checksum but is not a valid header or frame.
inline const x::errors::Error CORRUPT = BASE_ERROR.sub("corrupt");
/// @brief a frame is larger than the max_payload or the cap of the spool, so the spool
/// can never store it.
inline const x::errors::Error TOO_LARGE = BASE_ERROR.sub("too_large");
/// @brief the spool has no closed segment with the key, as after a remove.
inline const x::errors::Error NOT_FOUND = BASE_ERROR.sub("not_found");
/// @brief a running task holds the segment.
inline const x::errors::Error HELD = BASE_ERROR.sub("held");
/// @brief a frame has a channel that is not in the header of its segment, or a data
/// type that differs from the header.
inline const x::errors::Error MISMATCH = BASE_ERROR.sub("mismatch");
/// @brief a setting of the config is out of its range.
inline const x::errors::Error INVALID_CONFIG = BASE_ERROR.sub("invalid_config");

/// @returns true when err shows that a segment fails its checks, not that the disk
/// failed. Set such a segment aside with Spool::set_aside.
bool is_bad(const x::errors::Error &err);

/// @returns the number of bytes free to this process on the disk of dir.
std::pair<std::uint64_t, x::errors::Error>
disk_available(const std::filesystem::path &dir);

/// @brief the configuration of a spool.
struct Config {
    /// @brief the directory that holds only the files of the spool.
    std::filesystem::path dir;
    /// @brief the maximum number of bytes the segment files can hold.
    std::uint64_t cap = DEFAULT_CAP;
    /// @brief the number of bytes the spool leaves free on the disk of dir. The spool
    /// is full when a frame would leave less, also below the cap.
    std::uint64_t min_free = DEFAULT_MIN_FREE;
    /// @brief returns the number of bytes free for the spool on the disk of dir.
    std::function<
        std::pair<std::uint64_t, x::errors::Error>(const std::filesystem::path &dir)>
        available = disk_available;
    /// @brief the largest byte size of one segment. A writer starts a new segment when
    /// a frame would make its segment larger, so the spool frees space as segments
    /// drain. A segment with one frame can be larger.
    std::uint64_t segment_bytes = DEFAULT_SEGMENT_BYTES;
    /// @brief the reserved bytes between two checks of the free disk space.
    std::uint64_t space_check_bytes = DEFAULT_SPACE_CHECK_BYTES;
    /// @brief the maximum time between a write and the sync that follows it.
    x::telem::TimeSpan sync_interval = x::telem::SECOND;
    /// @brief the written bytes that start a sync of a segment.
    std::uint64_t sync_bytes = DEFAULT_SYNC_BYTES;
    /// @brief the largest encoded frame, at most journal::MAX_PAYLOAD. A crash can
    /// damage the last sync_bytes plus one frame of this size of a segment, so a lower
    /// value lets a reader find more damage.
    std::uint32_t max_payload = journal::MAX_PAYLOAD;
    /// @brief called with each file that the spool creates, before the spool uses it.
    x::fs::OnCreate on_create = x::fs::no_create_hook;
    /// @brief writes the files of the spool and its directory to the disk.
    x::fs::Disk disk;
    /// @brief gets the result of each sync of a segment and returns the result the
    /// spool uses. Writers call it from their own threads, so it must be safe for
    /// concurrent use.
    std::function<x::errors::Error(const x::errors::Error &)> on_sync =
        [](const x::errors::Error &err) { return err; };
};

/// @brief what a segment holds frames for: one writer of one cluster.
struct Header {
    /// @brief the key of the cluster the frames go to.
    x::uuid::UUID cluster;
    /// @brief the channel keys of the writer.
    std::vector<std::uint32_t> channels;
    /// @brief the index channel of each channel, in the order of channels.
    std::vector<std::uint32_t> indexes;
    /// @brief the data type of each channel, in the order of channels.
    std::vector<x::telem::DataType> data_types;
    /// @brief the control subject of the writer.
    x::control::Subject subject;
    /// @brief the key of the task that writes the frames.
    x::uuid::UUID task;
    /// @brief the key of the rack of the task.
    std::uint32_t rack = 0;
    /// @brief the time the writer opened.
    x::telem::Timestamp created;
    /// @brief the version of the Driver that writes the frames.
    std::string version;
    /// @brief the channels of each time group of the writer. A frame names a group by
    /// its position. Empty when the frames take their time from index channels.
    std::vector<std::vector<std::uint32_t>> time_groups;
};

/// @returns the earliest sample of a time series or an index channel in fr, or the
/// earliest time range start of its series when it holds neither, or std::nullopt
/// when it has none.
std::optional<x::telem::Timestamp>
first_timestamp(const Header &header, const x::telem::Frame &fr);

/// @returns one past the latest sample of a time series or an index channel in fr, or
/// the latest time range end of its series when it holds neither, or std::nullopt
/// when it has none.
std::optional<x::telem::Timestamp>
end_timestamp(const Header &header, const x::telem::Frame &fr);

/// @returns header without each channel that gone holds and each channel whose index
/// gone holds. Removes those channels from the time groups, and the groups that lose
/// every channel.
Header subset(const Header &header, const std::function<bool(std::uint32_t)> &gone);

/// @returns the channels of header that a writer opens on while the authority filter
/// drops dropped: each channel that is not dropped and whose index is not dropped.
/// @param dropped sorted, as from Reader::dropped after a sort.
Header present(const Header &header, const std::vector<std::uint32_t> &dropped);

/// @returns the position in to of each time group of from, by position in from, or
/// x::telem::NO_GROUP for a group with no channel in to. to is from or a subset of it.
std::vector<std::uint32_t> group_map(const Header &from, const Header &to);

/// @returns a shallow copy of fr with the position of each time and channel group
/// moved by map, as from group_map. Leaves out each time whose group map takes to
/// x::telem::NO_GROUP.
x::telem::Frame remap(const x::telem::Frame &fr, const std::vector<std::uint32_t> &map);

/// @brief the index channels of the time groups of a writer. A writer that drains or
/// replays time groups keeps each group's index among its keys, as the clock of the
/// group, so the Core checks the write by the range of the index.
/// @param index_of returns the index of a channel, the channel itself for an index, or
/// 0 when the channel has no index or is unknown.
/// @returns the distinct indexes of the channels of each group of time_groups, with no
/// index for a group whose channels have none.
std::vector<std::vector<std::uint32_t>> group_indexes(
    const std::vector<std::vector<std::uint32_t>> &time_groups,
    const std::function<std::uint32_t(std::uint32_t)> &index_of
);

/// @brief an index that a writer adds to its keys, and the first time group that it
/// times.
struct GroupIndex {
    std::uint32_t group;
    std::uint32_t index;
};

/// @returns each index of indexes, from group_indexes, that channels does not hold,
/// once, with the first group that it times.
std::vector<GroupIndex> missing_indexes(
    const std::vector<std::uint32_t> &channels,
    const std::vector<std::vector<std::uint32_t>> &indexes
);

/// @returns a shallow copy of fr with the time of each group that has an index in
/// indexes, from group_indexes, as the series of each of those indexes. An index that
/// fr already holds keeps its series. A group with no index keeps its time.
x::telem::Frame place_times(
    const x::telem::Frame &fr,
    const std::vector<std::vector<std::uint32_t>> &indexes
);

/// @brief the first and last times of a channel in a frame.
struct ChannelTime {
    std::uint32_t channel = 0;
    x::telem::Timestamp first;
    x::telem::Timestamp last;
};

/// @returns the times that show whether the Core holds fr: those of each index channel,
/// and for each channel of a time group those of the group.
/// @param header the header whose time groups fr names by position, so the header of
/// its reader, before a remap.
std::vector<ChannelTime> frame_times(const Header &header, const x::telem::Frame &fr);

/// @brief how much of a frame the Core holds.
enum class HeldPart { NONE, SOME, ALL };

/// @brief samples that the Core lacks on channels that share one clock: an index, or a
/// channel with no index. The Core stores no other sample of the clock between them, so
/// it takes or refuses them together.
struct MissingRun {
    /// @brief the samples of the run in one frame.
    struct Part {
        /// @brief the position of the frame.
        std::size_t frame = 0;
        x::telem::Timestamp start;
        x::telem::Frame samples;
    };
    std::uint32_t clock = 0;
    /// @brief the channels of each part, sorted.
    std::vector<std::uint32_t> channels;
    std::vector<Part> parts;

    /// @returns true when a writer of the run opens on channel.
    [[nodiscard]] bool writes(std::uint32_t channel) const;
};

/// @brief the times that the Core stores on the clocks of a set of frames.
class HeldTimes {
    std::function<std::uint32_t(std::uint32_t)> index_of;
    std::map<std::uint32_t, std::vector<x::telem::Timestamp>> stored;

    [[nodiscard]] std::uint32_t clock_of(std::uint32_t channel) const;

public:
    /// @param frames the times of each frame, from frame_times.
    /// @param index_of returns the index of a channel, the channel itself for an index,
    /// or 0 when the channel has no index or is unknown.
    /// @param read reads the times that the Core stores on a channel within bounds, in
    /// order. Called at most once for each clock.
    /// @returns the stored times over the span of frames, or the first error of read.
    static std::pair<HeldTimes, x::errors::Error> read(
        const std::vector<std::vector<ChannelTime>> &frames,
        std::function<std::uint32_t(std::uint32_t)> index_of,
        const std::function<std::pair<
            std::vector<x::telem::Timestamp>,
            x::errors::Error>(std::uint32_t channel, x::telem::TimeRange bounds)> &read
    );

    /// @returns ALL when the Core stores the first and last times of the frame on each
    /// of its clocks, SOME when it stores another part of the frame or other samples
    /// among its times, and NONE for a frame with no time.
    /// @param times the times of one of the frames of read.
    [[nodiscard]] HeldPart part(const std::vector<ChannelTime> &times) const;

    /// @returns the samples of frames from from to to that the Core lacks. The runs of
    /// one clock are in time order. Leaves out each channel with no time.
    /// @param header the header whose time groups the frames name by position.
    [[nodiscard]] std::vector<MissingRun> missing(
        const Header &header,
        const std::vector<x::telem::Frame> &frames,
        std::size_t from,
        std::size_t to
    ) const;
};

/// @brief writes each run, and the parts of a refused run one at a time.
/// @param write writes and commits parts of a run through one writer. Returns false
/// when the Core refuses them for good, and an error when they must go again later.
/// @returns the positions of the frames that lost a sample, or the first error of
/// write.
std::pair<std::set<std::size_t>, x::errors::Error> write_missing(
    std::vector<MissingRun> runs,
    const std::function<std::pair<bool, x::errors::Error>(
        const MissingRun &run,
        std::span<MissingRun::Part> parts
    )> &write
);

/// @returns the channels of header that the authority filter kept while it dropped
/// their index.
/// @param dropped sorted, as from Reader::dropped after a sort.
std::set<std::uint32_t>
orphans(const Header &header, const std::vector<std::uint32_t> &dropped);

/// @brief removes the series of orphaned from fr.
/// @returns the samples it removed.
std::uint64_t strip(const std::set<std::uint32_t> &orphaned, x::telem::Frame &fr);

/// @brief a segment file that the spool set aside because it failed its checks.
struct BadSegment {
    /// @brief the path of the file after the spool renamed it.
    std::filesystem::path path;
    /// @brief why the file failed its checks.
    x::errors::Error cause;
};

class Spool;

/// @brief appends frames to new segments, and starts the next segment when one reaches
/// Config::segment_bytes. Not safe for concurrent use. The spool must outlive the
/// writer.
class Writer {
    friend class Spool;
    Spool &spool;
    Header header;
    std::unordered_map<std::uint32_t, x::telem::DataType> types;
    std::string header_payload;
    std::uint64_t key;
    const bool held;
    const bool buffered;
    const Order::Owner owner;
    /// @brief the channels that the segment key marks in the order of the spool.
    std::unordered_set<std::uint32_t> marked;
    std::vector<std::uint64_t> ended;
    std::unique_ptr<journal::Writer> file;
    std::uint64_t size = 0;
    /// @brief the frames in the memory buffer of file, which a failed write of the
    /// buffer loses.
    std::uint64_t unflushed = 0;
    /// @brief the frames that write accepted and a later failed write of the buffer
    /// lost.
    std::uint64_t lost_frames = 0;
    bool refused = false;
    bool closed = false;
    /// @brief true when the last write put its frame in the segment.
    bool kept = false;
    /// @brief the end_timestamp of the newest frame that a write kept.
    std::optional<x::telem::Timestamp> newest_end;
    x::errors::Error failed;
    /// @brief the error of the last segment end, which close returns.
    x::errors::Error end_err;

    Writer(
        Spool &spool,
        Header header,
        std::string header_payload,
        std::uint64_t key,
        bool held,
        bool buffered,
        Order::Owner owner
    );
    x::errors::Error end_segment();
    /// @brief marks the channels of frame that the segment does not mark yet.
    void mark(const x::telem::Frame &frame);

    x::errors::Error
    put(const x::telem::Frame &frame, const std::vector<std::uint32_t> &dropped);
    x::errors::Error
    fail(const x::errors::Error &err, std::uint64_t reserved, std::uint64_t marker);
    x::errors::Error synced(const x::errors::Error &err);
    /// @brief counts the frames of a failed buffer write as refused, and releases
    /// their bytes.
    void drop_unflushed();
    x::errors::Error remove_segment();

public:
    Writer(const Writer &) = delete;
    Writer &operator=(const Writer &) = delete;
    /// @brief closes the writer and drops the error of close.
    ~Writer();

    /// @brief appends the frame to the segment. After the spool refuses one frame, the
    /// writer refuses every later frame, so the segment has no gaps.
    /// @param frame the frame to append. Each of its channels must be in the header,
    /// with the data type of the header.
    /// @param dropped the channels of the header that the authority filter dropped
    /// from the frame, which Reader::dropped gives back.
    /// @returns FULL when the spool has no room for the frame now. TOO_LARGE when the
    /// encoded frame is larger than Config::max_payload or Config::cap. MISMATCH when
    /// the frame does not match the header, or a dropped channel is not in the header
    /// or is in the frame. BASE_ERROR when the writer is closed or the
    /// disk fails. After a write fails to store a valid frame, the writer returns the
    /// same error for every later frame. Spool::refused counts each of these frames.
    /// When only the sync after the frame fails, the frame stays in the segment, and
    /// readers can read it.
    x::errors::Error
    write(const x::telem::Frame &frame, const std::vector<std::uint32_t> &dropped = {});

    /// @returns true when the last write put its frame in the segment, also when it
    /// returned the error of the sync after the frame.
    [[nodiscard]] bool kept_last() const { return this->kept; }

    /// @returns the largest end_timestamp of the frames that the writer kept, or
    /// std::nullopt when no kept frame has one.
    [[nodiscard]] std::optional<x::telem::Timestamp> end() const {
        return this->newest_end;
    }

    /// @brief syncs the segment when a sync is due. Call it at least once per
    /// sync_interval() when no frames come, so the last frames reach the disk in time.
    x::errors::Error sync_if_due();

    /// @brief syncs the segment now.
    x::errors::Error sync();

    /// @returns the longest time between a write and the sync after it,
    /// Config::sync_interval.
    [[nodiscard]] x::telem::TimeSpan sync_interval() const;

    /// @brief ends the segment with a close record, then syncs and closes it, so
    /// readers can open it. Readers then treat any damage in the segment as CORRUPT.
    /// Later writes return an error, and later calls to close do nothing.
    /// @returns the error of the last sync. Then the frames since the sync before it
    /// can be lost.
    x::errors::Error close();

    /// @returns the keys of the segments this writer closed, oldest first.
    [[nodiscard]] const std::vector<std::uint64_t> &segments() const;

    /// @returns the frames that write accepted, but that a later failed write of the
    /// memory buffer of a buffered segment lost. Spool::refused counts them too.
    [[nodiscard]] std::uint64_t lost() const;
};

/// @brief reads the frames of one segment from its committed read offset. Not safe for
/// concurrent use. The spool must outlive the reader.
class Reader {
    friend class Spool;
    Spool &spool;
    std::uint64_t key;
    std::unordered_map<std::uint32_t, x::telem::DataType> types;
    /// @brief the time group of each channel in a time group of the header.
    std::unordered_map<std::uint32_t, std::uint32_t> group_keys;
    std::unique_ptr<journal::Reader> file;
    std::uint64_t pos = 0;
    x::errors::Error failed;
    std::vector<std::uint32_t> dropped_keys;
    /// @brief true when a claim skips the segment while the reader is open.
    bool counted = true;

    Reader(Spool &spool, std::uint64_t key);

public:
    ~Reader();
    Reader(const Reader &) = delete;
    Reader &operator=(const Reader &) = delete;

    /// @brief the header of the segment.
    Header header;

    /// @brief reads the next frame. In a segment without a close record, the first
    /// record that a crash or a power loss damaged ends the segment, and the spool
    /// counts its bytes in Spool::cut.
    /// @returns the frame, or std::nullopt at the end of the segment, where the reader
    /// closes its file. CORRUPT when a record is not a valid frame. The errors of
    /// journal::Reader::next when a record is not valid. After an error, every later
    /// read returns it, so the reader never skips a record. Open a new reader to try
    /// again.
    std::pair<std::optional<x::telem::Frame>, x::errors::Error> read();

    /// @returns the channels that the authority filter dropped from the last frame
    /// read, as Writer::write got them. A segment from before the Driver recorded them
    /// has none.
    [[nodiscard]] const std::vector<std::uint32_t> &dropped() const;

    /// @brief persists the read offset after the last frame read, so a reader opened
    /// later starts from it.
    /// @returns BASE_ERROR when the spool removed the segment.
    x::errors::Error commit();

    /// @brief persists offset as the read offset, so a reader opened later starts from
    /// it.
    /// @param offset a value of offset() of this reader.
    /// @returns BASE_ERROR when the spool removed the segment.
    x::errors::Error commit(std::uint64_t offset);

    /// @returns the read offset after the last frame read.
    [[nodiscard]] std::uint64_t offset() const;

    /// @brief records that a writer sent the frames up to offset() to the Core with no
    /// confirmed commit, so the Core may hold them. The mark lasts until the spool
    /// removes the segment or closes.
    void mark_sent();

    /// @returns true when the frame that ends at end is at or before the mark of
    /// mark_sent, so a refusal of it as x::errors::OVERLAP means the Core holds it.
    [[nodiscard]] bool sent(std::uint64_t end) const;

    /// @brief removes the mark of mark_sent, once the reader knows that the Core holds
    /// no frame after its stored read offset.
    void clear_sent();
};

/// @brief stores frames that a Driver cannot deliver to the Core in segments on disk,
/// and keeps them across restarts. Safe for concurrent use.
class Spool {
    friend class Writer;
    friend class Reader;
    Config cfg;
    std::unique_ptr<x::fs::Lock> lock;
    /// @brief guards the read offset files, so a commit cannot write the offset of a
    /// removed segment, and a reader never removes the temp file of a commit. Lock it
    /// before mu.
    std::mutex offset_mu;
    /// @brief the open read offset file of each segment, from offset_file. Requires
    /// offset_mu.
    std::map<std::uint64_t, std::unique_ptr<journal::OffsetFile>> offsets;
    mutable std::mutex mu;
    std::uint64_t used = 0;
    /// @brief the most bytes used can grow to, from the free space at the last check.
    std::uint64_t limit = 0;
    /// @brief the bytes reserved since the last check of the free space.
    std::uint64_t unchecked = 0;
    std::uint64_t next_key = 0;
    /// @brief the byte size of each closed segment, by key.
    std::map<std::uint64_t, std::uint64_t> closed;
    /// @brief the closed segments that segments() leaves out until share.
    std::set<std::uint64_t> held;
    std::atomic<std::uint64_t> refused_count = 0;
    std::atomic<std::uint64_t> cut_count = 0;
    /// @brief the keys of the segments whose cut bytes are in cut_count.
    std::set<std::uint64_t> cut_segments;
    /// @brief the offset of Reader::mark_sent of each segment.
    std::map<std::uint64_t, std::uint64_t> sent;
    /// @brief the number of open readers of each segment.
    std::map<std::uint64_t, std::size_t> readers;
    std::vector<BadSegment> bad;
    Order segment_order;

    std::pair<std::unique_ptr<Reader>, x::errors::Error>
    open_reader(std::uint64_t key, bool shared, bool counted = true);
    Spool(Config cfg, std::unique_ptr<x::fs::Lock> lock);
    [[nodiscard]] std::filesystem::path segment_path(std::uint64_t key) const;
    [[nodiscard]] std::filesystem::path offset_path(std::uint64_t key) const;
    /// @returns the read offset file of the segment, opened on its first use. Requires
    /// offset_mu.
    std::pair<journal::OffsetFile *, x::errors::Error> offset_file(std::uint64_t key);
    x::errors::Error reserve(std::uint64_t bytes);
    void release(std::uint64_t bytes);
    void close(std::uint64_t key, std::uint64_t size, bool held);
    std::uint64_t take_key();
    void count_cut(std::uint64_t key, std::uint64_t bytes);
    /// @returns the header of the segment, read without a Reader, so a claim never
    /// counts as a reader.
    [[nodiscard]] std::pair<std::optional<Header>, x::errors::Error>
    segment_header(std::uint64_t key) const;
    /// @returns true when the segment file exists, or when the check fails.
    [[nodiscard]] bool has_file(std::uint64_t key) const;
    x::errors::Error remove_files(std::uint64_t key);
    x::errors::Error recover(const std::filesystem::path &path);
    void forget(std::uint64_t key);
    /// @brief forget for a caller that holds mu.
    void forget_locked(std::uint64_t key);
    /// @param key the closed segment to forget in the same lock that lists the segment
    /// in bad_segments(), so no caller sees it in both.
    x::errors::Error set_aside_files(
        const std::filesystem::path &segment,
        const x::errors::Error &cause,
        std::optional<std::uint64_t> key = std::nullopt
    );
    [[nodiscard]] x::errors::Error remove_temp_files() const;
    [[nodiscard]] x::errors::Error remove_orphan_offsets() const;
    /// @brief marks each channel of the closed segment key for the drainer at the time
    /// of its next frame, so the order holds the segments that a restart kept.
    void mark(std::uint64_t key);

public:
    /// @brief opens the spool in the directory of the config, and creates the directory
    /// when it does not exist. Removes segments that a crash left without a header,
    /// read offsets without a segment, and temp files. Cuts the tail that a crash
    /// damaged from each segment without a close record, counts it in cut(), adds the
    /// close record, and syncs the segment. Sets aside each segment that fails its
    /// checks, as set_aside does. Gives the drainer a mark on each channel of each
    /// segment, at the time of its next frame.
    /// @returns INVALID_CONFIG when a setting is out of its range. x::fs::LOCKED when
    /// another process has the spool open. An error when the spool cannot read or
    /// change its directory.
    static std::pair<std::unique_ptr<Spool>, x::errors::Error> open(Config cfg);

    /// @brief starts a new segment for the header. The writer creates the file at its
    /// first frame.
    /// @param held keeps the segments of the writer out of segments() until share, so
    /// only the owner of the writer reads them.
    /// @param buffered keeps up to 1 MiB of frames in memory, and syncs a segment only
    /// when it ends, so a crash can lose all of it.
    /// @param owner owns the marks of the segments in order() until share gives them
    /// to the drainer.
    /// @returns BASE_ERROR when the header is not valid. TOO_LARGE when the encoded
    /// header is larger than Config::max_payload.
    std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        Header header,
        bool held = false,
        bool buffered = false,
        Order::Owner owner = Order::DRAINER
    );

    /// @returns the keys of the closed segments that are not held, oldest first. A
    /// spool that opens again holds none.
    [[nodiscard]] std::vector<std::uint64_t> segments() const;

    /// @returns true when the spool lists the segment as closed, held or not. It is
    /// false after remove or set_aside forgets the segment, even when they fail.
    [[nodiscard]] bool is_closed(std::uint64_t key) const;

    /// @brief lists a held segment in segments(), and gives its marks to the drainer.
    /// @param key a key from Writer::segments().
    void share(std::uint64_t key);

    /// @brief holds each closed segment that is not held, has no open reader, and has
    /// a header that match accepts, so segments() leaves it out until share. Gives
    /// their marks to owner.
    /// @returns the keys of the held segments, oldest first.
    [[nodiscard]] std::vector<std::uint64_t> claim(
        const std::function<bool(const Header &)> &match,
        Order::Owner owner = Order::DRAINER
    );

    /// @returns the order of the frames in the segments of the spool, which a segment
    /// leaves once the spool removes it or sets it aside.
    [[nodiscard]] Order &order() { return this->segment_order; }

    /// @brief opens a reader on a closed segment. The readers of a segment share its
    /// read offset, and the last commit of any of them wins.
    /// @param key a key from segments().
    /// @returns NOT_FOUND when the segment is not closed. CORRUPT when the header or
    /// the read offset of the segment is not valid. A journal error when a file of the
    /// segment is not valid.
    std::pair<std::unique_ptr<Reader>, x::errors::Error> open_reader(std::uint64_t key);

    /// @brief opens a reader as open_reader does, unless the segment is held. A claim
    /// never holds a segment that such a reader has open.
    /// @returns HELD when the segment is held, or the errors of open_reader.
    std::pair<std::unique_ptr<Reader>, x::errors::Error>
    open_shared_reader(std::uint64_t key);

    /// @brief opens a reader as open_shared_reader does, but a claim ignores it. Use it
    /// only for a short read that commits nothing, so a claim never takes an older
    /// segment of a task because of the read.
    std::pair<std::unique_ptr<Reader>, x::errors::Error>
    open_peek_reader(std::uint64_t key);

    /// @brief deletes a closed segment and its read offset. On Windows, a reader of the
    /// segment must first read to the end or be destroyed.
    /// @param key a key from segments().
    /// @returns an error when a step fails. When the segment file is gone, the spool
    /// still forgets the segment, and the next open removes its read offset.
    x::errors::Error remove(std::uint64_t key);

    /// @brief renames a closed segment to `<key>.seg.bad` and its read offset to
    /// `<key>.offset.bad`, or to `.bad.<n>` when that name is taken, so the spool no
    /// longer lists it, and adds it to bad_segments(). The spool never deletes these
    /// files. Call it when open_reader or a reader of the segment returns an error that
    /// is_bad accepts. On Windows, the readers of the segment must first be destroyed.
    /// @param key a key from segments().
    /// @param cause why the segment fails its checks.
    /// @returns an error when a step fails. When the segment file is renamed, the spool
    /// still forgets the segment and lists it in bad_segments().
    x::errors::Error set_aside(std::uint64_t key, const x::errors::Error &cause);

    /// @returns the segments set aside since the spool opened, oldest first. Report
    /// them in a status with the message "Set aside N spool segments", and the
    /// directory and causes in the description.
    [[nodiscard]] std::vector<BadSegment> bad_segments() const;

    /// @returns the number of frames that writes did not store because the spool was
    /// full, the frame was too large, or the writer failed.
    [[nodiscard]] std::uint64_t refused() const;

    /// @returns the number of bytes of segments that a crash, a power loss, a full
    /// disk, or damage to the disk made unreadable, since the spool opened.
    [[nodiscard]] std::uint64_t cut() const;
};
}
