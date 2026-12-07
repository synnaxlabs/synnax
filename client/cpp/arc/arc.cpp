// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>
#include <vector>

#include "client/cpp/arc/arc.h"
#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"

namespace synnax::arc {
const std::string CREATE_ENDPOINT = "/api/v1/arc/create";
const std::string RETRIEVE_ENDPOINT = "/api/v1/arc/retrieve";
const std::string CALCULATIONS_ENDPOINT = "/api/v1/arc/calculations";

namespace {
/// @brief returns the proto of arc for a create, with no reads or writes. The Core sets
/// both at each compile and refuses them at a create, so a retrieved Arc can be created
/// again.
std::pair<::service::arc::pb::Arc, x::errors::Error> create_proto(const Arc &arc) {
    auto [pb, err] = to_proto(arc);
    if (err) return {{}, err};
    pb.mutable_base()->clear_reads();
    pb.mutable_base()->clear_writes();
    return {std::move(pb), x::errors::NIL};
}
}

Client::Client(
    std::shared_ptr<RetrieveClient> retrieve_client,
    std::shared_ptr<CreateClient> create_client,
    std::shared_ptr<CalculationsClient> calculations_client
):
    retrieve_client(std::move(retrieve_client)),
    create_client(std::move(create_client)),
    calculations_client(std::move(calculations_client)) {}

x::errors::Error Client::create(Arc &arc) const {
    auto req = grpc::arc::CreateRequest();
    auto [pb, pb_err] = create_proto(arc);
    if (pb_err) return pb_err;
    *req.add_arcs() = pb;
    auto [res, err] = create_client->send(CREATE_ENDPOINT, req);
    if (err) return err;
    if (res.arcs_size() == 0) return errors::unexpected_missing_error("arc");

    auto [updated_arc, from_err] = arc_from_proto(res.arcs(0));
    if (from_err) return from_err;
    arc = updated_arc;

    return x::errors::NIL;
}

x::errors::Error Client::create(std::vector<Arc> &arcs) const {
    auto req = grpc::arc::CreateRequest();
    req.mutable_arcs()->Reserve(static_cast<int>(arcs.size()));
    for (const auto &arc: arcs) {
        auto [pb, pb_err] = create_proto(arc);
        if (pb_err) return pb_err;
        *req.add_arcs() = pb;
    }

    auto [res, err] = create_client->send(CREATE_ENDPOINT, req);
    if (err) return err;

    for (int i = 0; i < res.arcs_size(); i++) {
        auto [updated_arc, from_err] = arc_from_proto(res.arcs(i));
        if (from_err) return from_err;
        arcs[i] = updated_arc;
    }

    return x::errors::NIL;
}

std::pair<Arc, x::errors::Error> Client::create(const std::string &name) const {
    Arc arc = AutomationArc{{.name = name}};
    auto err = create(arc);
    return {arc, err};
}

std::pair<Arc, x::errors::Error> Client::retrieve(
    const Key &key,
    const RetrieveOptions &options,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options, canceler);
}

std::pair<Arc, x::errors::Error>
Client::retrieve(const std::string &name, const RetrieveOptions &options) const {
    return this->retrieve(Where{.name = name}, x::filter::one, options);
}

std::pair<std::vector<Arc>, x::errors::Error>
Client::retrieve(const std::vector<Key> &keys, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = keys}, options);
}

std::pair<std::vector<Arc>, x::errors::Error> Client::retrieve(
    const std::vector<std::string> &names,
    const RetrieveOptions &options
) const {
    return this->retrieve(Where{.name = names}, options);
}

std::pair<std::vector<Arc>, x::errors::Error> Client::retrieve(
    const Where &where,
    const RetrieveOptions &options,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    auto [pb_req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {std::vector<Arc>(), pb_err};
    grpc::arc::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = pb_req;
    auto [res, err] = retrieve_client
                          ->send_cancellable(RETRIEVE_ENDPOINT, grpc_req, canceler);
    if (err) return {std::vector<Arc>(), err};
    auto [decoded, proto_err] = RetrieveResponse::from_proto(res);
    if (proto_err) return {std::vector<Arc>(), proto_err};
    return {std::move(decoded.arcs), x::errors::NIL};
}

std::pair<Arc, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Arc{}, errors::paged_one_error()};
    auto [arcs, err] = this->retrieve(where, options, canceler);
    if (err) return {Arc{}, err};
    if (const auto one_err = errors::check_one(
            "Arc",
            where.to_json(),
            options.search_term,
            arcs.size()
        ))
        return {Arc{}, one_err};
    return {std::move(arcs[0]), x::errors::NIL};
}

std::pair<Calculations, x::errors::Error>
Client::calculations(const std::vector<channel::Key> &channels) const {
    auto req = grpc::arc::CalculationsRequest();
    req.mutable_channels()->Add(channels.begin(), channels.end());
    auto [res, err] = calculations_client->send(CALCULATIONS_ENDPOINT, req);
    if (err) return {{}, err};
    Calculations calcs;
    calcs.channels.assign(res.channels().begin(), res.channels().end());
    calcs.omitted.assign(res.omitted().begin(), res.omitted().end());
    for (const auto &pb: res.calculations()) {
        auto [calc, calc_err] = Calculation::from_proto(pb);
        if (calc_err) return {{}, calc_err};
        calcs.calculations.push_back(std::move(calc));
    }
    return {std::move(calcs), x::errors::NIL};
}
}
