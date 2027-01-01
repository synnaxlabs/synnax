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
#include <deque>
#include <filesystem>
#include <functional>
#include <list>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/ranger/ranger.h"
#include "client/cpp/status/status.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/file.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/journal/journal.h"
#include "driver/outbox/pb/call.pb.h"

namespace grpc::status {
class SetByKeyOrNameRequest;
}

namespace driver::outbox {
/// @brief the magic of an outbox segment file.
constexpr journal::Magic SEGMENT_MAGIC = {'S', 'Y', 'O', 'U', 'T', 'B', 'S', 'G'};
/// @brief the magic of the offset file of an outbox.
constexpr journal::Magic OFFSET_MAGIC = {'S', 'Y', 'O', 'U', 'T', 'B', 'O', 'F'};
/// @brief the record type of a call in a segment file.
constexpr std::uint8_t CALL_TYPE = 1;
/// @brief the record type of the header, the first record of a segment file.
constexpr std::uint8_t HEADER_TYPE = 2;
/// @brief the byte size of the encoded header of a segment file.
constexpr std::uint32_t HEADER_PAYLOAD_SIZE = 18;
/// @brief the byte size of a segment file that holds no calls.
constexpr std::uint64_t EMPTY_SEGMENT_SIZE = journal::HEADER_SIZE +
                                             journal::RECORD_PREFIX_SIZE +
                                             HEADER_PAYLOAD_SIZE;
/// @brief the segment flag of a segment that a compaction wrote. It holds copies of the
/// calls of the segments before it.
constexpr std::uint16_t COMPACTED_FLAG = 0x0001;

inline const x::errors::Error BASE_ERROR = x::errors::Error("outbox", "");
/// @brief the outbox has no room for a call.
inline const x::errors::Error FULL = BASE_ERROR.sub("full");
/// @brief the outbox has no room for a call because it holds max_unwritten_bytes of
/// calls that it has not written to the disk.
inline const x::errors::Error BEHIND = FULL.sub("behind");
/// @brief a record in a segment file passes its checksum but does not decode, or a
/// segment file with calls has no cluster.
inline const x::errors::Error CORRUPT = BASE_ERROR.sub("corrupt");
/// @brief a segment file has a call kind this Driver cannot send.
inline const x::errors::Error UNKNOWN_VERSION = BASE_ERROR.sub("unknown_version");

/// @brief the configuration of an outbox.
struct Config {
    /// @brief the directory that holds only the files of the outbox.
    std::filesystem::path dir;
    /// @brief the cluster that the calls are for. open deletes the calls of any other
    /// cluster.
    x::uuid::UUID cluster;
    /// @brief called on the send thread before each send. An error keeps the call, and
    /// the outbox tries again after the retry wait. The destructor waits for it, as for
    /// a send.
    /// @returns an error when the Core is not reachable or is not of cluster.
    std::function<x::errors::Error()> check_cluster = [] { return x::errors::NIL; };
    /// @brief the client that sends status sets to the Core.
    synnax::status::Client statuses;
    /// @brief the client that creates and ends ranges on the Core.
    synnax::ranger::Client ranges;
    /// @brief the most bytes the files of the outbox can hold. A full outbox keeps only
    /// the last status set of each status and every range call, and then refuses calls
    /// other than the first end of a range it took a create of.
    std::uint64_t max_bytes = std::uint64_t{64} * 1024 * 1024;
    /// @brief the most calls the outbox holds. Each queued call also takes a few
    /// hundred bytes of memory, so this bounds the memory of the outbox.
    std::size_t max_calls = 200000;
    /// @brief the largest encoded call, at most journal::MAX_PAYLOAD. The outbox
    /// refuses a larger call.
    std::uint32_t max_payload = 64 * 1024;
    /// @brief the share of max_bytes or max_calls that a compaction must free before it
    /// runs, or half of the free room when the outbox is close to either limit.
    double compact_share = 0.25;
    /// @brief the number of ranges the outbox remembers as open, so that a full
    /// outbox still takes their first end.
    std::size_t max_open_ranges = 10000;
    /// @brief the number of range ends that a full outbox holds at most.
    std::size_t max_ends_when_full = 10000;
    /// @brief the number of calls in a segment file, after which the next starts.
    std::size_t segment_calls = 1000;
    /// @brief the most bytes of calls that the outbox holds in memory before the write
    /// thread writes them to a segment file. When the writes fall this far behind, the
    /// outbox refuses calls as it does when full.
    std::uint64_t max_unwritten_bytes = std::uint64_t{16} * 1024 * 1024;
    /// @brief how long one send waits for the Core.
    x::telem::TimeSpan send_timeout = 10 * x::telem::SECOND;
    /// @brief the backoff between sends while the Core does not take a call.
    x::breaker::Config retry = {
        .name = "outbox",
        .base_interval = x::telem::SECOND,
        .max_retries = x::breaker::RETRY_INFINITELY,
        .scale = 2,
        .max_interval = 5 * x::telem::SECOND,
    };
    /// @brief the maximum time between a write and its sync, and between a send and the
    /// save of the send position.
    x::telem::TimeSpan sync_interval = x::telem::SECOND;
    /// @brief how long the first call can fail before the outbox calls on_stuck.
    x::telem::TimeSpan stuck_after = 5 * x::telem::MINUTE;
    /// @brief called on the send thread with the error once the first call failed for
    /// stuck_after, and with nil once the outbox sends it.
    std::function<void(const x::errors::Error &)> on_stuck =
        [](const x::errors::Error &) {};
    /// @brief gets the result of each sync of a segment file and returns the result the
    /// outbox uses.
    std::function<x::errors::Error(const x::errors::Error &)> on_sync =
        [](const x::errors::Error &err) { return err; };
    /// @brief called on the write thread with the result of each write of a call to a
    /// segment file, after the outbox handles it.
    std::function<void(const x::errors::Error &)> on_write =
        [](const x::errors::Error &) {};
    /// @brief called with the error of each segment file that fails to take a write,
    /// and with nil once the outbox holds no call that a failed write left only in
    /// memory. A restart loses such a call. The outbox holds its lock during the call,
    /// so it must return at once and not call the outbox.
    std::function<void(const x::errors::Error &)> on_write_fault =
        [](const x::errors::Error &) {};
    /// @brief called on the send thread with the key_or_name and the key of each status
    /// set that the Core took, also a set loaded from the disk, before the done
    /// callback of the set.
    /// @returns an error that the outbox gives to the done callback of the set, or logs
    /// when the set has none.
    std::function<
        x::errors::Error(const std::string &key_or_name, const std::string &key)>
        on_resolved =
            [](const std::string &, const std::string &) { return x::errors::NIL; };
    /// @brief called with each file and directory that the outbox creates, before the
    /// outbox uses it, such as to set its owner.
    x::fs::OnCreate on_create = x::fs::no_create_hook;
    /// @brief gets the result of each save of the send position and returns the result
    /// the outbox uses.
    std::function<x::errors::Error(const x::errors::Error &)> on_save =
        [](const x::errors::Error &err) { return err; };
};

/// @brief called on the send thread once the Core answers a status set. An error means
/// the outbox dropped the set. The outbox does not call it for a set that a newer set
/// of the same status replaced. The outbox sends no other call until it returns.
using SetStatusDone = std::function<
    void(const synnax::status::SetByKeyOrNameResult &, const x::errors::Error &)>;

/// @brief called on the send thread once the Core answers a range call. An error
/// means the outbox dropped the call. The outbox sends no other call until it returns.
using RangeDone = std::function<void(const x::errors::Error &)>;

/// @returns whether synnax::errors::classify sorts err as REJECTED and err is no
/// refused login, so a retry cannot succeed. A refused login keeps the calls until an
/// operator fixes the credentials. The outbox retries every other error, also one that
/// classify calls a bug, and warns through on_stuck when the retries last.
[[nodiscard]] bool rejected(const x::errors::Error &err);

/// @brief a queue of Core calls on disk, which one thread sends in order. A push puts
/// the call in memory, and a write thread writes it to a segment file at once. The
/// queue keeps a written call across process restarts. A crash loses the calls that
/// the write thread has not written: the calls of the last microseconds, or of the time
/// that the OS holds back a write. A call whose write fails stays in memory until it is
/// sent, so a restart before then loses it. A sync thread syncs the calls to the disk
/// each sync_interval, so a power loss can lose the calls of the last interval. The
/// sync thread saves the send position each sync_interval, so after a crash the outbox
/// can send the calls of the last interval again. This is safe, because the Core does
/// not let an older status set replace a newer one, the outbox counts a create of a
/// range that exists as sent, and an end sets the same time again. The send thread
/// skips a status set when a newer set of the same status is queued. It drops a call
/// the Core rejected, and retries any other error with no limit. Safe for concurrent
/// use.
class Outbox {
    struct Call {
        /// @brief shared, so a compaction can encode it outside the lock.
        std::shared_ptr<const pb::Call> request;
        /// @brief null for a call loaded from disk.
        SetStatusDone set_status_done;
        /// @brief null for a call loaded from disk.
        RangeDone range_done;
        std::uint64_t segment = 0;
        /// @brief the byte position after the call in its segment.
        std::uint64_t end = 0;
        /// @brief the order of the call in the outbox.
        std::uint64_t seq = 0;
        /// @brief the byte size of the record of the call.
        std::uint64_t size = 0;
        /// @brief a range end that the outbox took while full.
        bool over_cap = false;
    };

    /// @brief a segment file that a writer appends to.
    struct Segment {
        std::uint64_t key = 0;
        std::shared_ptr<journal::Writer> writer;
    };

    /// @brief an encoded call that the write thread has not written to its segment.
    struct Unwritten {
        Segment segment;
        std::string payload;
    };

    Config cfg;
    std::unique_ptr<x::fs::Lock> dir_lock;
    mutable std::mutex mu;
    std::condition_variable cv;
    std::condition_variable sync_cv;
    std::condition_variable write_cv;
    bool stopped = false;
    bool sync_stopped = false;
    bool write_stopped = false;
    /// @brief the calls that the write thread has not written, in push order.
    std::vector<Unwritten> unwritten;
    /// @brief the byte size of the records of unwritten and of the calls the write
    /// thread is writing.
    std::uint64_t unwritten_bytes = 0;
    /// @brief the keys of the segments whose file is shorter than their calls, because
    /// a write failed. Their writers stay in writers, so a saved offset never passes
    /// the end of the file.
    std::set<std::uint64_t> short_segments;
    /// @brief the number of calls put in unwritten, and the number the write thread
    /// took out of it and wrote.
    std::uint64_t pushed_calls = 0;
    std::uint64_t written_calls = 0;
    /// @brief signals each batch that the write thread wrote.
    std::condition_variable written_cv;
    std::deque<Call> calls;
    std::uint64_t next_seq = 0;
    /// @brief the newest queued set of a status.
    struct Newest {
        std::uint64_t seq = 0;
        /// @brief the byte size of the record of the set.
        std::uint64_t size = 0;
    };

    /// @brief the newest queued set of each status.
    std::unordered_map<std::string, Newest> latest;
    /// @brief the number of queued sets that a newer set of their status replaced.
    std::size_t replaced = 0;
    /// @brief the byte size of the records of the replaced sets.
    std::uint64_t replaced_bytes = 0;
    /// @brief the keys of the last max_open_ranges ranges the outbox took a create of
    /// and no end of, oldest first.
    std::list<std::string> open_order;
    std::unordered_map<std::string, std::list<std::string>::iterator> open_ranges;
    /// @brief the number of queued range ends that the outbox took while full.
    std::size_t over_cap_ends = 0;
    /// @brief the byte size of each segment file on the disk.
    std::map<std::uint64_t, std::uint64_t> segments;
    /// @brief the byte size of all segment files.
    std::uint64_t bytes = 0;
    /// @brief the byte size of the records of the queued calls.
    std::uint64_t queued_bytes = 0;
    /// @brief the writers of the segments that are not closed, or that failed. A
    /// segment not in it is on the disk whole.
    std::map<std::uint64_t, std::shared_ptr<journal::Writer>> writers;
    /// @brief the segment that takes new calls. Its writer is null after a failure.
    Segment tail;
    std::size_t tail_calls = 0;
    /// @brief a new segment that the sync thread opened for the next tail.
    std::optional<Segment> spare;
    /// @brief the tail took the spare, so the sync thread opens a new one.
    bool spare_wanted = false;
    /// @brief the files are close to max_bytes, so the sync thread compacts them.
    bool compact_wanted = false;
    /// @brief the key of the next new segment.
    std::uint64_t next_key = 0;
    /// @brief the key of a segment that failed to open, which the next open tries
    /// again, so a lasting fault does not leave a file for each try.
    std::optional<std::uint64_t> failed_key;
    /// @brief the error of the last failed segment open, until a spare opens.
    x::errors::Error open_err;
    /// @brief the time the sync thread last logged a failed open. Used only by the sync
    /// thread.
    x::telem::Timestamp open_logged;
    /// @brief the segments that left the tail, which the sync thread closes.
    std::vector<Segment> closing;
    /// @brief the position after the last sent call.
    std::optional<journal::Offset> sent;
    /// @brief the last sent call ended its segment.
    bool segment_sent = false;
    /// @brief the functions to run on the send thread.
    std::vector<std::function<void()>> posted;
    /// @brief the last offset on the disk. Used only by the sync thread.
    std::optional<journal::Offset> saved;
    /// @brief the file of saved. Used only by the sync thread.
    std::unique_ptr<journal::OffsetFile> offset_file;
    std::atomic<std::uint64_t> dropped_count = 0;
    std::atomic<std::uint64_t> refused_count = 0;
    std::uint64_t cut_bytes = 0;
    std::uint64_t deleted_count = 0;
    std::thread sender;
    std::thread syncer;
    std::thread write_thread;

    explicit Outbox(Config cfg);
    [[nodiscard]] std::filesystem::path segment_path(std::uint64_t key) const;
    std::pair<std::shared_ptr<journal::Writer>, x::errors::Error> open_writer(
        std::uint64_t key,
        std::uint16_t flags = 0,
        std::optional<std::uint32_t> max_payload = std::nullopt
    ) const;
    /// @brief queues the calls of a segment from pos on, or counts them as deleted when
    /// they are for another cluster.
    /// @param deleted_sets the statuses whose deleted sets are counted, so that a set
    /// that a newer one replaced does not count.
    x::errors::Error load(
        std::uint64_t key,
        std::uint64_t pos,
        std::set<std::pair<x::uuid::UUID, std::string>> &deleted_sets
    );
    /// @brief queues a call that is on the disk, and tracks its range. Requires mu.
    void enqueue(Call call);
    void open_range(const std::string &key);
    void close_range(const std::string &key);
    /// @returns whether a full outbox takes request. Requires mu.
    [[nodiscard]] bool takes_when_full(const pb::Call &request) const;
    /// @brief writes request, and queues it with the callbacks of call.
    x::errors::Error push(pb::Call request, Call call);
    /// @brief moves the tail to the spare. Keeps a full tail, and never waits, when the
    /// sync thread has not opened a spare. Requires mu.
    x::errors::Error next_tail();
    /// @brief records a segment that failed to open with err. Requires mu.
    void fail_open(std::uint64_t key, const x::errors::Error &err);
    /// @brief forgets that key is a short segment, and clears the write fault once no
    /// short segment is left. Requires mu.
    void erase_short(std::uint64_t key);
    /// @returns whether a compaction frees enough of the files to run. Requires mu.
    [[nodiscard]] bool reclaimable() const;
    /// @returns whether the outbox holds 3/4 of max_bytes or max_calls. Requires mu.
    [[nodiscard]] bool near_full() const;
    /// @brief takes a replaced set off the byte counts. Requires mu.
    void unreplace(const Call &call);
    /// @returns whether a newer set of the same status replaced call. Requires mu.
    [[nodiscard]] bool is_replaced(const Call &call) const;
    void run();
    /// @brief waits for the retry interval after the number of failed sends, and
    /// runs posted functions while it waits.
    /// @returns false when the outbox stops.
    bool wait_retry(std::size_t failures);
    x::errors::Error send(const Call &call) const;
    [[nodiscard]] x::errors::Error send_set(const Call &call) const;
    [[nodiscard]] x::errors::Error send_create(const pb::CreateRange &create) const;
    [[nodiscard]] x::errors::Error send_end(const pb::EndRange &end) const;
    /// @brief takes the call with seq off the queue once it is sent or dropped.
    /// Requires mu.
    void commit(std::uint64_t seq);
    void run_syncs();
    void run_writes();
    /// @brief waits until the write thread wrote the calls pushed before the call.
    void wait_written();
    /// @brief closes the segments that left the tail, syncs the tail, opens a spare,
    /// compacts, and saves the offset when due. stopping closes the tail and the spare.
    void sync_once(
        bool stopping,
        x::telem::Timestamp &last_sync,
        x::telem::Timestamp &last_save
    );
    /// @brief closes segments that left the tail. Only the sync thread calls it.
    /// @returns whether there were any.
    bool close_segments(const std::vector<Segment> &segments);
    /// @brief writes the calls that no newer set replaced to a new segment, saves an
    /// offset at its start, and then removes the old segments.
    void compact();
    /// @brief saves offset as the send position on the disk.
    [[nodiscard]] x::errors::Error save(const journal::Offset &offset);
    /// @brief removes the segment files of keys, and syncs the directory once.
    void remove_segments(const std::vector<std::uint64_t> &keys) const;
    /// @brief removes the segments whose calls were all sent, and keeps a segment that
    /// fails to remove for the next try.
    void remove_sent();

public:
    Outbox(const Outbox &) = delete;
    Outbox &operator=(const Outbox &) = delete;

    /// @brief opens the outbox in the directory of the config, creates the directory
    /// when it does not exist, locks it, removes the temporary files a crash left, and
    /// starts the send and sync threads. When a crash or a power loss cut off the last
    /// call of a segment, the outbox keeps the calls before it, cuts the bytes from it
    /// on from the segment, and counts them in cut(). It removes a segment that a crash
    /// left during a compaction after the saved offset. It deletes the segments of
    /// another cluster, and counts their calls that were not sent in deleted().
    /// @returns UNKNOWN_VERSION when a segment has a call kind this Driver cannot send.
    /// CORRUPT when a record does not decode, or when a segment with calls to send has
    /// no cluster. x::fs::LOCKED when another outbox has the directory.
    /// journal::CORRUPT when the saved offset is past the end of its segment. The
    /// errors of journal::Writer::open and journal::Reader::next when a segment or the
    /// offset is not valid.
    static std::pair<std::unique_ptr<Outbox>, x::errors::Error> open(Config cfg);

    /// @brief stops the threads, waits for a send in progress, and writes and syncs the
    /// calls and the send position to the disk.
    ~Outbox();

    /// @brief queues a status set without waiting for the Core or for a spare segment.
    /// A full segment takes the set when the sync thread has not opened the next.
    /// @param req the set, with its time stamped by the caller.
    /// @param done called once the Core answers the set.
    /// @returns FULL when the outbox holds max_bytes or max_calls, and BEHIND when it
    /// holds max_unwritten_bytes. Both count the set in refused(). journal::TOO_LARGE
    /// when the encoded set is larger than max_payload. VALIDATION when the key, name,
    /// or variant is not valid UTF-8. The error of a failed segment open, and then the
    /// outbox does not hold the set.
    x::errors::Error
    set_status(const ::grpc::status::SetByKeyOrNameRequest &req, SetStatusDone done);

    /// @brief queues the create of a range and returns without waiting for the Core
    /// or the disk. When the Core rejects the create as not valid and a range with its
    /// key exists, the outbox counts the create as sent.
    /// @param range the range, with its key and time range set by the caller.
    /// @param done called once the Core answers the create.
    /// @returns FULL when the outbox has no room, and counts the create in refused().
    /// VALIDATION when the name is not valid UTF-8.
    /// The error of a failed segment open, and then the outbox does not hold the
    /// create.
    x::errors::Error create_range(const synnax::ranger::Range &range, RangeDone done);

    /// @brief queues a call that sets the end of a range, and returns without waiting
    /// for the Core or the disk. The outbox sends it after the calls queued before it.
    /// A full outbox still takes the first end of one of the last max_open_ranges
    /// ranges it took a create of, while it holds fewer than max_ends_when_full such
    /// ends.
    /// @param key the key of the range.
    /// @param end the end of the range.
    /// @param done called once the Core answers the call.
    /// @returns FULL when the outbox refuses the end, and counts it in refused(). The
    /// error of a failed segment open, and then the outbox does not hold the end.
    x::errors::Error
    end_range(const x::uuid::UUID &key, x::telem::Timestamp end, RangeDone done);

    /// @brief runs fn on the send thread before its next send, during a retry wait, or
    /// at once when the outbox holds no calls. fn must not call the outbox.
    void post(std::function<void()> fn);

    /// @returns the number of calls the Core rejected, which the outbox dropped.
    [[nodiscard]] std::uint64_t dropped() const;

    /// @returns the number of calls the outbox refused because it was full.
    [[nodiscard]] std::uint64_t refused() const;

    /// @returns the number of bytes open lost at the ends of segments, which a crash, a
    /// power loss, or a damaged disk left. Not 0 means the outbox lost calls.
    [[nodiscard]] std::uint64_t cut() const;

    /// @returns the number of calls of another cluster that open deleted. The sets of
    /// one status count as one call, as only the last would have been sent.
    [[nodiscard]] std::uint64_t deleted() const;

    /// @returns the number of calls the outbox holds.
    [[nodiscard]] std::size_t size() const;

    /// @returns how long a caller whose call the outbox refused waits before it tries
    /// again, the base interval of the retry config.
    [[nodiscard]] x::telem::TimeSpan retry_interval() const {
        return this->cfg.retry.base_interval;
    }
};
}
