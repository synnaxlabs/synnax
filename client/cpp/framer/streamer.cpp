// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <mutex>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/framer/framer.h"
#include "x/cpp/telem/uptime.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
/// @brief sets the event time of each series of fr to its age in res before now, if the
/// Core sent the ages. A series with a negative age keeps an unknown event time.
void set_event_times(
    const x::telem::Frame &fr,
    const grpc::framer::StreamerResponse &res
) {
    if (res.sent() == 0 || fr.series == nullptr) return;
    const auto now = x::telem::uptime();
    for (size_t i = 0; i < fr.series->size(); i++) {
        const auto it = res.ages().find(fr.channels->at(i));
        const std::int64_t age = it == res.ages().end() ? 0 : it->second;
        if (age < 0) continue;
        fr.series->at(i).event_time = now - x::telem::TimeSpan(age);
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
    auto [_, res_err] = net_stream->receive();
    auto streamer = Streamer(std::move(net_stream), config);
    streamer.codec = std::move(codec);
    streamer.versions = this->versions;
    return {std::move(streamer), res_err};
}

Streamer::Streamer(std::unique_ptr<StreamerStream> stream, StreamerConfig config):
    cfg(std::move(config)), stream(std::move(stream)) {}

std::pair<x::telem::Frame, x::errors::Error> Streamer::read() {
    this->assert_open();
    auto [fr, exc] = this->stream->receive();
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
        set_event_times(frame, fr);
        return {std::move(frame), x::errors::NIL};
    }
    if (exc) return {x::telem::Frame(), exc};
    auto [frame, proto_err] = x::telem::Frame::from_proto(fr.frame());
    if (proto_err) return {x::telem::Frame(), this->decode_error(proto_err)};
    set_event_times(frame, fr);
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
    this->stream->close_send();
}

x::errors::Error Streamer::close() const {
    this->close_send();
    while (true)
        if (auto [_, err] = this->stream->receive(); err)
            return err.skip(freighter::ERR_EOF);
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
    return this->stream->send(req);
}

void Streamer::assert_open() const {
    if (closed) throw std::runtime_error("streamer is closed");
}
}
