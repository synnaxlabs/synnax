// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cctype>
#include <chrono>
#include <ranges>
#include <utility>

#include "client/cpp/connection/replay.h"
#include "client/cpp/errors/errors.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection {
namespace {
/// @brief the param that carries the idempotency key of a create.
const std::string IDEMPOTENCY_KEY = "idempotency-key";

bool is_idempotency_key(const std::string &param) {
    return std::ranges::equal(param, IDEMPOTENCY_KEY, [](const char a, const char b) {
        return std::tolower(static_cast<unsigned char>(a)) == b;
    });
}

/// @brief returns the route of the path of a request target, without the trailing
/// slash that a URL child adds.
std::string route_of(std::string path) {
    if (path.size() > 1 && path.back() == '/') path.pop_back();
    return path;
}
}

std::string Replayable::hash() const {
    std::lock_guard lk(this->mu);
    return this->route_hash;
}

void Replayable::update(const grpc::connectivity::CheckResponse &res) {
    std::lock_guard lk(this->mu);
    if (!res.replayable_hash().empty() && !res.replayable_routes().empty()) {
        this->route_hash = res.replayable_hash();
        this->keyed.clear();
        for (const auto &r: res.replayable_routes())
            this->keyed[r.path()] = r.keyed();
        return;
    }
    if (res.replayable_hash() == this->route_hash && !this->route_hash.empty()) return;
    this->route_hash.clear();
    this->keyed.clear();
}

bool Replayable::allows(
    const std::string &target,
    const std::unordered_map<std::string, std::string> &params
) const {
    bool is_keyed = false;
    {
        std::lock_guard lk(this->mu);
        const auto it = this->keyed.find(target);
        if (it == this->keyed.end()) return false;
        is_keyed = it->second;
    }
    return !is_keyed ||
           std::ranges::any_of(params | std::views::keys, is_idempotency_key);
}

ReplayMiddleware::ReplayMiddleware(
    std::shared_ptr<Replayable> replayable,
    x::breaker::Config breaker,
    std::function<void(x::telem::TimeSpan)> sleep
):
    replayable(std::move(replayable)),
    breaker(std::move(breaker)),
    sleep(std::move(sleep)) {}

std::pair<freighter::Context, x::errors::Error>
ReplayMiddleware::operator()(freighter::Context context, freighter::Next &next) {
    const auto route = route_of(context.target.path);
    for (size_t failures = 1;; failures++) {
        auto [res, err] = next(context);
        if (!(err.matches(freighter::UNREACHABLE) ||
              err.matches(errors::IN_PROGRESS)) ||
            std::cmp_greater(failures, this->breaker.max_retries) ||
            !this->replayable->allows(route, context.params))
            return {std::move(res), err};
        const auto wait = this->breaker.interval(failures);
        // A retry that the deadline or the canceler would end gains nothing.
        if (context.canceler != nullptr && context.canceler->is_cancelled())
            return {std::move(res), err};
        if (context.deadline.has_value() &&
            std::chrono::system_clock::now() +
                    std::chrono::nanoseconds(wait.nanoseconds()) >=
                *context.deadline)
            return {std::move(res), err};
        this->sleep(wait);
    }
}
}
