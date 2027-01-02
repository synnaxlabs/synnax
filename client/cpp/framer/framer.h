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
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/connection/versions.h"
#include "client/cpp/framer/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/control/control.h"
#include "x/cpp/telem/alignment.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

namespace grpc::framer {
class IteratorRequest;
class IteratorResponse;
class LateSamples;
class StreamerRequest;
class StreamerResponse;
class UnitSelection;
class WriterConfig;
class WriterRequest;
class WriterResponse;
}

namespace synnax::framer {
/// @brief validates that the authorities vector is compatible with the keys vector.
/// Authorities must be empty, contain exactly 1 element (broadcast to all keys), or
/// have the same number of elements as keys. When keys is empty, authorities must be
/// empty or contain exactly 1 element.
[[nodiscard]] inline x::errors::Error validate_authorities(
    const std::vector<channel::Key> &keys,
    const std::vector<x::control::Authority> &authorities
) {
    if (authorities.empty() || authorities.size() == 1) return x::errors::NIL;
    if (keys.empty())
        return x::errors::Error(
            x::errors::VALIDATION,
            "authorities size (" + std::to_string(authorities.size()) +
                ") must be 1 when keys are empty"
        );
    if (authorities.size() != keys.size())
        return x::errors::Error(
            x::errors::VALIDATION,
            "authorities size (" + std::to_string(authorities.size()) +
                ") must be 1 or match keys size (" + std::to_string(keys.size()) + ")"
        );
    return x::errors::NIL;
}

/// @brief type alias for streamer network transport stream.
using StreamerStream = freighter::
    Stream<grpc::framer::StreamerRequest, grpc::framer::StreamerResponse>;

/// @brief type alias for frame writer network transport.
using StreamerClient = freighter::
    StreamClient<grpc::framer::StreamerRequest, grpc::framer::StreamerResponse>;

/// @brief type alias for iterator network transport stream.
using IteratorStream = freighter::
    Stream<grpc::framer::IteratorRequest, grpc::framer::IteratorResponse>;

/// @brief type alias for iterator network transport.
using IteratorClient = freighter::
    StreamClient<grpc::framer::IteratorRequest, grpc::framer::IteratorResponse>;

/// @brief type alias for writer network transports stream.
using WriterStream = freighter::
    Stream<grpc::framer::WriterRequest, grpc::framer::WriterResponse>;

/// @brief type alias for writer network transport.
using WriterClient = freighter::
    StreamClient<grpc::framer::WriterRequest, grpc::framer::WriterResponse>;

inline const auto FRAMER_ERROR = x::errors::Error("framer");
inline const x::errors::Error FRAMER_CLOSED = FRAMER_ERROR.sub("closed");
inline const x::errors::Error WRITER_CLOSED = FRAMER_CLOSED.sub("writer");

/// @brief Bit positions for flags in the frame codec
enum class FlagPosition : uint8_t {
    Extended = 7,
    MultiplesPresent = 6,
    ZeroAlignments = 5,
    EqualAlignments = 4,
    EqualLengths = 3,
    EqualTimeRanges = 2,
    TimeRangesZero = 1,
    AllChannelsPresent = 0
};

/// @brief Codec flags for optimizing frame encoding/decoding
struct CodecFlags {
    /// @brief whether every series has the same number of samples, so the frame stores
    /// one length.
    bool equal_lens = true;
    /// @brief whether every series has the same time range, so the frame stores one.
    bool equal_time_ranges = true;
    /// @brief whether every time range is zero, so the frame stores none.
    bool time_ranges_zero = true;
    /// @brief whether the frame holds every channel the codec was opened with, so the
    /// frame omits its keys.
    bool all_channels_present = true;
    /// @brief whether every series has the same alignment, so the frame stores one.
    bool equal_alignments = true;
    /// @brief whether every alignment is zero, so the frame stores none.
    bool zero_alignments = true;
    /// @brief whether each series carries its alignment multiple after its alignment.
    /// Set only when a series has a multiple above one.
    bool multiples_present = false;
    /// @brief whether the extension flags follow the sequence number.
    bool extended = false;

    /// @brief Encodes the flags into a byte
    /// @return The encoded flags
    [[nodiscard]] uint8_t encode() const;

    /// @brief Decodes flags from a byte
    /// @param b The byte to decode
    /// @return The decoded flags
    static CodecFlags decode(uint8_t b);
};

/// @brief Codec for encoding and decoding frames efficiently using the Frame Flight
/// Protocol.
class Codec {
    /// @brief the values that the frames of one state agree on, as one side sees them.
    struct Agreement {
        /// @brief true once a frame of the state declared the agreed types.
        bool types_declared = false;
        /// @brief true once a frame of the state failed to decode.
        bool dropped = false;
        /// @brief the agreed type of each requested key, in key order.
        std::vector<x::telem::DataType> data_types;
        /// @brief the agreed clock of each requested key, in key order. Zero is no
        /// clock.
        std::vector<std::uint32_t> clocks;
        /// @brief the agreed unit of each requested key, in key order. Zero is no unit.
        std::vector<std::uint16_t> units;
        /// @brief the declared clock keys, ascending.
        std::vector<channel::Key> declared;
        /// @brief the ascending union of the requested and the declared keys.
        std::vector<channel::Key> all;
    };
    struct State {
        /// @brief the requested keys, ascending.
        std::vector<channel::Key> keys;
        /// @brief the position of each requested key in keys.
        std::unordered_map<channel::Key, std::size_t> index;
        /// @brief true when the state has no encoder types, so it cannot encode.
        bool decode_only = false;
        Agreement enc, dec;

        State() = default;
        /// @brief builds the state of the given keys, in any order, with no encoder
        /// types. The decoder reads its types from the first frame of the state.
        explicit State(const std::vector<channel::Key> &keys);
        /// @brief builds the state of the given keys and their data types, in any
        /// order. The data types are the encoder's agreed types; the decoder reads its
        /// own from the first frame of the state.
        State(
            const std::vector<channel::Key> &keys,
            const std::vector<x::telem::DataType> &data_types
        );
    };
    /// @brief one series of a frame being encoded.
    struct Entry {
        channel::Key key;
        /// @brief the position of the series in the frame. The times follow the
        /// channel series.
        std::size_t raw;
        /// @brief the position of key in the requested keys, or -1 for a declared
        /// clock.
        std::int64_t index;
        const x::telem::Series *series;
    };
    /// @brief the series of the frame being encoded, in key order.
    std::vector<Entry> entries;
    /// @brief the declared clocks of the frame being encoded.
    std::vector<channel::Key> declared;

    /// @brief the current sequence number for the codec. This is used to identify
    /// which codec state to use when encoding/decoding frames.
    std::uint32_t seq_num = 0;

    /// @brief the codec state for each sequence number. This is used to identify the
    /// relevant channel keys and data types for encoding/decoding frames.
    std::unordered_map<std::uint32_t, State> states;

    /// @brief the lowest sequence number that states can hold.
    std::uint32_t oldest = 0;

    /// @brief guards seq_num, states, and oldest, so update() can run while another
    /// thread encodes or decodes. It lives on the heap so the codec stays movable.
    std::unique_ptr<std::mutex> mu = std::make_unique<std::mutex>();

    /// @brief used to retrieve channels when updating the codec state.
    channel::Client channel_client;

    /// @brief the versions that decode() adds to its errors. Null adds nothing.
    std::shared_ptr<const connection::Versions> versions;

    void throw_if_uninitialized() const;

    /// @brief decodes the frame of a response of the Core.
    /// @returns an empty frame for an empty buffer.
    [[nodiscard]] std::pair<x::telem::Frame, x::errors::Error>
    decode_buffer(const std::string &buffer);

    /// @brief instantiates a dynamic codec that adds versions to the errors of
    /// decode().
    Codec(
        channel::Client channel_client,
        std::shared_ptr<const connection::Versions> versions
    ):
        channel_client(std::move(channel_client)), versions(std::move(versions)) {}

    friend class Client;
    friend class Streamer;
    friend class Iterator;

public:
    Codec() = default;

    /// @brief Creates a new codec with the given data types and channels
    /// @param data_types The data types corresponding to each channel
    /// @param channels The channel keys
    Codec(
        const std::vector<channel::Key> &channels,
        const std::vector<x::telem::DataType> &data_types
    );

    /// @brief instantiates a dynamic codec that uses the provided function to look up
    /// the relevant channels when update() is called.
    explicit Codec(channel::Client channel_client):
        channel_client(std::move(channel_client)) {}

    /// @brief updates the codec to use the given channels. An empty list leaves the
    /// codec unchanged. If the channels do not exist, the codec will return an
    /// x::errors::NOT_FOUND error.
    /// @param canceler ends the channel retrieve from another thread, which then
    /// returns x::errors::CANCELLED. Null leaves the update to
    /// synnax::Config::canceler.
    /// @param types the data type to encode for each channel that it names, in place
    /// of the type of the channel.
    x::errors::Error update(
        const std::vector<channel::Key> &keys,
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr,
        const std::unordered_map<channel::Key, x::telem::DataType> &types = {}
    );

    /// @brief updates the codec to decode frames of the given channels without
    /// retrieving them, since a decoder reads their data types from the frames. An
    /// empty list leaves the codec unchanged. encode() throws while the new state is
    /// the codec's newest.
    void update_decode_only(const std::vector<channel::Key> &keys);

    /// @brief Encodes a frame into a byte array
    /// @param frame The frame to encode
    /// @param output The byte array to encode the frame into.
    /// @param group_clocks the clock of each time group of the writer, by position. The
    /// codec writes each time of the frame under the clock of its group.
    /// @returns an x::errors::VALIDATION error if the frame cannot be encoded.
    x::errors::Error encode(
        const x::telem::Frame &frame,
        std::vector<uint8_t> &output,
        const std::vector<std::uint32_t> &group_clocks = {}
    );

    /// @brief Decodes a frame from a byte vector.
    /// @param data The byte vector to decode.
    /// @return The decoded frame.
    [[nodiscard]] std::pair<x::telem::Frame, x::errors::Error>
    decode(const std::vector<std::uint8_t> &data);

    /// @brief decodes a frame from the provided byte array and size.
    /// @param data The byte array to decode.
    /// @param size The size of the byte array.
    [[nodiscard]] std::pair<x::telem::Frame, x::errors::Error>
    decode(const std::uint8_t *data, std::size_t size);
};

/// @brief the unit of each channel, by the key of the channel. The Core gets the key of
/// each unit, or the text of one that has no key.
using Units = std::unordered_map<channel::Key, channel::Unit>;

/// @brief asks for the samples of each channel of units in its unit.
void select_units(const Units &units, grpc::framer::UnitSelection &selection);

/// @brief configuration for opening a new streamer.
class StreamerConfig {
public:
    /// @brief the channels to stream.
    std::vector<channel::Key> channels;
    /// @brief the downsample factor for the streamer.
    std::uint32_t downsample_factor = 1;
    /// @brief writer group IDs whose frames should be filtered out by the server. Used
    /// for telemetry bypass deduplication.
    std::vector<std::uint32_t> exclude_groups;
    /// @brief called by read() when the streamer missed changes, because the Core
    /// dropped frames when the streamer fell behind or because the caller's access
    /// changed. It runs on the thread that calls read(), and that read() then returns
    /// an empty frame. The stream continues, and the missed changes never arrive. The
    /// Core reports misses only to a streamer opened with this set.
    std::function<void()> on_missed;
    /// @brief the unit to get the samples of each channel in. A channel with no entry
    /// takes the unit it has when the streamer opens. Samples that do not convert come
    /// back as they are, with the key of their own unit.
    Units units;

    /// @brief replaces the channels to stream. A channel that stays keeps its unit when
    /// units does not name it.
    void
    set_channels(const std::vector<channel::Key> &channels, const Units &units = {});

private:
    /// @brief binds the configuration fields to it's protobuf representation.
    void to_proto(grpc::framer::StreamerRequest &f) const;

    friend class Client;
    friend class Streamer;
};

/// @brief used to stream frames of telemetry from a set of channels in real-time.
/// Streamer cannot be constructed directly, and should instead be opened with
/// Client::open_streamer().
///
/// @note read() and set_channels() can be called concurrently with one another, but
/// they cannot be called concurrently with close() or with themselves.
class Streamer {
public:
    Streamer() = default;

    /// @brief blocks until the next frame is received from the Synnax cluster. This
    /// frame is not guaranteed to contain series for all channels specified when
    /// opening the streamer, but it is guaranteed to contain data for at least one
    /// channel and not contain data for any channels not specified.
    /// @returns the next frame of telemetry received from the Synnax cluster and an
    /// error. If error.ok() is false, then the streamer has failed and must be
    /// closed.
    /// @note read is not safe to call concurrently with itself or with close(), but it
    /// is safe to call concurrently with set_channels().
    [[nodiscard]] std::pair<x::telem::Frame, x::errors::Error> read();

    /// @brief sets the channels to stream from the Synnax cluster, replacing any
    /// channels set during construction or a previous call to set_channels().
    /// @returns x::errors::NOT_FOUND if a channel does not exist, and the streamer
    /// keeps its previous channels. For any other error, the streamer has failed and
    /// must be closed.
    /// @param channels - the channels to stream.
    /// @param units - the unit to get the samples of each channel in. A channel with no
    /// entry keeps the unit that it had, and a new one takes the unit it has now.
    /// @note set_channels is not safe to call concurrently with itself or with close(),
    /// but it is safe to call concurrently with read().
    [[nodiscard]] x::errors::Error
    set_channels(const std::vector<channel::Key> &channels, const Units &units = {});

    /// @brief closes the streamer and releases any resources associated with it. If
    /// any errors occurred during the stream, they will be returned. A streamer
    /// MUST be closed after use, or the caller risks leaking resources.
    /// @returns an error. error.ok() will be false if the streamer accumulated an
    /// error during operation.
    /// @note close() is not safe to call concurrently with itself or any other
    /// streamer methods.
    [[nodiscard]] x::errors::Error close() const;

    /// @brief closes the sending end of the streamer. Later calls to read() drain the
    /// stream and then return EOF.
    /// @note close_send() is safe to call concurrently with read(), but not with
    /// any other DB methods.
    void close_send() const;

private:
    StreamerConfig cfg;

    /// @brief custom framing codec.
    Codec codec;

    /// @brief constructs the streamer from a configured stream and moves ownership.
    explicit Streamer(
        std::unique_ptr<StreamerStream> stream,
        StreamerConfig config,
        Codec codec
    );

    /// @brief the stream transport for the streamer.
    std::unique_ptr<StreamerStream> stream;

    /// @brief the only class that can construct a streamer.
    friend class Client;
};

/// @brief a span that makes Iterator::next and Iterator::prev step by the chunk size
/// of the iterator instead of a fixed span.
inline const x::telem::TimeSpan AUTO_SPAN(-1);

/// @brief configuration for opening an iterator.
struct IteratorConfig {
    /// @brief the channels to iterate over.
    std::vector<channel::Key> channels;
    /// @brief the time range to iterate over.
    x::telem::TimeRange bounds;
    /// @brief the most samples per channel that a step with AUTO_SPAN reads. A step
    /// over many channels reads fewer, and any step reads more to keep samples with
    /// equal timestamps together.
    std::int64_t chunk_size = 100000;
    /// @brief the unit to get the samples of each channel in. A channel that it does
    /// not name comes in the unit that it has when the iterator opens.
    Units units;
};

/// @brief iterates over the stored telemetry of a set of channels in time order.
/// Iterator cannot be constructed directly, and should instead be opened with
/// Client::open_iterator().
///
/// @note The iterator is not safe for concurrent use.
class Iterator {
public:
    Iterator() = default;

    /// @brief the frame that the last call to next() or prev() read. Each call to a
    /// method of the iterator replaces it. The alignments of a calculated channel
    /// compare only inside one frame.
    x::telem::Frame value;

    /// @brief reads the next span of telemetry for each channel into value.
    /// @param span the positive span to read. AUTO_SPAN reads the next chunk of
    /// samples.
    /// @returns false if no data satisfies the request for a channel, or if the
    /// iterator has accumulated an error, and an error if the stream failed.
    [[nodiscard]] std::pair<bool, x::errors::Error>
    next(const x::telem::TimeSpan &span = AUTO_SPAN);

    /// @brief reads the previous span of telemetry for each channel into value.
    /// @param span the positive span to read. AUTO_SPAN reads the previous chunk of
    /// samples.
    /// @returns false if no data satisfies the request for a channel, or if the
    /// iterator has accumulated an error, and an error if the stream failed.
    [[nodiscard]] std::pair<bool, x::errors::Error>
    prev(const x::telem::TimeSpan &span = AUTO_SPAN);

    /// @brief seeks the iterator to the first segment whose start is less than or
    /// equal to stamp, but does not read it. The iterator is not valid until a call to
    /// next() or prev().
    /// @returns false if the iterator does not point to a segment for a channel, or if
    /// the iterator has accumulated an error, and an error if the stream failed.
    [[nodiscard]] std::pair<bool, x::errors::Error>
    seek_le(const x::telem::Timestamp &stamp);

    /// @brief seeks the iterator to the first segment whose start is greater than or
    /// equal to stamp, but does not read it. The iterator is not valid until a call to
    /// next() or prev().
    /// @returns false if the iterator does not point to a segment for a channel, or if
    /// the iterator has accumulated an error, and an error if the stream failed.
    [[nodiscard]] std::pair<bool, x::errors::Error>
    seek_ge(const x::telem::Timestamp &stamp);

    /// @returns true if the iterator points to a valid segment, and false otherwise,
    /// most often because the iterator is exhausted or has accumulated an error. Also
    /// returns an error if the stream failed. Like every call, it empties value.
    [[nodiscard]] std::pair<bool, x::errors::Error> valid();

    /// @brief closes the iterator and releases its resources. An iterator MUST be
    /// closed after use, or the caller risks leaking resources.
    /// @returns the error that stopped the iterator, if any.
    [[nodiscard]] x::errors::Error close() const;

private:
    /// @brief decodes the frames of the iterator.
    Codec codec;

    /// @brief the error that stopped the iterator. Once set, every call returns it
    /// and sends nothing, since the stream may still hold responses to an earlier
    /// request.
    x::errors::Error err = x::errors::NIL;

    /// @brief the stream transport for the iterator.
    std::unique_ptr<IteratorStream> stream;

    /// @brief sends req and reads the frames of its data responses into value until
    /// its ack arrives.
    /// @returns the ack of the request.
    std::pair<bool, x::errors::Error> exec(grpc::framer::IteratorRequest &req);

    /// @brief appends the frame of a data response to value.
    x::errors::Error read_data(const grpc::framer::IteratorResponse &res);

    explicit Iterator(std::unique_ptr<IteratorStream> stream, Codec codec);

    friend class Client;
};

/// @brief sets the persistence and streaming mode for a writer.
enum WriterMode : uint8_t {
    /// @brief sets the writer so that it both persists and streams data.
    PersistStream = 1,
    /// @brief sets the writer so that it persists data, but does not stream it.
    /// Typically used in scenarios involving historical writes.
    PersistOnly = 2,
    /// @brief sets the writer so that it streams data, but does not persist it.
    /// @brief typically used in scenarios involving streaming writes.
    StreamOnly = 3
};

/// @brief what the Core did with late samples. A newer Core can send other values.
enum class LateOutcome : std::int32_t {
    /// @brief the samples are neither stored nor streamed, since their time does not
    /// fit.
    LeftOut = 0,
    /// @brief the samples are not streamed, since each is more than 1 s older than the
    /// last command of another subject on its channel. They are stored when the writer
    /// persists.
    Old = 1,
};

/// @brief samples of one clock that a write did not stream for their time.
struct LateSamples {
    /// @brief the clock of the samples.
    channel::Key clock = 0;
    /// @brief the data channels of the samples.
    std::vector<channel::Key> keys;
    /// @brief the number of samples of each channel.
    std::int64_t samples = 0;
    /// @brief the last late time.
    x::telem::Timestamp stamp;
    /// @brief the time that stamp had to come after, or the time of the last command of
    /// another subject when outcome is LateOutcome::Old.
    x::telem::Timestamp last;
    /// @brief what the Core did with the samples.
    LateOutcome outcome = LateOutcome::LeftOut;

    /// @brief parses one entry of late samples from a writer response.
    [[nodiscard]] static LateSamples from_proto(const grpc::framer::LateSamples &pb);
};

/// @brief configuration for opening a new Writer. For more information on writers,
/// see https://docs.synnaxlabs.com/reference/client/write-data.
struct WriterConfig {
    /// @brief The channels to write to.
    std::vector<channel::Key> channels;

    /// @brief sets where the time range that the writer claims begins. The claim keeps
    /// late data of other callers out, and that of a writer that only persists also
    /// keeps their deletes out. With no start, the writer claims no time until its
    /// first write, in every mode. A writer fails to open when stored data on any of
    /// its channels holds start.
    x::telem::Timestamp start;

    /// @brief The control authority to set for each channel. If this vector is of
    /// length 1, then the same authority is set for all channels. Otherwise, the
    /// vector must be the same length as the channels vector. If this vector
    /// is empty, then all writes are executed with AUTHORITY_ABSOLUTE authority.
    std::vector<x::control::Authority> authorities;

    /// @brief says what opens the writer: a name, and the resource that it writes for
    /// as source. Control states and transfers show both. The Core makes the key of the
    /// subject.
    x::control::WriterSubject subject;

    /// @brief sets whether the writer is configured to persist data, stream it, or
    /// both. Options are:
    ///     - PersistStream: persist data and stream it.
    ///     - PersistOnly: persist data only.
    ///     - StreamOnly: stream data only.
    WriterMode mode = PersistStream;

    /// @brief sets whether auto commit is enabled for the writer. If true, samples
    /// will be made immediately available for reads. If false, samples will be made
    /// available for reads only after a call to Writer::commit().
    bool enable_auto_commit = true;

    /// @brief sets whether the writer fails to open when another writer controls one of
    /// its channels. If false, the writer opens, and the Core drops its writes to the
    /// channels that it does not control.
    bool err_on_unauthorized = false;

    /// @brief sets the least time between two saves of auto commits to the disk of the
    /// Core. When the Core stops without warning, it can lose the samples of the last
    /// interval. -1 saves every auto commit. Zero gives the default of 1s. The interval
    /// has no effect when auto commit is off.
    x::telem::TimeSpan auto_index_persist_interval = 1 * x::telem::SECOND;

    /// @brief splits the channels of the writer into groups that each take one time.
    /// A frame holds the time of a group with x::telem::Frame::emplace_time, by the
    /// position of the group in this list. The Core picks the clock that stores the
    /// time of a group.
    std::vector<std::vector<channel::Key>> time_groups;

    /// @brief the channel whose stored stamps the channels of the writer take. Zero
    /// names no channel. The channels of the writer are then time group 0, and each
    /// frame holds its time: the stamps of stored samples of time_of. The Core refuses
    /// a write with a time at which time_of has no stored sample, and fails a write
    /// with synnax::errors::DISK_FULL while its disk is full.
    channel::Key time_of = 0;

    /// @brief when true, the Core stamps each frame when it arrives, and a frame that
    /// holds time fails.
    bool arrival_timed = false;

    /// @brief the data type that the writer writes for each channel, by key. A channel
    /// with no entry takes the type it has when the writer opens.
    std::unordered_map<channel::Key, x::telem::DataType> data_types;

    /// @brief the unit of the samples that the writer writes to each channel. A channel
    /// with no entry takes the unit it has when the writer opens.
    Units units;

    /// @brief when set, a write whose time does not fit no longer fails the writer: a
    /// time that is not after the last sample that the writer stored in the clock, or
    /// that reaches samples that are stored already. The Core leaves out the samples
    /// that do not fit, does not stream an old command, and handles the rest as always.
    /// The writer then calls on_late for the samples that the Core did not stream, on
    /// the thread that reads the reply: the one that calls Writer::wait, or else
    /// commit, close, or a set_authority with ack. A clock can have a call for each
    /// outcome, and more when its channels differ in the samples. on_late must not call
    /// the writer. A synnax::framer::PersistOnly writer cannot set it.
    std::function<void(const LateSamples &)> on_late;

private:
    /// @brief binds the configuration fields to it's protobuf representation.
    [[nodiscard]] x::errors::Error to_proto(grpc::framer::WriterConfig *f) const;

    friend class Client;

    friend class Writer;
};

/// @brief the result of a commit.
struct CommitResult {
    /// @brief the end of the committed time range, the latest across the writer's time
    /// groups. When a refused write landed in no channel of a group, the next commit
    /// commits nothing in that group, and that group counts the end of its last commit.
    x::telem::Timestamp end;
    /// @brief false if this commit lacked control of a channel, or if a write since the
    /// last reported commit was refused. Each refusal is reported once.
    bool authorized = false;
    /// @brief true if the Core streamed a write since the last commit and did not save
    /// it, because its disk was full. Each such write is reported once.
    bool unsaved = false;

    /// @brief parses a commit result from a writer response. A response from a Core
    /// that does not send the unauthorized field reads as authorized.
    [[nodiscard]] static CommitResult
    from_proto(const grpc::framer::WriterResponse &res);
};

/// @brief used to write a new domain of telemetry frames to a set of channels in
/// time order. Writer cannot be constructed directly, and should instead be opened
/// with Client::open_writer().
///
/// @note The writer uses a streaming protocol heavily optimized for performance.
/// This comes at the cost of higher complexity.
///
/// @note The writer is not safe for concurrent use, except for wait.
class Writer {
public:
    Writer();
    ~Writer();
    Writer(Writer &&) noexcept;
    Writer &operator=(Writer &&) noexcept;

    /// @brief writes the given frame of telemetry to the Synnax cluster.
    /// @param fr the frame to write. This frame must adhere to a set of
    /// constraints:
    ///
    /// 1. The frame must have at most 1 series per channel.
    /// 2. The frame may not have series for any channel not specified in the
    /// WriterConfig when opening the writer.
    /// 3. A time added with x::telem::Frame::emplace_time must name a group of
    /// WriterConfig::time_groups by its position, or 0 for a writer with
    /// WriterConfig::time_of, once per frame, and hold timestamp or int64 samples that
    /// increase.
    /// 4. The time and each series of a group must have the same number of samples.
    ///
    /// For more information, see
    /// https://docs.synnaxlabs.com/reference/client/write-data.
    ///
    /// @returns an error if the write failed. A write is asynchronous, so a failure
    /// in the Core surfaces on a later call. After an error, every later call returns
    /// it, and the caller must close the writer.
    x::errors::Error write(const x::telem::Frame &fr);

    /// @brief changes the authority of all channels in the writer to the given
    /// authority level.
    /// @returns an error if the authority could not be set.
    /// @param auth the authority level to set all channels to.
    [[nodiscard]] x::errors::Error set_authority(const x::control::Authority &auth);

    /// @brief changes the authority of the given channel to the given authority
    /// level. This does not affect the authority levels of any other channels in
    /// the writer.
    /// @returns an error if the authority could not be set.
    /// @param key the channel to set the authority of.
    /// @param authority the authority level to set the channel to.
    [[nodiscard]] x::errors::Error
    set_authority(const channel::Key &key, const x::control::Authority &authority);

    /// @brief changes the authority of the given channels to the given authority
    /// levels.
    /// @returns an error if the authority could not be set.
    /// @param keys the channels to set the authority of.
    /// @param authorities the authority levels to set the channels to.
    /// @param ack if true, waits for server acknowledgment. If false, sends
    /// fire-and-forget.
    [[nodiscard]] x::errors::Error set_authority(
        const std::vector<channel::Key> &keys,
        const std::vector<x::control::Authority> &authorities,
        bool ack = true
    );

    /// @brief commits all pending writes to the Synnax cluster. Commit can be
    /// called multiple times, committing any new writes made since the last commit.
    ///
    /// @returns the end of the committed time range and an error. After a commit fails,
    /// every later call returns the error, and the caller must close the writer.
    std::pair<x::telem::Timestamp, x::errors::Error> commit();

    /// @brief commits like commit(), and also reports whether the writer had control.
    /// @returns the result of the commit. When authorized is false because this commit
    /// lacked control, other channels may have committed. The writer stays open so that
    /// it can regain control.
    [[nodiscard]] std::pair<CommitResult, x::errors::Error> commit_result();

    /// @brief takes the result of a commit that start_commit sent. It must not call the
    /// writer.
    using OnCommit = std::function<void(const CommitResult &)>;

    /// @brief sends a commit and returns before the Core answers it, so the caller can
    /// go on with writes. The commit covers the writes before it, and none after it.
    /// @param on_commit gets the result, in the order of the commits, and can be empty.
    /// It runs on the thread of wait(), or else during a later call that reads the
    /// stream. It never runs when the commit fails or the stream ends first. The close
    /// then returns the error.
    /// @returns the error of the send, or of an earlier call.
    [[nodiscard]] x::errors::Error start_commit(OnCommit on_commit);

    /// @brief the key that the Core made for the control subject of the writer. The
    /// writer holds a channel when the subject in the control state of the channel has
    /// this key. Empty for a writer that did not open.
    [[nodiscard]] const std::string &subject_key() const {
        return this->opened_subject_key;
    }

    /// @brief closes the writer and releases any resources associated with it. A
    /// writer MUST be closed after use, or the caller risks leaking resources.
    /// Samples that no commit stored are lost, with no error.
    /// Later calls to write, commit, and set_authority return the close error, or
    /// WRITER_CLOSED. A second close returns the close error, or nil.
    [[nodiscard]] x::errors::Error close();

    /// @brief ends the writer's stream at once, so a write or close that blocks on the
    /// Core returns an error. Safe to call from any thread, concurrently with any other
    /// call. Call close() after it.
    void cancel() const;

    /// @brief blocks until the stream ends or the Core sends an error. It only reads,
    /// so close still finishes the stream and returns why it ended. It may run on a
    /// second thread while one other thread calls the other methods. A commit or a
    /// set_authority with ack then gets its response through it.
    void wait();

private:
    [[nodiscard]] x::errors::Error close(const x::errors::Error &err);

    /// @brief calls WriterConfig::on_late for each entry of late samples in res.
    void report_late(const grpc::framer::WriterResponse &res) const;

    /// @brief guards the reads of the stream and end_err.
    std::unique_ptr<std::mutex> recv_mu = std::make_unique<std::mutex>();

    /// @brief hands the response of an acked command from wait() to exec.
    struct Ack;
    std::unique_ptr<Ack> pending;
    /// @brief the error that ended the stream, once read.
    x::errors::Error end_err = x::errors::NIL;

    /// @brief the error accumulated if the writer has closed with an error.
    x::errors::Error close_err = x::errors::NIL;

    /// @brief the configuration used to open the writer.
    WriterConfig cfg;
    /// @brief the key of the control subject, from the reply to the open.
    std::string opened_subject_key;

    /// @brief the custom synnax frame codec for encoding/decoding frames.
    Codec codec;
    /// @brief the data buffer for storing encoded frames.
    std::vector<std::uint8_t> codec_data;
    /// @brief the clock of each time group of cfg, by position, or the one clock of a
    /// writer with time_of, from the reply to the open. Empty for any other writer.
    std::vector<std::uint32_t> group_clocks;

    /// @brief the stream transport for the writer.
    std::unique_ptr<WriterStream> stream;

    /// @brief cached request for reuse during writes
    std::unique_ptr<grpc::framer::WriterRequest> cached_write_req;

    /// @brief internal function that waits until an ack is received for a
    /// particular command.
    std::pair<grpc::framer::WriterResponse, x::errors::Error>
    exec(grpc::framer::WriterRequest &req, bool ack);

    /// @brief opens a writer to the Synnax cluster.
    explicit Writer(std::unique_ptr<WriterStream> s, WriterConfig cfg, Codec codec);

    /// @brief initializes the cached request with the frame structure
    x::errors::Error init_request(const x::telem::Frame &fr);

    friend class Client;
};

class Client {
public:
    /// @param versions adds the versions of the Core and this client to the errors of
    /// frames that do not decode. Null adds nothing.
    Client(
        std::unique_ptr<StreamerClient> streamer_client,
        std::unique_ptr<WriterClient> writer_client,
        std::unique_ptr<IteratorClient> iterator_client,
        channel::Client channel_client,
        std::shared_ptr<const connection::Versions> versions = nullptr
    ):
        streamer_client(std::move(streamer_client)),
        writer_client(std::move(writer_client)),
        iterator_client(std::move(iterator_client)),
        channel_client(std::move(channel_client)),
        versions(std::move(versions)) {}

    /// @brief opens a new frame writer using the given configuration. For
    /// information on configuration parameters, see WriterConfig.
    /// @returns a pair containing the opened writer and an error when ok() is false
    /// if the writer could not be opened. In the case where ok() is false, the
    /// writer will be in an invalid state and does not need to be closed. If ok()
    /// is true, The writer must be closed after use to avoid leaking resources.
    /// @param canceler ends the open, and the writer after it, from another thread.
    /// A cancelled open returns x::errors::CANCELLED. Null leaves the writer to
    /// synnax::Config::canceler.
    [[nodiscard]] std::pair<Writer, x::errors::Error> open_writer(
        const WriterConfig &cfg,
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief opens a new frame streamer using the given configuration. For
    /// information on configuration parameters, see StreamerConfig.
    /// @returns a pair containing the opened streamer and an error when ok() is
    /// false if the streamer could not be opened. In the case where ok() is false,
    /// the streamer will be in an invalid state and does not need to be closed. If
    /// ok() is true, the streamer must be closed after use to avoid leaking
    /// resources.
    /// @param canceler ends the open, and the streamer after it, from another thread.
    /// A cancelled open returns x::errors::CANCELLED. Null leaves the streamer to
    /// synnax::Config::canceler.
    [[nodiscard]] std::pair<Streamer, x::errors::Error> open_streamer(
        const StreamerConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief opens a new iterator over the stored telemetry of the channels in
    /// cfg.channels within cfg.bounds. For information on configuration parameters,
    /// see IteratorConfig.
    /// @returns a pair containing the opened iterator and an error when ok() is
    /// false if the iterator could not be opened. In the case where ok() is false, the
    /// iterator does not need to be closed. If ok() is true, the iterator must be
    /// closed after use to avoid leaking resources.
    /// @param canceler ends the open, and the iterator after it, from another thread.
    /// A cancelled open returns x::errors::CANCELLED. Null leaves the iterator to
    /// synnax::Config::canceler.
    [[nodiscard]] std::pair<Iterator, x::errors::Error> open_iterator(
        const IteratorConfig &cfg,
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

private:
    /// @brief Freighter transport implementation for opening streamers to the
    /// Synnax cluster.
    std::unique_ptr<StreamerClient> streamer_client;
    /// @brief Freighter transport implementation for opening writers to the Synnax
    /// cluster.
    std::unique_ptr<WriterClient> writer_client;
    /// @brief Freighter transport implementation for opening iterators to the Synnax
    /// cluster.
    std::unique_ptr<IteratorClient> iterator_client;
    /// @brief a utility function used to retrieve information about channels from the
    /// cluster.
    channel::Client channel_client;
    /// @brief the versions that the streamers and iterators add to frames that do not
    /// decode.
    std::shared_ptr<const connection::Versions> versions;
};

}
