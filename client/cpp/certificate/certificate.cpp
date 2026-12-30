// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "google/protobuf/empty.pb.h"

#include "client/cpp/certificate/actions.gen.h"
#include "client/cpp/certificate/certificate.h"
#include "client/cpp/certificate/proto.gen.h"
#include "client/cpp/errors/errors.h"
#include "x/cpp/errors/errors.h"

#include "core/pkg/api/certificate/pb/certificate.pb.h"
#include "core/pkg/transport/grpc/certificate/certificate.pb.h"

namespace synnax::certificate {
namespace {
std::pair<grpc::certificate::Input, x::errors::Error>
to_input(const Certificate &certificate, const std::string &private_key_pem) {
    grpc::certificate::Input in;
    in.set_private_key_pem(private_key_pem);
    if (const auto *stored = std::get_if<StoredCertificate>(&certificate)) {
        if (!stored->key.is_nil()) in.set_key(stored->key.to_string());
        in.set_name(stored->name);
        in.set_source(stored->source);
        in.set_pem(stored->pem);
        return {std::move(in), x::errors::NIL};
    }
    const auto &file = std::get<FileCertificate>(certificate);
    if (!file.key.is_nil()) in.set_key(file.key.to_string());
    in.set_name(file.name);
    in.set_source(file.source);
    in.set_path(file.path);
    if (file.private_key_file.has_value())
        in.set_private_key_file(*file.private_key_file);
    if (file.details.has_value()) {
        auto [details, err] = file.details->to_proto();
        if (err) return {grpc::certificate::Input{}, err};
        *in.mutable_details() = std::move(details);
    }
    in.set_rack(file.rack);
    return {std::move(in), x::errors::NIL};
}
}

Client::Client(
    std::shared_ptr<RetrieveClient> retrieve_client,
    std::shared_ptr<CreateClient> create_client,
    std::shared_ptr<RefreshClient> refresh_client,
    std::shared_ptr<DispatchClient> dispatch_client,
    std::shared_ptr<DeleteClient> delete_client
):
    retrieve_client(std::move(retrieve_client)),
    create_client(std::move(create_client)),
    refresh_client(std::move(refresh_client)),
    dispatch_client(std::move(dispatch_client)),
    delete_client(std::move(delete_client)) {}

std::pair<Certificate, x::errors::Error> Client::retrieve(const Key &key) const {
    auto [certificates, err] = this->retrieve(Where{.key = key});
    if (err) return {Certificate{}, err};
    if (const auto one_err = errors::check_one(
            "certificate",
            Where{.key = key}.to_json(),
            "",
            certificates.size()
        ))
        return {Certificate{}, one_err};
    return {std::move(certificates[0]), x::errors::NIL};
}

std::pair<std::vector<Certificate>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {{}, pb_err};
    auto [res, err] = this->retrieve_client->send("/certificate/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, decode_err};
    return {std::move(decoded.certificates), x::errors::NIL};
}

x::errors::Error Client::create(
    Certificate &certificate,
    const std::string &private_key_pem,
    const CreateOptions &options
) const {
    auto [in, in_err] = to_input(certificate, private_key_pem);
    if (in_err) return in_err;
    grpc::certificate::CreateRequest req;
    *req.add_certificates() = std::move(in);
    req.set_rename_if_taken(options.rename_if_taken);
    auto [res, err] = this->create_client->send("/certificate/create", req);
    if (err) return err;
    if (res.certificates_size() == 0)
        return errors::unexpected_missing_error("certificate");
    auto [saved, decode_err] = certificate_from_proto(res.certificates(0));
    if (decode_err) return decode_err;
    certificate = std::move(saved);
    return x::errors::NIL;
}

x::errors::Error Client::rename(const Key &key, const std::string &name) const {
    grpc::certificate::DispatchRequest req;
    req.set_key(key.to_string());
    auto [encoded, err] = x::json::encode(
        to_json(set(SetPayload{.path = {"name"}, .value = name}))
    );
    if (err) return err;
    req.add_actions(std::move(encoded));
    return this->dispatch_client->send("/certificate/dispatch", req).second;
}

x::errors::Error Client::refresh(const Key &key, const Details &details) const {
    grpc::certificate::RefreshRequest req;
    req.set_key(key.to_string());
    auto [pb, pb_err] = details.to_proto();
    if (pb_err) return pb_err;
    *req.mutable_details() = std::move(pb);
    return this->refresh_client->send("/certificate/refresh", req).second;
}

x::errors::Error Client::del(const std::vector<Key> &keys) const {
    grpc::certificate::DeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    return this->delete_client->send("/certificate/delete", req).second;
}
}
