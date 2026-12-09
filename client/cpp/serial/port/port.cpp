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

#include "client/cpp/errors/errors.h"
#include "client/cpp/serial/port/port.h"
#include "client/cpp/serial/port/proto.gen.h"

namespace synnax::serial::port {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client,
    std::shared_ptr<const connection::Versions> versions
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)),
    versions(std::move(versions)) {}

x::errors::Error Client::create(Port &port) const {
    ::grpc::serial_port::CreateRequest req;
    auto [pb, pb_err] = port.to_proto();
    if (pb_err) return pb_err;
    *req.add_ports() = std::move(pb);
    auto [res, err] = this->create_client->send("/serial/port/create", req);
    if (err) return err;
    if (res.ports_size() != 1) return errors::unexpected_missing_error("serial port");
    auto [created, created_err] = Port::from_proto(res.ports(0));
    if (created_err) return this->versions->decode_error(created_err);
    port = std::move(created);
    return x::errors::NIL;
}

std::pair<Port, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Port>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/serial/port/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, this->versions->decode_error(decode_err)};
    return {std::move(decoded.ports), x::errors::NIL};
}

std::pair<Port, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Port{}, errors::paged_one_error()};
    auto [ports, err] = this->retrieve(where, options);
    if (err) return {Port{}, err};
    if (const auto one_err = errors::check_one(
            "serial port",
            where.to_json(),
            options.search_term,
            ports.size()
        ))
        return {Port{}, one_err};
    return {std::move(ports[0]), x::errors::NIL};
}
}
