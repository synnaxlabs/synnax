// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <memory>
#include <mutex>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "client/cpp/framer/framer.h"
#include "client/cpp/framer/link.h"
#include "x/cpp/telem/uptime.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
/// @brief sets the event time of each series of fr to its age in res before sent, the
/// uptime of this host when the Core sent res, if the Core sent the ages. A series with
/// a negative age keeps an unknown event time.
void set_event_times(
    const x::telem::Frame &fr,
    const grpc::framer::StreamerResponse &res,
    const x::telem::TimeSpan sent
) {
    if (res.sent() == 0 || fr.series == nullptr) return;
    for (size_t i = 0; i < fr.series->size(); i++) {
        const auto it = res.ages().find(fr.channels->at(i));
        const std::int64_t age = it == res.ages().end() ? 0 : it->second;
        if (age < 0) continue;
        fr.series->at(i).event_time = sent - x::telem::TimeSpan(age);
    }
}
}

void StreamerConfig::to_proto(grpc::framer::StreamerRequest &f) const {
    f.mutable_keys()->Add(channels.begin(), channels.end());
    f.set_downsample_factor(downsample_factor);
    f.mutable_exclude_groups()->Add(
        this->exclude_groups.begin(),
        this->exclude_groups.end()
    );
    f.set_missed_requested(static_cast<bool>(this->on_missed));
}

std::pair<Streamer, x::errors::Error> Client::open_streamer(
    const StreamerConfig &config,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    auto [net_stream, err] = this->streamer_client->stream_cancellable(
        "/frame/stream",
        canceler
    );
    if (err) return {Streamer(), err};
    grpc::framer::StreamerRequest req;
    config.to_proto(req);
    if (!net_stream->send(req).ok()) net_stream->close_send();
    Codec codec(this->channel_client);
    codec.update_decode_only(config.channels);
    const auto [res, res_err] = net_stream->receive();
    auto streamer = Streamer(std::move(net_stream), config, res);
    streamer.codec = std::move(codec);
    streamer.versions = this->versions;
    return {std::move(streamer), res_err};
}

/// @brief the stream with the receiver that reads it.
struct Streamer::Conn {
    std::unique_ptr<StreamerStream> stream;
    /// @brief guards the sends on stream and send_closed, since read() asks for echoes.
    std::mutex mu;
    /// @brief true once the sending end closed. A send after that is not safe.
    bool send_closed = false;
    link::Receiver<grpc::framer::StreamerResponse> receiver;

    Conn(
        std::unique_ptr<StreamerStream> stream_,
        const grpc::framer::StreamerResponse &first
    ):
        stream(std::move(stream_)),
        receiver(
            {.receive = [this] { return this->stream->receive(); },
             .request_echo = [this] { this->request_echo(); },
             .cancel = [this] { this->stream->cancel(); },
             .uptime = x::telem::uptime,
             .answers_echoes = first.answers_echoes()},
            first
        ) {}

    void request_echo() {
        grpc::framer::StreamerRequest req;
        req.set_echo_requested(true);
        std::lock_guard lock(this->mu);
        if (this->send_closed) return;
        // A send fails only once the stream has ended, and the next receive gives the
        // cause.
        std::ignore = this->stream->send(req);
    }
};

Streamer::Streamer(
    std::unique_ptr<StreamerStream> stream,
    StreamerConfig config,
    const grpc::framer::StreamerResponse &first
):
    cfg(std::move(config)), conn(std::make_unique<Conn>(std::move(stream), first)) {}

Streamer::Streamer() = default;
Streamer::Streamer(Streamer &&) noexcept = default;
Streamer &Streamer::operator=(Streamer &&) noexcept = default;
Streamer::~Streamer() = default;

std::pair<x::telem::Frame, x::errors::Error> Streamer::read() {
    this->assert_open();
    const auto arrival = this->conn->receiver.receive();
    const auto &fr = arrival.msg;
    const auto &exc = arrival.err;
    if (!exc && fr.missed()) {
        if (this->cfg.on_missed) this->cfg.on_missed();
        return {x::telem::Frame(), x::errors::NIL};
    }
    if (!fr.buffer().empty()) {
        auto [frame, decode_err] = this->codec.decode(
            reinterpret_cast<const std::uint8_t *>(fr.buffer().data()),
            fr.buffer().size()
        );
        if (decode_err) return {std::move(frame), this->decode_error(decode_err)};
        set_event_times(frame, fr, arrival.sent);
        return {std::move(frame), x::errors::NIL};
    }
    if (exc) return {x::telem::Frame(), exc};
    auto [frame, proto_err] = x::telem::Frame::from_proto(fr.frame());
    if (proto_err) return {x::telem::Frame(), this->decode_error(proto_err)};
    set_event_times(frame, fr, arrival.sent);
    // The proto form carries the clocks that the stream did not name among its
    // channels, and from_proto already holds their time.
    std::lock_guard lock(*this->channels_mu);
    const auto requested = [this](const channel::Key key) {
        return std::ranges::contains(this->cfg.channels, key);
    };
    for (const auto &[key, _]: frame)
        if (!requested(key)) return {frame.keep(requested), x::errors::NIL};
    return {std::move(frame), x::errors::NIL};
}

x::errors::Error Streamer::decode_error(const x::errors::Error &err) const {
    if (this->versions == nullptr) return err;
    return this->versions->decode_error(err);
}

void Streamer::close_send() const {
    std::lock_guard lock(this->conn->mu);
    this->conn->send_closed = true;
    this->conn->stream->close_send();
}

x::errors::Error Streamer::close() const {
    this->close_send();
    return this->conn->receiver.drain().skip(freighter::ERR_EOF);
}

x::errors::Error Streamer::set_channels(const std::vector<channel::Key> &channels) {
    this->assert_open();
    if (const auto err = this->codec.update(channels)) return err;
    {
        std::lock_guard lock(*this->channels_mu);
        this->cfg.channels = channels;
    }
    grpc::framer::StreamerRequest req;
    this->cfg.to_proto(req);
    std::lock_guard lock(this->conn->mu);
    if (this->conn->send_closed) return freighter::STREAM_CLOSED;
    return this->conn->stream->send(req);
}

void Streamer::assert_open() const {
    if (closed) throw std::runtime_error("streamer is closed");
}
}
