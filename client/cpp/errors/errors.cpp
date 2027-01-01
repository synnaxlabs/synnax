// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/auth/auth.h"
#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/describe.h"
#include "x/cpp/json/json.h"

#include "arc/cpp/errors/errors.h"

namespace synnax::errors {
namespace {
/// @brief the kind of each error type. The first match wins, so a sub-type comes
/// before its parent. A type that matches no row is a BUG.
const std::vector<std::pair<x::errors::Error, Kind>> KINDS = {
    {INTERRUPTED, Kind::INTERRUPTED},
    {freighter::UNREACHABLE, Kind::TRANSIENT},
    {freighter::TIMEOUT, Kind::TRANSIENT},
    {freighter::TRANSPORT, Kind::TRANSIENT},
    {freighter::CANCELLED, Kind::TRANSIENT},
    {freighter::STREAM_CLOSED, Kind::TRANSIENT},
    {freighter::ERR_EOF, Kind::TRANSIENT},
    {LICENSE_MISSING, Kind::TRANSIENT},
    {LICENSE_EXPIRED, Kind::TRANSIENT},
    {DISK_FULL, Kind::TRANSIENT},
    {IN_PROGRESS, Kind::TRANSIENT},
    {auth::ERR_SESSION_REVOKED, Kind::REJECTED},
    {auth::ERR_PASSWORD_CHANGED, Kind::REJECTED},
    {auth::ERR_INVALID_TOKEN, Kind::TRANSIENT},
    {auth::ERR_EXPIRED_TOKEN, Kind::TRANSIENT},
    {auth::ERR_SESSION_ENDED, Kind::TRANSIENT},
    {auth::ERR_BUSY, Kind::TRANSIENT},
    // gRPC sends it for a message over the size limit, which fails again on a retry.
    {freighter::RESOURCE_EXHAUSTED, Kind::REJECTED},
    {LICENSE, Kind::REJECTED},
    {auth::ERR, Kind::REJECTED},
    {x::errors::VALIDATION, Kind::REJECTED},
    {x::errors::DECODE, Kind::REJECTED},
    {x::errors::QUERY, Kind::REJECTED},
    {x::errors::CONTROL, Kind::REJECTED},
    {x::errors::NOT_SUPPORTED, Kind::REJECTED},
    {::arc::errors::BASE, Kind::REJECTED},
};
}

Kind classify(const x::errors::Error &err) {
    for (const auto &[type, kind]: KINDS)
        if (err.matches(type)) return kind;
    return Kind::BUG;
}

x::errors::Error check_one(
    const std::string &name,
    const x::json::json &where,
    const std::string &search_term,
    const std::size_t count
) {
    if (count == 1) return x::errors::NIL;
    const auto description = x::filter::describe(where);
    std::string clause = description.empty() ? "" : " where " + description;
    if (!search_term.empty())
        clause = " matching " + x::json::json(search_term).dump() + clause;
    if (count == 0)
        return x::errors::Error(x::errors::NOT_FOUND, "Found no " + name + clause);
    return x::errors::Error(
        x::errors::MULTIPLE_RESULTS,
        "Expected one " + name + clause + ", but found " + std::to_string(count)
    );
}
}
