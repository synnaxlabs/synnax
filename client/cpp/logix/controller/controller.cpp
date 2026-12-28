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
#include "client/cpp/logix/controller/controller.h"
#include "client/cpp/logix/controller/proto.gen.h"

#include "core/pkg/api/logix/controller/pb/logix_controller.pb.h"
#include "core/pkg/transport/grpc/logix/controller/controller.pb.h"

namespace synnax::logix::controller {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)) {}

x::errors::Error Client::create(Controller &controller) const {
    ::grpc::logix_controller::CreateRequest req;
    auto [pb, pb_err] = controller.to_proto();
    if (pb_err) return pb_err;
    *req.add_controllers() = std::move(pb);
    auto [res, err] = this->create_client->send("/logix/controller/create", req);
    if (err) return err;
    if (res.controllers_size() != 1)
        return errors::unexpected_missing_error("Logix controller");
    auto [created, created_err] = Controller::from_proto(res.controllers(0));
    if (created_err) return created_err;
    controller = std::move(created);
    return x::errors::NIL;
}

std::pair<Controller, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Controller>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/logix/controller/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, decode_err};
    return {std::move(decoded.controllers), x::errors::NIL};
}

std::pair<Controller, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    return errors::retrieve_one("Logix controller", where, options, [&] {
        return this->retrieve(where, options);
    });
}
}
