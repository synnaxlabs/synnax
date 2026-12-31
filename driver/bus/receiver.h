// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <map>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/poller.h"
#include "driver/codec/framing/framing.h"
#include "driver/codec/json.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/icd/reader.h"
#include "driver/icd/writer.h"
#include "driver/transport/connection.h"
#include "driver/transport/transport.h"

namespace driver::bus {
/// @brief BATCH is the most frames that one read decodes.
constexpr std::size_t BATCH = 1024;

/// @brief READ_TIMEOUT is the longest that one read waits for bytes, and the quiet time
/// after which the framer drops a partial frame.
const x::telem::TimeSpan READ_TIMEOUT = 50 * x::telem::MILLISECOND;

/// @brief Receiver reads the messages that the entries of a task receive on one
/// transport into their channels. One decoder matches each frame against the messages
/// of all entries, as if one entry read them all. Before its first read, and before the
/// first read after each reopen, it sends the start request of each entry in task
/// order. Each request of an entry goes out at its rate, in the frame kind that
/// frame_kind gives its message. It sends one request at a time, so replies on a shared
/// bus do not collide: the next request waits until a message that the ICD names as a
/// reply of the last one arrives, or until the reply time of its message passes, or
/// REPLY_TIME when the message states none. A start request does not wait. A frame that
/// no identifier, prefix, or match rule claims reads as the reply with no rule of the
/// request that waits. A frame whose bytes began to arrive before the request that
/// waits went out does not answer it: it ends no wait, and with no rule it reads as the
/// one message with no rule, or else as no message, with a warning when it is a late
/// reply. It is not safe for concurrent use.
class Receiver {
    /// @brief Outgoing is a request message, encoded and framed again at each send,
    /// and the frame kind that carries it.
    struct Outgoing {
        icd::Request request;
        transport::FrameKind kind = transport::FrameKind::TEXT;
    };

    /// @brief Request is a request that the poller sends at its rate.
    struct Request {
        Outgoing outgoing;
        /// @brief name names the message of the request in warnings.
        std::string name;
        /// @brief replies holds, for each message of reader by position, whether it
        /// answers the request.
        std::vector<bool> replies;
        /// @brief unclaimed is the position in reader of the one reply with no
        /// identifier, prefix, or match rule, or nothing when it names none or two.
        std::optional<std::size_t> unclaimed;
    };

    /// @brief framer splits the bytes into frames, and is null for datagrams with no
    /// framing, which each hold one message.
    std::unique_ptr<codec::framing::Framer> framer;
    bool datagram = false;
    icd::Reader reader;
    /// @brief requests holds the requests of each entry, in task order, in the order of
    /// the timings of poller.
    std::vector<Request> requests;
    Poller poller;
    /// @brief starts holds the start request of each entry that has one, in task
    /// order.
    std::vector<Outgoing> starts;
    /// @brief started is the number of start requests that went out since the receiver
    /// was created or the transport reopened.
    std::size_t started = 0;
    /// @brief arrived is the number of bytes written to the framer.
    std::uint64_t arrived = 0;
    /// @brief before is the value of arrived when the last request went out. A frame
    /// that starts in those bytes began before the request, so it does not answer it.
    std::uint64_t before = 0;
    /// @brief late is the request that still waited for its reply when the last
    /// request went out, or nothing.
    std::optional<std::size_t> late;
    /// @brief received is the time at which the bytes in the framer arrived.
    x::telem::Timestamp received;
    /// @brief stamp is the arrival time given to the last frame.
    x::telem::Timestamp stamp;
    /// @brief quiet is how long reads have waited with no bytes since the last bytes or
    /// the last drop of a partial frame.
    x::telem::TimeSpan quiet;
    transport::Clock now;
    /// @brief payload is scratch space for the encoded request.
    std::vector<std::uint8_t> payload;
    /// @brief framed is scratch space for the framed request.
    std::vector<std::uint8_t> framed;

    /// @brief encodes out, and puts it in the framing when the receiver has one.
    /// @returns the bytes to send, which stay valid until the next encode, and the
    /// error of the encoder or the framer.
    std::pair<std::span<const std::uint8_t>, x::errors::Error> encode(Outgoing &out);

    /// @brief reads payload, one frame, into fr, and sets warning to its decoding error
    /// when warning is empty. early is true when payload began to arrive before the
    /// request that waits went out, so it does not answer that request.
    void parse(
        std::span<const std::uint8_t> payload,
        x::telem::Frame &fr,
        common::Warning &warning,
        bool early = false
    );

    /// @brief decodes the frames of the framer into fr until n reaches BATCH, and sets
    /// warning to the first framing or decoding error when it is empty.
    /// @returns n plus the number of frames.
    std::size_t drain(std::size_t n, x::telem::Frame &fr, common::Warning &warning);

    /// @brief decodes up to BATCH frames from the framer into fr, and sets warning to
    /// the first framing or decoding error when it is empty. At the end of a datagram,
    /// the framer drops each partial frame and reads the frames after it, and then the
    /// receiver drops the bytes left with a warning.
    /// @returns the number of frames.
    std::size_t decode(x::telem::Frame &fr, common::Warning &warning);

    /// @brief drops the bytes that the framer holds.
    void drop();

    /// @brief drops the bytes in the framer after the error err of the transport.
    common::ReadResult fail(const x::errors::Error &err);

    /// @brief sends on t each start request that has not gone out since the receiver
    /// was created or the transport reopened.
    /// @returns the error of t, after which the request that failed and those after it
    /// stay due.
    x::errors::Error start(transport::Transport &t);

    /// @brief sends on t the request that has been due the longest, when no reply is
    /// due.
    /// @returns the longest that the next transport read can wait, and the error of t.
    std::pair<x::telem::TimeSpan, x::errors::Error> send(transport::Transport &t);

public:
    /// @brief creates a Receiver.
    /// @param entries the entries to read, in task order.
    /// @param icds the ICDs of entries, which must share one framing.
    /// @param channels the channels of the bindings of entries.
    /// @param enumerations the enumerations that the fields of icds link.
    /// @param datagram true when each transport read gives one datagram. A datagram
    /// with no framing holds one message.
    /// @param now is the steady clock that schedules the requests.
    /// @returns CONFIGURATION_ERROR when icds has no ICD that an entry names, a stream
    /// ICD has no framing, two ICDs frame the bytes differently, a request or a start
    /// request does not encode, the framing cannot hold one, or an icd::Reader of the
    /// messages of all entries fails to create. The reader fails when two or more
    /// messages read have no identifier, prefix, or match rule, and a request does not
    /// name each of them as its one reply with no rule.
    static std::pair<Receiver, x::errors::Error> create(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::vector<synnax::icd::ICD> &icds,
        const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
        const codec::Enumerations &enumerations,
        bool datagram,
        transport::Clock now = std::chrono::steady_clock::now
    );

    /// @brief returns each channel that the receiver writes, as
    /// icd::Reader::channels does.
    [[nodiscard]] std::vector<synnax::channel::Key> channels() const;

    /// @brief returns the channels of each time group of the receiver, as
    /// icd::Reader::time_groups does.
    [[nodiscard]] std::vector<std::vector<synnax::channel::Key>> time_groups() const;

    /// @brief describes the skipped fields that had no valid value, as
    /// icd::unseen_note does.
    [[nodiscard]] std::string unseen() const {
        return icd::unseen_note(this->reader.unseen());
    }

    /// @brief forgets which skipped fields had a valid value, as
    /// icd::Reader::reset_unseen does.
    void reset_unseen() { this->reader.reset_unseen(); }

    /// @brief tells the receiver that the transport reopened. It drops the bytes that
    /// it holds, including frames that no read has decoded yet, and sends each start
    /// request again at its next read.
    void reopen();

    /// @brief sends the start requests on t when they are due, then the request on t
    /// that has been due the longest when no reply to the last request is due, and
    /// then reads into fr up to BATCH frames: the frames left from the last read, or
    /// else the frames of the bytes that arrive on t within READ_TIMEOUT or before the
    /// next request. A frame takes the time its bytes arrived, or 1 ns after the last
    /// frame when that is later. After READ_TIMEOUT with no bytes, the framer drops a
    /// partial frame of a stream. A frame of no message adds nothing.
    /// @returns the error of t, after which the receiver drops the bytes in the framer.
    /// Line errors, overruns, and dropped messages of t, framing errors, and decoding
    /// errors come back as warnings.
    common::ReadResult read(transport::Transport &t, x::telem::Frame &fr);
};
}
