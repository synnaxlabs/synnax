// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <memory>
#include <utility>

#include "client/cpp/framer/framer.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
grpc::framer::IteratorRequest new_request(const IteratorCommand command) {
    grpc::framer::IteratorRequest req;
    req.set_command(static_cast<std::int32_t>(command));
    return req;
}
}

std::pair<Iterator, x::errors::Error> Client::open_iterator(
    const IteratorConfig &cfg,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    auto [bounds, bounds_err] = cfg.bounds.to_proto();
    if (bounds_err) return {Iterator(), bounds_err};
    auto [net_stream, err] = this->iterator_client->stream_cancellable(
        "/frame/iterate",
        canceler
    );
    if (err) return {Iterator(), err};
    Codec codec(this->channel_client);
    codec.update_decode_only(cfg.channels);
    auto iter = Iterator(std::move(net_stream), std::move(codec), this->versions);
    iter.channels = cfg.channels;
    auto req = new_request(IteratorCommand::Open);
    req.mutable_keys()->Add(cfg.channels.begin(), cfg.channels.end());
    *req.mutable_bounds() = bounds;
    req.set_chunk_size(cfg.chunk_size);
    // The client uses the alignments of calculated samples only inside one frame.
    req.set_contiguous(true);
    if (auto [_, open_err] = iter.exec(req); open_err) return {Iterator(), open_err};
    return {std::move(iter), x::errors::NIL};
}

Iterator::Iterator(
    std::unique_ptr<IteratorStream> stream,
    Codec codec,
    std::shared_ptr<const connection::Versions> versions
):
    codec(std::move(codec)), stream(std::move(stream)), versions(std::move(versions)) {}

std::pair<bool, x::errors::Error> Iterator::next(const x::telem::TimeSpan &span) {
    auto req = new_request(IteratorCommand::Next);
    req.set_span(span.nanoseconds());
    return this->exec(req);
}

std::pair<bool, x::errors::Error> Iterator::prev(const x::telem::TimeSpan &span) {
    auto req = new_request(IteratorCommand::Prev);
    req.set_span(span.nanoseconds());
    return this->exec(req);
}

std::pair<bool, x::errors::Error> Iterator::seek_le(const x::telem::Timestamp &stamp) {
    auto req = new_request(IteratorCommand::SeekLe);
    req.set_stamp(stamp.nanoseconds());
    return this->exec(req);
}

std::pair<bool, x::errors::Error> Iterator::seek_ge(const x::telem::Timestamp &stamp) {
    auto req = new_request(IteratorCommand::SeekGe);
    req.set_stamp(stamp.nanoseconds());
    return this->exec(req);
}

std::pair<bool, x::errors::Error> Iterator::valid() {
    auto req = new_request(IteratorCommand::Valid);
    return this->exec(req);
}

x::errors::Error Iterator::close() const {
    this->stream->close_send();
    while (true)
        if (auto [_, recv_err] = this->stream->receive(); recv_err) {
            if (this->err) return this->err;
            return recv_err.skip(freighter::ERR_EOF);
        }
}

std::pair<bool, x::errors::Error> Iterator::exec(grpc::framer::IteratorRequest &req) {
    this->value = x::telem::Frame();
    if (this->err) return {false, this->err};
    // A send fails once the stream has ended, and the next receive returns the cause.
    if (const auto send_err = this->stream->send(req)) this->stream->close_send();
    while (true) {
        auto [res, recv_err] = this->stream->receive();
        if (recv_err) {
            this->err = recv_err;
            return {false, recv_err};
        }
        if (res.variant() == static_cast<std::int32_t>(IteratorResponseVariant::Ack))
            return {res.ack(), x::errors::NIL};
        if (const auto data_err = this->read_data(res)) {
            this->value = x::telem::Frame();
            this->err = data_err;
            return {false, data_err};
        }
    }
}

x::errors::Error Iterator::read_data(const grpc::framer::IteratorResponse &res) {
    std::pair<x::telem::Frame, x::errors::Error> decoded;
    if (!res.buffer().empty())
        decoded = this->codec.decode(
            reinterpret_cast<const std::uint8_t *>(res.buffer().data()),
            res.buffer().size()
        );
    else if (res.has_frame())
        decoded = x::telem::Frame::from_proto(res.frame());
    else
        return x::errors::NIL;
    auto &[fr, err] = decoded;
    if (err) {
        if (this->versions == nullptr) return err;
        return this->versions->decode_error(err);
    }
    if (fr.channels != nullptr) {
        this->value.reserve(this->value.size() + fr.size());
        for (std::size_t i = 0; i < fr.size(); i++) {
            const auto key = fr.channels->at(i);
            // The proto form carries the clocks that the read did not name among its
            // channels, and add_index_times already holds their time.
            if (!res.buffer().empty() || std::ranges::contains(this->channels, key))
                this->value.emplace(key, std::move(fr.series->at(i)));
        }
    }
    if (fr.times == nullptr) return x::errors::NIL;
    if (this->value.times == nullptr)
        this->value.times = std::make_unique<std::vector<x::telem::GroupTime>>();
    for (auto &t: *fr.times)
        this->value.times->push_back(std::move(t));
    return x::errors::NIL;
}
}
