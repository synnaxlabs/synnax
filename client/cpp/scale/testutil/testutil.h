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
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/scale/proto.gen.h"
#include "client/cpp/scale/scale.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/curve/curve.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/api/scale/pb/scale.pb.h"

namespace synnax::scale::testutil {
/// @brief a transport that answers each retrieve with the same scales or the same
/// error, whichever scales the request asks for.
class Transport final : public RetrieveClient {
    std::vector<Scale> scales;
    x::errors::Error err;

public:
    /// @brief the number of requests that the transport answered.
    std::size_t requests = 0;

    explicit Transport(
        std::vector<Scale> scales,
        x::errors::Error err = x::errors::NIL
    ):
        scales(std::move(scales)), err(std::move(err)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::scale::pb::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        ::api::scale::pb::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        this->requests++;
        if (this->err) return {::api::scale::pb::RetrieveResponse(), this->err};
        return RetrieveResponse{.scales = this->scales}.to_proto();
    }
};

/// @returns a client that retrieves scales from memory. A test assigns it to the scales
/// of a client, because the client cannot create a scale in a Core.
inline Client client(std::vector<Scale> scales) {
    return Client(std::make_shared<Transport>(std::move(scales)));
}

/// @returns a scale that multiplies a reading by slope and adds offset.
inline Scale line(const double slope, const double offset = 0) {
    return {
        .key = x::uuid::create(),
        .name = "Line",
        .curve = x::curve::LinearCurve{.slope = slope, .offset = offset},
    };
}
}
