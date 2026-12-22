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

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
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
        return {this->drop_shown(std::move(frame)), x::errors::NIL};
    }
    if (exc) return {x::telem::Frame(), exc};
    auto [frame, proto_err] = x::telem::Frame::from_proto(fr.frame());
    if (proto_err) return {x::telem::Frame(), this->decode_error(proto_err)};
    // The proto form carries the clocks that the stream did not name among its
    // channels, and from_proto already holds their time.
    std::lock_guard lock(*this->channels_mu);
    const auto requested = [this](const channel::Key key) {
        return std::ranges::contains(this->cfg.channels, key);
    };
    for (const auto &[key, _]: frame)
        if (!requested(key))
            return {this->drop_shown(frame.keep(requested)), x::errors::NIL};
    return {this->drop_shown(std::move(frame)), x::errors::NIL};
}

x::telem::Frame Streamer::drop_shown(x::telem::Frame &&frame) {
    // Alignments compare only inside one domain. A series of another domain is new.
    const auto was_shown = [this](const x::telem::Series &index) {
        const auto it = this->shown.find(index.clock);
        return it != this->shown.end() &&
               index.alignment.domain_index() == it->second.domain_index() &&
               index.alignment.uint64() < it->second.uint64();
    };
    std::vector<channel::Key> repeated;
    if (frame.times != nullptr)
        for (const auto &[_, series]: *frame.times)
            if (was_shown(series)) repeated.push_back(series.clock);
    for (const auto &[key, series]: frame) {
        if (key == 0 || series.clock != key || was_shown(series)) continue;
        std::erase(repeated, key);
        this->shown[key] = x::telem::Alignment(
            series.alignment.uint64() + series.size()
        );
    }
    if (repeated.empty()) return std::move(frame);
    return std::move(frame).keep([&repeated](const channel::Key key) {
        return !std::ranges::contains(repeated, key);
    });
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
