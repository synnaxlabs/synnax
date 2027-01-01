// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <memory>
#include <random>
#include <string>
#include <vector>

#include "client/cpp/synnax.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

/// @brief the task type to give a task whose type does not matter to the test. The
/// cluster rejects a task whose type owns no configuration store, so a test cannot
/// invent one. Every field of this type's configuration is defaulted, so an empty
/// configuration is accepted; a test that needs the configuration hash to change can
/// vary "rate".
inline const std::string SYNTHETIC_TASK_TYPE = "opc_scan";

/// @brief a second synthetic task type, for the few tests that need two the cluster
/// tells apart at the same time. Its configuration has the same shape.
inline const std::string ALT_SYNTHETIC_TASK_TYPE = "labjack_scan";

/// @brief returns the config of the Core that tests connect to: SYNNAX_TEST_HOST and
/// SYNNAX_TEST_PORT when set, else localhost:9090, in insecure mode, as the root user
/// with the test password.
/// @throws std::runtime_error if SYNNAX_TEST_PORT is not a port number.
extern synnax::Config test_client_config();

/// @brief instantiates a new client for the Core named by test_client_config.
extern synnax::Synnax new_test_client();

/// @brief returns a frame client that sends to 127.0.0.1:port without a login, so its
/// first request is the open under test.
synnax::framer::Client unauthenticated_framer_client(uint16_t port);

/// @returns the config of a client for the Core named by test_client_config that signs
/// in as the rack with key, through a new API key that client creates.
extern synnax::Config
rack_client_config(const synnax::Synnax &client, synnax::rack::Key key);

/// @brief creates a new random generator for a test suite, and outputs the seed to
/// stdout for reproducibility.
extern std::mt19937 random_generator(const std::string &suite_name);

/// @brief creates a new unique channel name for a test.
/// @param base_name the base name of the channel.
/// @return a unique channel name.
extern std::string make_unique_channel_name(const std::string &base_name);

/// @brief returns prefix with a suffix that no other call returns, for a record whose
/// name must be unique in the Core.
std::string make_unique_name(const std::string &prefix);

/// @brief creates a virtual channel with a unique name that starts with name.
synnax::channel::Channel create_virtual_channel(
    const synnax::Synnax &client,
    const x::telem::DataType &data_type = x::telem::FLOAT32_T,
    const std::string &name = "virtual"
);

/// @brief creates a channel that the Core stores. A writer gives its time by group.
synnax::channel::Channel create_stored_channel(
    const synnax::Synnax &client,
    const x::telem::DataType &data_type = x::telem::FLOAT32_T
);

/// @brief a channel transport that answers from a list of responses.
using ChannelRetrieve = freighter::testutil::
    UnaryClient<grpc::channel::RetrieveRequest, ::api::channel::pb::RetrieveResponse>;

/// @returns a transport that answers as many retrieves as calls says, each with
/// channels, and throws on the next one.
std::shared_ptr<ChannelRetrieve> channel_retrieve(
    const std::vector<synnax::channel::Channel> &channels,
    std::size_t calls = 1
);

/// @brief sends body to the Core's HTTP API at path as the test user, for a route that
/// the C++ client does not have.
/// @returns the body of the response, and an error when the Core does not answer 200.
std::pair<x::json::json, x::errors::Error>
post_api(const std::string &path, const x::json::json &body);

/// @brief creates a calculation that returns expression, with a virtual output named
/// name.
/// @returns the output channel of the calculation.
std::pair<synnax::channel::Channel, x::errors::Error> create_calculated_channel(
    const synnax::Synnax &client,
    const std::string &name,
    const std::string &expression
);

/// @brief returns the config of a writer on keys that starts at start and holds
/// absolute authority on each key, under a subject with the given name.
synnax::framer::WriterConfig absolute_writer_config(
    const std::vector<synnax::channel::Key> &keys,
    x::telem::Timestamp start,
    const std::string &subject = "test_writer"
);

/// @brief returns the config of absolute_writer_config with keys in one time group.
synnax::framer::WriterConfig timed_writer_config(
    const std::vector<synnax::channel::Key> &keys,
    x::telem::Timestamp start,
    const std::string &subject = "test_writer"
);

/// @brief asserts that actual holds the same channels, series, and times as expected,
/// in any channel or time group order.
/// @param expected the frame to compare against.
/// @param actual the frame being checked.
void assert_frames_equal(
    const x::telem::Frame &expected,
    const x::telem::Frame &actual
);
