// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/framer/framer.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
void select_units(const Units &units, grpc::framer::UnitSelection &selection) {
    for (const auto &[key, unit]: units)
        if (unit.named())
            (*selection.mutable_texts())[key] = unit.text;
        else
            (*selection.mutable_keys())[key] = unit.key;
}

void StreamerConfig::set_channels(
    const std::vector<channel::Key> &channels,
    const Units &units
) {
    const std::unordered_set keys(channels.begin(), channels.end());
    std::erase_if(this->units, [&](const auto &u) { return !keys.contains(u.first); });
    for (const auto &[key, unit]: units)
        if (keys.contains(key)) this->units.insert_or_assign(key, unit);
    this->channels = channels;
}

void StreamerConfig::to_proto(grpc::framer::StreamerRequest &f) const {
    f.mutable_keys()->Add(channels.begin(), channels.end());
    f.set_downsample_factor(downsample_factor);
    f.mutable_exclude_groups()->Add(
        this->exclude_groups.begin(),
        this->exclude_groups.end()
    );
    f.set_missed_requested(static_cast<bool>(this->on_missed));
    if (!this->units.empty()) select_units(this->units, *f.mutable_units());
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
    return this->codec.decode_buffer(res.buffer());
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

x::errors::Error
Streamer::set_channels(const std::vector<channel::Key> &channels, const Units &units) {
    if (const auto err = this->codec.update(channels)) return err;
    this->cfg.set_channels(channels, units);
    grpc::framer::StreamerRequest req;
    this->cfg.to_proto(req);
    return this->stream->send(req);
}
}
