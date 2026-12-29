// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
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
    Codec codec(this->channel_client, this->versions);
    codec.update_decode_only(config.channels);
    auto [_, res_err] = net_stream->receive();
    return {Streamer(std::move(net_stream), config, std::move(codec)), res_err};
}

Streamer::Streamer(
    std::unique_ptr<StreamerStream> stream,
    StreamerConfig config,
    Codec codec
):
    cfg(std::move(config)), codec(std::move(codec)), stream(std::move(stream)) {}

std::pair<x::telem::Frame, x::errors::Error> Streamer::read() {
    const auto [res, err] = this->stream->receive();
    if (err) return {x::telem::Frame(), err};
    if (res.missed() && this->cfg.on_missed) this->cfg.on_missed();
    auto [frame, decode_err] = this->codec.decode_buffer(res.buffer());
    if (decode_err) return {std::move(frame), decode_err};
    set_event_times(frame, res);
    return {std::move(frame), x::errors::NIL};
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
    if (const auto err = this->codec.update(channels)) return err;
    this->cfg.channels = channels;
    grpc::framer::StreamerRequest req;
    this->cfg.to_proto(req);
    return this->stream->send(req);
}
}
