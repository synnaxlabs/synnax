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
#include <string>
#include <type_traits>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

namespace synnax::errors {
/// @brief the base of every license error the Core returns.
inline const x::errors::Error LICENSE = x::errors::SY.sub("license");
/// @brief the Core refuses requests because no license is activated on it.
inline const x::errors::Error LICENSE_MISSING = LICENSE.sub("missing");
/// @brief the Core refuses requests because its license has expired.
inline const x::errors::Error LICENSE_EXPIRED = LICENSE.sub("expired");

/// @brief the Core did not store a write, because its disk is full. Send the write
/// again later. A writer that also streams goes on instead: CommitResult::unsaved.
inline const x::errors::Error DISK_FULL = x::errors::SY.sub("storage").sub("full");

/// @brief a keyed create whose key an earlier create that still runs holds. Wait,
/// then send it again.
inline const x::errors::Error IN_PROGRESS = x::errors::SY.sub(
    "idempotency.in_progress"
);

/// @brief how a caller handles an error from the Core.
enum class Kind {
    /// @brief the Core or the path to it fails for now. Wait, then retry. A timeout or
    /// a broken stream can follow a request that took effect.
    TRANSIENT,
    /// @brief the Core reports that it stopped while it handled the request, so the
    /// request may have taken effect. Wait, then resend only a request that is safe to
    /// send twice.
    INTERRUPTED,
    /// @brief the Core refused the request. The same request fails again.
    REJECTED,
    /// @brief a defect in the Driver or the Core. Fail loud.
    BUG,
};

/// @brief the Core stopped while it handled the request.
// TODO(SY-6843): use freighter::INTERRUPTED once it is on main.
inline const x::errors::Error INTERRUPTED("freighter.interrupted", "Interrupted");

/// @brief returns how a caller handles err.
/// @param err a non-nil error that a request to the Core returned.
Kind classify(const x::errors::Error &err);

inline x::errors::Error unexpected_missing_error(const std::string &name) {
    return x::errors::Error(
        x::errors::UNEXPECTED,
        "No " + name +
            " returned from server on create. Please report this error to the Synnax team."
    );
}

/// @brief returns the error for a query for one record that sets a limit or a cursor,
/// since a page could hide a second match.
inline x::errors::Error paged_one_error() {
    return x::errors::Error(
        x::errors::VALIDATION,
        "a query for one record takes no limit or cursor, since a page could hide a "
        "second match"
    );
}

inline x::errors::Error
not_found_error(const std::string &resource_name, const std::string &query) {
    return x::errors::Error(
        x::errors::NOT_FOUND,
        resource_name + " matching " + query + " not found."
    );
}

/// @brief checks that a retrieve of one record found exactly one.
/// @param name the name of the record type, such as "range".
/// @param where the JSON form of the filter that the retrieve sent. The errors
/// describe it.
/// @param search_term the search term that the retrieve sent, or an empty string. The
/// errors name it.
/// @param count the number of records that the retrieve found.
/// @returns NIL when count is 1, NOT_FOUND when it is 0, or MULTIPLE_RESULTS.
x::errors::Error check_one(
    const std::string &name,
    const x::json::json &where,
    const std::string &search_term,
    std::size_t count
);

/// @brief runs a query that must match exactly one record, and returns that record.
/// @param name the name of the record kind, used in error messages.
/// @param where the filter of the query.
/// @param options the options of the query.
/// @param retrieve runs the query and returns the records it matched.
/// @returns the record, and an error that matches VALIDATION when options set a limit
/// or a cursor, NOT_FOUND when no record matches, or MULTIPLE_RESULTS when more than
/// one does.
template<typename Where, typename Options, typename Retrieve>
auto retrieve_one(
    const std::string &name,
    const Where &where,
    const Options &options,
    const Retrieve &retrieve
)
    -> std::pair<
        typename std::invoke_result_t<const Retrieve &>::first_type::value_type,
        x::errors::Error> {
    using Record = std::invoke_result_t<const Retrieve &>::first_type::value_type;
    if (options.limit.has_value() || options.after.has_value())
        return {Record{}, paged_one_error()};
    auto [records, err] = retrieve();
    if (err) return {Record{}, err};
    if (const auto one_err = check_one(
            name,
            where.to_json(),
            options.search_term,
            records.size()
        ))
        return {Record{}, one_err};
    return {std::move(records[0]), x::errors::NIL};
}
}
