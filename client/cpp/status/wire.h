// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <utility>
#include <vector>

#include "client/cpp/status/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

namespace api::status::pb {
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::status {
class DeleteRequest;
class RetrieveRequest;
class SetByKeyOrNameRequest;
class SetByKeyOrNameResponse;
class SetRequest;
class SetResponse;
}

namespace synnax::status {
/// @brief Freighter retrieve transport.
using RetrieveClient = freighter::
    UnaryClient<grpc::status::RetrieveRequest, ::api::status::pb::RetrieveResponse>;

/// @brief Freighter set transport.
using SetClient = freighter::
    UnaryClient<grpc::status::SetRequest, grpc::status::SetResponse>;

/// @brief Freighter delete transport.
using DeleteClient = freighter::
    UnaryClient<grpc::status::DeleteRequest, google::protobuf::Empty>;

/// @brief Freighter set-by-key-or-name transport.
using SetByKeyOrNameClient = freighter::UnaryClient<
    grpc::status::SetByKeyOrNameRequest,
    grpc::status::SetByKeyOrNameResponse>;

namespace wire {
/// @brief sends status to the Core and replaces it with the status the Core stored.
/// @returns an error if the status does not convert, the send fails, or the
/// response holds no status.
[[nodiscard]] x::errors::Error set(SetClient &client, Status<x::json::json> &status);

/// @brief sends statuses to the Core in one request, and replaces each with the
/// status the Core stored.
/// @returns the number of leading statuses that the response replaced, and an error
/// that names the key of a status that does not convert.
[[nodiscard]] std::pair<std::size_t, x::errors::Error>
set(SetClient &client, std::vector<Status<x::json::json>> &statuses);

/// @brief retrieves the statuses that where selects.
[[nodiscard]] std::pair<std::vector<Status<x::json::json>>, x::errors::Error>
retrieve(RetrieveClient &client, const Where &where, const RetrieveOptions &options);
}
}
