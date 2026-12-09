// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <memory>
#include <string>
#include <utility>

#include "client/cpp/connection/versions.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"

namespace synnax::connection {
/// @brief a unary transport that returns a DECODE error with both versions for a reply
/// that holds an enum value this client does not know. The check runs only while the
/// Core is at another version.
template<typename RQ, typename RS>
class Checked final : public freighter::UnaryClient<RQ, RS> {
    std::unique_ptr<freighter::UnaryClient<RQ, RS>> inner;
    std::shared_ptr<connection::Versions> versions;

    std::pair<RS, x::errors::Error> checked(std::pair<RS, x::errors::Error> res) const {
        if (res.second) {
            // The Core can come back at another version.
            if (res.second.matches(freighter::UNREACHABLE))
                this->versions->forget_core();
            return res;
        }
        if (auto err = this->versions->check(res.first)) return {RS(), err};
        return res;
    }

public:
    Checked(
        std::unique_ptr<freighter::UnaryClient<RQ, RS>> inner,
        std::shared_ptr<connection::Versions> versions
    ):
        inner(std::move(inner)), versions(std::move(versions)) {}

    void use(std::shared_ptr<freighter::Middleware> middleware) override {
        this->inner->use(std::move(middleware));
    }

    std::pair<RS, x::errors::Error> send(const std::string &target, RQ &req) override {
        return this->checked(this->inner->send(target, req));
    }

    std::pair<RS, x::errors::Error> send_until(
        const std::string &target,
        RQ &req,
        const std::chrono::system_clock::time_point deadline
    ) override {
        return this->checked(this->inner->send_until(target, req, deadline));
    }

    std::pair<RS, x::errors::Error> send_cancellable(
        const std::string &target,
        RQ &req,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        return this->checked(this->inner->send_cancellable(target, req, canceler));
    }
};
}
