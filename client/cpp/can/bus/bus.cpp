// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/proto.gen.h"
#include "client/cpp/errors/errors.h"

namespace synnax::can::bus {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)) {}

x::errors::Error Client::create(Bus &bus) const {
    ::grpc::can_bus::CreateRequest req;
    auto [pb, pb_err] = bus.to_proto();
    if (pb_err) return pb_err;
    *req.add_buses() = std::move(pb);
    auto [res, err] = this->create_client->send("/can/bus/create", req);
    if (err) return err;
    if (res.buses_size() != 1) return errors::unexpected_missing_error("CAN bus");
    auto [created, created_err] = Bus::from_proto(res.buses(0));
    if (created_err) return created_err;
    bus = std::move(created);
    return x::errors::NIL;
}

std::pair<Bus, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Bus>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/can/bus/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, decode_err};
    return {std::move(decoded.buses), x::errors::NIL};
}

std::pair<Bus, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Bus{}, errors::paged_one_error()};
    auto [buses, err] = this->retrieve(where, options);
    if (err) return {Bus{}, err};
    if (const auto one_err = errors::check_one(
            "CAN bus",
            where.to_json(),
            options.search_term,
            buses.size()
        ))
        return {Bus{}, one_err};
    return {std::move(buses[0]), x::errors::NIL};
}
}
