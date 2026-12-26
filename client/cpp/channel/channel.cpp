// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/channel/json.gen.h"
#include "client/cpp/channel/proto.gen.h"
#include "client/cpp/errors/errors.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"

#include "core/pkg/api/channel/pb/channel.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"

namespace synnax::channel {
x::errors::Error Client::create(Channel &channel) const {
    auto req = grpc::channel::CreateRequest();
    auto [pb, pb_err] = channel.to_proto();
    if (pb_err) return pb_err;
    *req.add_channels() = pb;
    auto [res, err] = create_client->send("/channel/create", req);
    if (err) return err;
    if (res.channels_size() == 0) return errors::unexpected_missing_error("channel");
    auto [ch, parse_err] = Channel::from_proto(res.channels(0));
    if (parse_err) return parse_err;
    channel = ch;
    return x::errors::NIL;
}

std::pair<Channel, x::errors::Error> Client::create(
    const std::string &name,
    const x::telem::DataType &data_type,
    const bool is_virtual
) const {
    auto ch = Channel{
        .name = name,
        .data_type = data_type,
        .is_virtual = is_virtual,
    };
    auto err = create(ch);
    return {ch, err};
}

x::errors::Error Client::create(std::vector<Channel> &channels) const {
    auto req = grpc::channel::CreateRequest();
    req.mutable_channels()->Reserve(static_cast<int>(channels.size()));
    for (const auto &ch: channels) {
        auto [pb, pb_err] = ch.to_proto();
        if (pb_err) return pb_err;
        *req.add_channels() = pb;
    }
    auto [res, exc] = create_client->send("/channel/create", req);
    if (exc) return exc;
    for (auto i = 0; i < res.channels_size(); i++) {
        auto [ch, err] = Channel::from_proto(res.channels(i));
        if (err) return err;
        channels[i] = ch;
    }
    return x::errors::NIL;
}

std::pair<Channel, x::errors::Error>
Client::retrieve(const Key key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<Channel, x::errors::Error>
Client::retrieve(const std::string &path, const RetrieveOptions &options) const {
    RetrieveOptions strict = options;
    strict.strict = true;
    auto [channels, err] = this->retrieve(Where{.path = path}, strict);
    if (err) return {Channel{}, err};
    return {std::move(channels[0]), x::errors::NIL};
}

std::pair<std::vector<Channel>, x::errors::Error> Client::retrieve(
    const std::vector<Key> &keys,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    auto [channels, err] = this->retrieve(Where{.key = keys}, {}, canceler);
    if (err) return {{}, err};
    // Callers bind the channels to keys by position, so a missing key is an error.
    const auto by_key = map_channel_keys(channels);
    std::vector<Channel> ordered;
    ordered.reserve(keys.size());
    std::vector<std::string> missing;
    for (const auto key: keys)
        if (const auto it = by_key.find(key); it != by_key.end())
            ordered.push_back(it->second);
        else
            missing.push_back(std::to_string(key));
    if (!missing.empty())
        return {
            {},
            errors::not_found_error(
                "channels",
                "keys " + x::strings::join(missing, ", ")
            )
        };
    return {std::move(ordered), x::errors::NIL};
}

std::pair<std::vector<Channel>, x::errors::Error> Client::retrieve(
    const std::vector<std::string> &paths,
    const RetrieveOptions &options
) const {
    RetrieveOptions with_path = options;
    with_path.include_path = true;
    auto [channels, err] = this->retrieve(Where{.path = paths}, with_path);
    if (err) return {{}, err};
    std::unordered_set<std::string> seen;
    for (auto &ch: channels) {
        if (ch.path.has_value() && !seen.insert(ch.path.value()).second) {
            // The Core writes the error, since it names the project of each channel.
            const auto path_err = this->retrieve(
                                          ch.path.value(),
                                          {.project = options.project}
            )
                                      .second;
            if (path_err) return {{}, path_err};
        }
        if (!options.include_path) ch.path.reset();
    }
    return {std::move(channels), x::errors::NIL};
}

std::pair<std::vector<Channel>, x::errors::Error> Client::retrieve(
    const Where &where,
    const RetrieveOptions &options,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    auto [pb_req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {{}, pb_err};
    grpc::channel::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = pb_req;
    auto [res, err] = this->retrieve_client
                          ->send_cancellable("/channel/retrieve", grpc_req, canceler);
    if (err) return {{}, err};
    auto [decoded, proto_err] = RetrieveResponse::from_proto(res);
    if (proto_err) return {{}, proto_err};
    return {std::move(decoded.channels), x::errors::NIL};
}

std::pair<Channel, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Channel{}, errors::paged_one_error()};
    auto [channels, err] = this->retrieve(where, options);
    if (err) return {Channel{}, err};
    if (const auto one_err = errors::check_one(
            "channel",
            where.to_json(),
            options.search_term,
            channels.size()
        ))
        return {Channel{}, one_err};
    return {std::move(channels[0]), x::errors::NIL};
}
}
