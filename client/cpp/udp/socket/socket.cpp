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
#include "client/cpp/udp/socket/proto.gen.h"
#include "client/cpp/udp/socket/socket.h"

namespace synnax::udp::socket {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client,
    std::shared_ptr<const connection::Versions> versions
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)),
    versions(std::move(versions)) {}

x::errors::Error Client::create(Socket &socket) const {
    ::grpc::udp_socket::CreateRequest req;
    auto [pb, pb_err] = socket.to_proto();
    if (pb_err) return pb_err;
    *req.add_sockets() = std::move(pb);
    auto [res, err] = this->create_client->send("/udp/socket/create", req);
    if (err) return err;
    if (res.sockets_size() != 1) return errors::unexpected_missing_error("UDP socket");
    auto [created, created_err] = Socket::from_proto(res.sockets(0));
    if (created_err) return this->versions->decode_error(created_err);
    socket = std::move(created);
    return x::errors::NIL;
}

std::pair<Socket, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Socket>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/udp/socket/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, this->versions->decode_error(decode_err)};
    return {std::move(decoded.sockets), x::errors::NIL};
}

std::pair<Socket, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Socket{}, errors::paged_one_error()};
    auto [sockets, err] = this->retrieve(where, options);
    if (err) return {Socket{}, err};
    if (const auto one_err = errors::check_one(
            "UDP socket",
            where.to_json(),
            options.search_term,
            sockets.size()
        ))
        return {Socket{}, one_err};
    return {std::move(sockets[0]), x::errors::NIL};
}
}
