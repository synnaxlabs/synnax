// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>
#include <vector>

#include "client/cpp/arc/json.gen.h"
#include "client/cpp/arc/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

#include "arc/cpp/graph/json.gen.h"
#include "arc/cpp/program/json.gen.h"
#include "arc/cpp/text/json.gen.h"
#include "core/pkg/api/arc/pb/arc.pb.h"
#include "core/pkg/transport/grpc/arc/arc.pb.h"

namespace synnax::arc {
/// @brief the name of the channel that carries the stored form of each calculation that
/// a commit sets.
const std::string CALCULATION_SET_CHANNEL = "sy_calculation_set";

/// @brief Freighter client for creating Arc programs.
using CreateClient = freighter::
    UnaryClient<grpc::arc::CreateRequest, grpc::arc::CreateResponse>;

/// @brief Freighter client for retrieving Arc programs.
using RetrieveClient = freighter::
    UnaryClient<grpc::arc::RetrieveRequest, ::api::arc::pb::RetrieveResponse>;

/// @brief Freighter client for compiling the calculations that channels read.
using CalculationsClient = freighter::
    UnaryClient<grpc::arc::CalculationsRequest, grpc::arc::CalculationsResponse>;

/// @brief the calculated channels that a program reads, compiled.
struct Calculations {
    /// @brief the calculated channels that the program reads, nested ones included,
    /// dependencies first.
    std::vector<Calculation> calculations;
    /// @brief every channel that the Core read to compile the calculations, including
    /// the ones that it left out. A change to any of them can change the calculations.
    std::vector<channel::Key> channels;
    /// @brief the requested channels whose calculation the Core left out, as its
    /// expression, or one that it reads, does not compile. A channel created or renamed
    /// to a name that such an expression uses can bring it back. channels does not
    /// include a name that resolves to no channel.
    std::vector<channel::Key> omitted;
};

/// @brief Client for managing Arc automation programs in a Synnax cluster.
/// @details Provides methods to create and retrieve Arc programs.
/// Arc programs can contain visual graph representations and/or text-based source code.
class Client {
public:
    /// @brief Constructs an empty Arc client (invalid).
    Client() = default;

    /// @brief Constructs an Arc client with the given transport clients.
    /// @param retrieve_client Client for retrieving Arc programs.
    /// @param create_client Client for creating Arc programs.
    /// @param calculations_client Client for compiling calculations.
    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<CreateClient> create_client,
        std::shared_ptr<CalculationsClient> calculations_client
    );

    /// @brief Creates a new Arc program in the Synnax cluster.
    /// @param arc The Arc program to create. The key will be assigned by the server.
    /// @modifies arc Assigns a unique key to the Arc program.
    /// @returns An error if the Arc program could not be created.
    [[nodiscard]] x::errors::Error create(Arc &arc) const;

    /// @brief Creates multiple Arc programs in the Synnax cluster.
    /// @details More efficient than calling create() individually and provides
    /// atomicity.
    /// @param arcs Vector of Arc programs to create.
    /// @modifies arcs Assigns unique keys to each Arc program.
    /// @returns An error if the Arc programs could not be created.
    [[nodiscard]] x::errors::Error create(std::vector<Arc> &arcs) const;

    /// @brief Creates a new Arc program with the given name.
    /// @param name Human-readable name for the Arc program.
    /// @returns A pair containing the created Arc program and an error.
    /// In case of error, the returned Arc will be invalid.
    [[nodiscard]] std::pair<Arc, x::errors::Error>
    create(const std::string &name) const;

    /// @brief retrieves the Arc program with the given key.
    /// @param key the key of the Arc program.
    /// @param options the options of the retrieve.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null means the retrieve cannot be cancelled.
    /// @returns the Arc program, and an error that matches NOT_FOUND when no program
    /// has the key.
    [[nodiscard]] std::pair<Arc, x::errors::Error> retrieve(
        const Key &key,
        const RetrieveOptions &options = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief retrieves the Arc program with the given name.
    /// @param name the name of the Arc program.
    /// @param options the options of the retrieve.
    /// @returns the Arc program, and an error that matches NOT_FOUND when no program
    /// has the name, or MULTIPLE_RESULTS when more than one does.
    [[nodiscard]] std::pair<Arc, x::errors::Error>
    retrieve(const std::string &name, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the Arc programs with the given keys.
    /// @param keys the keys of the Arc programs.
    /// @param options the options of the retrieve.
    /// @returns the programs for the keys that exist, and an error if one occurred.
    [[nodiscard]] std::pair<std::vector<Arc>, x::errors::Error>
    retrieve(const std::vector<Key> &keys, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the Arc programs with the given names.
    /// @param names the names of the Arc programs.
    /// @param options the options of the retrieve.
    /// @returns the programs for the names that exist, and an error if one occurred.
    [[nodiscard]] std::pair<std::vector<Arc>, x::errors::Error> retrieve(
        const std::vector<std::string> &names,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief retrieves the Arc programs that where selects.
    /// @param where the filter that the programs match. An empty filter matches all
    /// programs.
    /// @param options the options of the retrieve.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null means the retrieve cannot be cancelled.
    [[nodiscard]] std::pair<std::vector<Arc>, x::errors::Error> retrieve(
        const Where &where,
        const RetrieveOptions &options = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief retrieves the one Arc program that where selects.
    /// @param where the filter that the program matches.
    /// @param options the options of the retrieve.
    /// @param canceler ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null means the retrieve cannot be cancelled.
    /// @returns the Arc program, and an error that matches NOT_FOUND when no program
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Arc, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

    /// @brief compiles the calculated channels that a program reading channels needs.
    /// A channel that does not exist is left out.
    /// @param channels the keys of the channels that the program reads.
    /// @returns the calculations, and an error that matches access denied when the
    /// subject cannot retrieve a channel in them. That includes each nested calculated
    /// channel and the index the Core creates for it, named `<channel>_time`.
    [[nodiscard]] std::pair<Calculations, x::errors::Error>
    calculations(const std::vector<channel::Key> &channels) const;

private:
    /// @brief Client for retrieving Arc programs.
    std::shared_ptr<RetrieveClient> retrieve_client;

    /// @brief Client for creating Arc programs.
    std::shared_ptr<CreateClient> create_client;

    /// @brief Client for compiling calculations.
    std::shared_ptr<CalculationsClient> calculations_client;
};

}
