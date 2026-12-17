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
#include <memory>
#include <optional>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/errors/errors.h"
#include "client/cpp/resource/id.h"
#include "client/cpp/status/json.gen.h"
#include "client/cpp/status/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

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

const std::string STATUS_SET_CHANNEL_NAME = "sy_status_set";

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

/// @brief Result of Client::set_by_key_or_name.
struct SetByKeyOrNameResult {
    /// @brief The resulting status key.
    std::string key;
    /// @brief True when the by-name path matched multiple rows; the first by key
    /// order was updated.
    bool multiple_matches = false;
};

/// @brief Client for creating, retrieving, and deleting statuses in a Synnax cluster.
class Client {
public:
    Client() = default;

    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<SetClient> set_client,
        std::shared_ptr<DeleteClient> delete_client,
        std::shared_ptr<SetByKeyOrNameClient> set_by_key_or_name_client
    ):
        retrieve_client(std::move(retrieve_client)),
        set_client(std::move(set_client)),
        delete_client(std::move(delete_client)),
        set_by_key_or_name_client(std::move(set_by_key_or_name_client)) {}

    /// @brief Creates or updates the given status in the Synnax cluster.
    /// @tparam Details The type of custom details for the status.
    /// @param status The status to create or update.
    /// @modifies status May update the key if auto-generated.
    /// @returns An error where ok() is false if the status could not be created.
    template<typename Details = x::json::json>
    [[nodiscard]] x::errors::Error set(synnax::status::Status<Details> &status) const {
        if constexpr (std::is_same_v<Details, x::json::json>)
            return this->set_json(status);
        else {
            auto j = to_json_details(status);
            if (auto err = this->set_json(j)) return err;
            status = from_json_details<Details>(std::move(j));
            return x::errors::NIL;
        }
    }

    /// @brief Creates or updates the given statuses in the Synnax cluster.
    /// @tparam Details The type of custom details for the statuses.
    /// @details More efficient than calling set on each status individually.
    /// @param statuses The statuses to create or update.
    /// @modifies statuses May update keys if auto-generated.
    /// @returns An error where ok() is false if the statuses could not be created. A
    /// status that does not convert to protobuf sends none of the batch and names the
    /// offending status key in the error.
    template<typename Details = x::json::json>
    [[nodiscard]] x::errors::Error
    set(std::vector<synnax::status::Status<Details>> &statuses) const {
        if constexpr (std::is_same_v<Details, x::json::json>)
            return this->set_json(statuses).second;
        else {
            std::vector<Status<x::json::json>> j;
            j.reserve(statuses.size());
            for (const auto &s: statuses)
                j.push_back(to_json_details(s));
            const auto [n, err] = this->set_json(j);
            for (std::size_t i = 0; i < n; i++)
                statuses[i] = from_json_details<Details>(std::move(j[i]));
            return err;
        }
    }

    /// @brief retrieves the status with the given key.
    /// @tparam Details the type of the custom details of the status.
    /// @param key the key of the status.
    /// @param options the options of the retrieve.
    /// @returns the status, and an error that matches NOT_FOUND when no status has the
    /// key.
    template<typename Details = x::json::json>
    [[nodiscard]] std::pair<synnax::status::Status<Details>, x::errors::Error>
    retrieve(const std::string &key, const RetrieveOptions &options = {}) const {
        return this->retrieve<Details>(Where{.key = key}, x::filter::one, options);
    }

    /// @brief retrieves the statuses with the given keys.
    /// @tparam Details the type of the custom details of the statuses.
    /// @param keys the keys of the statuses.
    /// @param options the options of the retrieve.
    /// @returns the statuses for the keys that exist, and an error if one occurred.
    template<typename Details = x::json::json>
    [[nodiscard]] std::
        pair<std::vector<synnax::status::Status<Details>>, x::errors::Error>
        retrieve(
            const std::vector<std::string> &keys,
            const RetrieveOptions &options = {}
        ) const {
        return this->retrieve<Details>(Where{.key = keys}, options);
    }

    /// @brief retrieves the statuses that where selects.
    /// @tparam Details the type of the custom details of the statuses.
    /// @param where the filter that the statuses match. An empty filter matches all
    /// statuses.
    /// @param options the options of the retrieve.
    template<typename Details = x::json::json>
    [[nodiscard]] std::
        pair<std::vector<synnax::status::Status<Details>>, x::errors::Error>
        retrieve(const Where &where, const RetrieveOptions &options = {}) const {
        auto [j, err] = this->retrieve_json(where, options);
        if constexpr (std::is_same_v<Details, x::json::json>)
            return {std::move(j), err};
        else {
            if (err) return {std::vector<synnax::status::Status<Details>>(), err};
            std::vector<synnax::status::Status<Details>> statuses;
            statuses.reserve(j.size());
            for (auto &s: j)
                statuses.push_back(from_json_details<Details>(std::move(s)));
            return {statuses, x::errors::NIL};
        }
    }

    /// @brief retrieves the status that owner holds.
    /// @tparam Details the type of the custom details of the status.
    /// @param owner the resource whose status to retrieve.
    /// @param options the options of the retrieve.
    /// @returns the status, and an error that matches NOT_FOUND when owner holds no
    /// status.
    template<typename Details = x::json::json>
    [[nodiscard]] std::pair<synnax::status::Status<Details>, x::errors::Error>
    retrieve_by_owner(
        const synnax::resource::ID &owner,
        const RetrieveOptions &options = {}
    ) const {
        return this->retrieve<Details>(Where{.owners = owner}, x::filter::one, options);
    }

    /// @brief retrieves the one status that where selects.
    /// @tparam Details the type of the custom details of the status.
    /// @param where the filter that the status matches.
    /// @param options the options of the retrieve.
    /// @returns the status, and an error that matches NOT_FOUND when no status
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    template<typename Details = x::json::json>
    [[nodiscard]] std::pair<synnax::status::Status<Details>, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const {
        return errors::retrieve_one("status", where, options, [&] {
            return this->retrieve<Details>(where, options);
        });
    }

    /// @brief Deletes a status with the given key.
    /// @details This operation is idempotent - deleting a non-existent status will
    /// not raise an error.
    /// @param key The key of the status to delete.
    /// @returns An error where ok() is false if the status could not be deleted.
    [[nodiscard]] x::errors::Error del(const std::string &key) const {
        return this->del(std::vector{key});
    }

    /// @brief Deletes statuses with the given keys.
    /// @details This operation is idempotent - deleting non-existent statuses will
    /// not raise an error.
    /// @param keys The keys of the statuses to delete.
    /// @returns An error where ok() is false if the statuses could not be deleted.
    [[nodiscard]] x::errors::Error del(const std::vector<std::string> &keys) const;

    /// @brief Upserts a status by UUID key or by name. On by-name multi-match,
    /// writes to the first by key order and reports multiple_matches=true so the
    /// caller can surface the ambiguity.
    /// @param key_or_name UUID-form key or name.
    /// @param message Message to set on the status.
    /// @param variant Variant to set on the status.
    /// @param time When the status was set. A zero time or a time later than the
    /// Core's clock means now. A set older than the stored status does not replace it.
    /// @param timeout how long the call waits for the Core, or std::nullopt for the
    /// default of the transport.
    /// @returns A pair of the result (resolved key and multi-match flag) and an
    /// error where ok() is false if the status could not be set.
    [[nodiscard]] std::pair<SetByKeyOrNameResult, x::errors::Error> set_by_key_or_name(
        const std::string &key_or_name,
        const std::string &message,
        const std::string &variant,
        x::telem::Timestamp time,
        std::optional<x::telem::TimeSpan> timeout = std::nullopt
    ) const;

private:
    std::shared_ptr<RetrieveClient> retrieve_client;
    std::shared_ptr<SetClient> set_client;
    std::shared_ptr<DeleteClient> delete_client;
    std::shared_ptr<SetByKeyOrNameClient> set_by_key_or_name_client;

    [[nodiscard]] x::errors::Error set_json(Status<x::json::json> &status) const;
    /// @returns the number of leading statuses that the response replaced, and an
    /// error if one occurred.
    [[nodiscard]] std::pair<std::size_t, x::errors::Error>
    set_json(std::vector<Status<x::json::json>> &statuses) const;
    [[nodiscard]] std::pair<std::vector<Status<x::json::json>>, x::errors::Error>
    retrieve_json(const Where &where, const RetrieveOptions &options) const;

    /// @brief copies status with its details as JSON. Details that are
    /// std::monostate become null.
    template<typename Details>
    static Status<x::json::json> to_json_details(const Status<Details> &status) {
        x::json::json details;
        if constexpr (!std::is_same_v<Details, std::monostate>)
            details = status.details.to_json();
        return Status<x::json::json>{
            .key = status.key,
            .name = status.name,
            .variant = status.variant,
            .message = status.message,
            .description = status.description,
            .time = status.time,
            .details = std::move(details),
            .labels = status.labels,
            .owner = status.owner,
        };
    }

    /// @brief moves status into one whose details parse as Details.
    template<typename Details>
    static Status<Details> from_json_details(Status<x::json::json> &&status) {
        Details details;
        if constexpr (!std::is_same_v<Details, std::monostate>)
            details = Details::parse(x::json::Parser(status.details));
        return Status<Details>{
            .key = std::move(status.key),
            .name = std::move(status.name),
            .variant = std::move(status.variant),
            .message = std::move(status.message),
            .description = std::move(status.description),
            .time = status.time,
            .details = std::move(details),
            .labels = std::move(status.labels),
            .owner = std::move(status.owner),
        };
    }
};

}
