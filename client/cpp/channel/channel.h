// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/connection/versions.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"

#include "core/pkg/api/channel/pb/channel.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"

namespace synnax::channel {
const std::string SET_CHANNEL = "sy_channel_set";
const std::string DELETE_CHANNEL = "sy_channel_delete";

/// @brief freighter retrieve transport.
using RetrieveClient = freighter::
    UnaryClient<grpc::channel::RetrieveRequest, ::api::channel::pb::RetrieveResponse>;

/// @brief freighter create transport.
using CreateClient = freighter::
    UnaryClient<grpc::channel::CreateRequest, grpc::channel::CreateResponse>;

/// @brief creates a vector of channel keys from a variadic list of channels.
template<typename... Channels>
std::vector<Key> keys_from_channels(const Channels &...channels) {
    std::vector<Key> keys;
    keys.reserve(sizeof...(channels));
    (keys.push_back(channels.key), ...);
    return keys;
}

/// @brief creates a vector of channel keys from a vector of channels.
inline std::vector<Key> keys_from_channels(const std::vector<Channel> &channels) {
    std::vector<Key> keys;
    keys.reserve(channels.size());
    for (const auto &channel: channels)
        keys.push_back(channel.key);
    return keys;
}

inline std::unordered_map<Key, Channel>
map_channel_keys(const std::vector<Channel> &channels) {
    std::unordered_map<Key, Channel> map;
    map.reserve(channels.size());
    for (const auto &channel: channels)
        map[channel.key] = channel;
    return map;
}

/// @brief creates and retrieves channels in a Synnax cluster.
class Client {
public:
    Client() = default;

    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<CreateClient> create_client,
        std::shared_ptr<const connection::Versions> versions
    ):
        retrieve_client(std::move(retrieve_client)),
        create_client(std::move(create_client)),
        versions(std::move(versions)) {}

    /// @brief Creates the given channel in the Synnax cluster.
    /// @param channel The channel to create.
    /// @modifies channel Assigns a unique key to the channel.
    /// @returns an error where ok() is false if the channel could not be created.
    /// Use err.message() to get the error message or err.type() to get the error
    /// type.
    [[nodiscard]] x::errors::Error create(Channel &channel) const;

    /// @brief creates the given channels in the Synnax cluster.
    /// @details More efficient than calling create on each channel individually,
    /// and also provides atomicity guarantees.
    /// @modifies channels Assigns a unique key to each channel.
    /// @returns an error where ok() is false if the channels could not be created.
    /// Use err.message() to get the error message or err.type() to get the error
    /// type.
    [[nodiscard]] x::errors::Error create(std::vector<Channel> &channels) const;

    /// @brief creates a new index or indexed channel.
    /// @param name a human-readable name for the channel.
    /// @param data_type the data type of the channel.
    /// @param index the index of the channel.
    /// @param is_index whether the channel is an index channel.
    /// @returns a pair containing the created channel and an error where ok() is
    /// false if the channel could not be created. In the case of an error, the
    /// returned channel will be invalid. Use err.message() to get the error message
    /// or err.type() to get the error type.
    [[nodiscard]] std::pair<Channel, x::errors::Error> create(
        const std::string &name,
        const x::telem::DataType &data_type,
        Key index,
        bool is_index = false
    ) const;

    [[nodiscard]] std::pair<Channel, x::errors::Error> create(
        const std::string &name,
        const x::telem::DataType &data_type,
        bool is_virtual = true
    ) const;

    /// @brief retrieves the channel with the given key.
    /// @param key the key of the channel.
    /// @param options the options of the retrieve.
    /// @returns the channel, and an error that matches NOT_FOUND when no channel has
    /// the key, or VALIDATION when options set a limit or a cursor.
    [[nodiscard]] std::pair<Channel, x::errors::Error>
    retrieve(Key key, const RetrieveOptions &options = {}) const;

    /// @brief looks up the channel at the given path in the Core. A path with no '.' is
    /// the channel of that name at the top level, and a path that holds only digits is
    /// a key.
    /// @param path the path of the channel. The path matches exactly.
    /// @param options the options of the retrieve.
    /// @returns the channel, and an error that matches NOT_FOUND when no channel is at
    /// the path, naming the paths of the channels of its name that the caller can see,
    /// auth::ERR_ACCESS_DENIED when the caller cannot retrieve the channel, or
    /// VALIDATION when options set a search term, an order, a cursor, or a limit.
    [[nodiscard]] std::pair<Channel, x::errors::Error>
    retrieve(const std::string &path, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the channels with the given keys. It takes no options, since
    /// a page or a search could hide a key that exists.
    /// @param keys the keys of the channels.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null means the retrieve cannot be cancelled.
    /// @returns the channels in the order of keys, and a NOT_FOUND error that names
    /// every key without a channel.
    [[nodiscard]] std::pair<std::vector<Channel>, x::errors::Error> retrieve(
        const std::vector<Key> &keys,
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief retrieves the channels at the given paths. The Core reads each path as
    /// the single-path retrieve does, and a path with no channel is left out.
    /// @param paths the paths of the channels.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Channel>, x::errors::Error> retrieve(
        const std::vector<std::string> &paths,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief retrieves the channels that where selects.
    /// @param where the filter that the channels match. An empty filter matches all
    /// channels.
    /// @param options the options of the retrieve.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null means the retrieve cannot be cancelled.
    [[nodiscard]] std::pair<std::vector<Channel>, x::errors::Error> retrieve(
        const Where &where,
        const RetrieveOptions &options = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief retrieves the one channel that where selects.
    /// @param where the filter that the channel matches.
    /// @param options the options of the retrieve.
    /// @returns the channel, and an error that matches NOT_FOUND when no channel
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Channel, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

private:
    /// @brief transport for retrieving channels.
    std::shared_ptr<RetrieveClient> retrieve_client;
    /// @brief transport for creating channels.
    std::shared_ptr<CreateClient> create_client;
    std::shared_ptr<const connection::Versions> versions;
};
}
