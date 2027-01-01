// Copyright 2027 Synnax Labs, Inc.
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
#include "freighter/cpp/freighter.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/unit/unit.h"

namespace api::channel::pb {
class RetrieveResponse;
}

namespace grpc::channel {
class CreateRequest;
class CreateResponse;
class RetrieveRequest;
}

namespace synnax::channel {
/// @brief a unit that a channel has or had.
struct Unit {
    /// @brief the key of the unit in the units of its channel, or x::unit::NAMED_KEY
    /// for a unit that only its text names. A corrected label changes the text of a
    /// unit and keeps its key.
    UnitKey key = 0;
    /// @brief the text of the unit when the caller read it, such as "psi". Empty when
    /// it has none.
    std::string text;
    /// @brief the key of the first unit of the channel, when a writer names it.
    UnitKey first_key = 0;
    /// @brief the text of the first unit of the channel, when a writer names it. A
    /// reader from before the channel had a unit reads in it.
    std::string first_text;

    bool operator==(const Unit &) const = default;

    /// @returns true when only its text names the unit.
    [[nodiscard]] bool named() const { return this->key == x::unit::NAMED_KEY; }
};

const std::string SET_CHANNEL = "sy_channel_set";
const std::string DELETE_CHANNEL = "sy_channel_delete";

/// @brief freighter retrieve transport.
using RetrieveClient = freighter::
    UnaryClient<grpc::channel::RetrieveRequest, ::api::channel::pb::RetrieveResponse>;

/// @brief freighter create transport.
using CreateClient = freighter::
    UnaryClient<grpc::channel::CreateRequest, grpc::channel::CreateResponse>;

/// @returns the text that names the channel to a person: its name, or its handle when
/// it has no name.
[[nodiscard]] inline const std::string &display_name(const Channel &channel) {
    return channel.name.empty() ? channel.handle : channel.name;
}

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
        std::shared_ptr<CreateClient> create_client
    ):
        retrieve_client(std::move(retrieve_client)),
        create_client(std::move(create_client)) {}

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

    /// @brief creates a channel.
    /// @param name the name of the channel. The Core makes its handle from the name,
    /// and refuses a handle that another channel beside it has.
    /// @param data_type the data type of the channel.
    /// @param is_virtual whether the Core streams the samples of the channel without
    /// storing them.
    /// @returns a pair containing the created channel and an error where ok() is
    /// false if the channel could not be created. In the case of an error, the
    /// returned channel will be invalid. Use err.message() to get the error message
    /// or err.type() to get the error type.
    [[nodiscard]] std::pair<Channel, x::errors::Error> create(
        const std::string &name,
        const x::telem::DataType &data_type,
        bool is_virtual = false
    ) const;

    /// @brief deleted, because a key in the third position would convert to a true
    /// is_virtual.
    [[nodiscard]] std::pair<Channel, x::errors::Error> create(
        const std::string &name,
        const x::telem::DataType &data_type,
        Key key
    ) const = delete;

    /// @brief retrieves the channel with the given key.
    /// @param key the key of the channel.
    /// @param options the options of the retrieve.
    /// @returns the channel, and an error that matches NOT_FOUND when no channel has
    /// the key, or VALIDATION when options set a limit or a cursor.
    [[nodiscard]] std::pair<Channel, x::errors::Error>
    retrieve(Key key, const RetrieveOptions &options = {}) const;

    /// @brief looks up the channel at the given path in the Core. A path with no '.' is
    /// the channel with that handle at the top level. To look up a key, pass a Key. To
    /// read the path in one project, set the project of options.
    /// @param path the path of the channel. The path matches exactly.
    /// @param options the options of the retrieve.
    /// @returns the channel, and an error that matches NOT_FOUND when no channel is at
    /// the path, naming the paths of the channels with its handle that the caller can
    /// see, MULTIPLE_RESULTS when several projects hold a channel at the path and
    /// options set no project, auth::ERR_ACCESS_DENIED when the caller cannot retrieve
    /// the channel, or VALIDATION when options set a search term, an order, a cursor,
    /// or a limit.
    [[nodiscard]] std::pair<Channel, x::errors::Error>
    retrieve(const std::string &path, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the channels with the given keys. It takes no options, since
    /// a page or a search could hide a key that exists.
    /// @param keys the keys of the channels.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null leaves the retrieve to synnax::Config::canceler.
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
    /// @returns the channels, and an error that matches MULTIPLE_RESULTS when several
    /// projects hold a channel at a path and options set no project.
    [[nodiscard]] std::pair<std::vector<Channel>, x::errors::Error> retrieve(
        const std::vector<std::string> &paths,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief retrieves the channels that where selects.
    /// @param where the filter that the channels match. An empty filter matches all
    /// channels.
    /// @param options the options of the retrieve.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null leaves the retrieve to synnax::Config::canceler.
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
};
}
