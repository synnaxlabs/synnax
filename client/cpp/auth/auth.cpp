// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/auth/auth.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth {
grpc::auth::Proof
password_proof(const std::string &username, const std::string &password) {
    grpc::auth::Proof proof;
    proof.set_method(METHOD_PASSWORD);
    proof.set_username(username);
    proof.set_password(password);
    return proof;
}

grpc::auth::Proof api_key_proof(const std::string &key) {
    grpc::auth::Proof proof;
    proof.set_method(METHOD_API_KEY);
    proof.set_key(key);
    return proof;
}

std::pair<Session, x::errors::Error> session_from_pb(const grpc::auth::Session &pb) {
    auto [key, key_err] = SessionKey::parse(pb.key());
    if (key_err) return {{}, key_err};
    auto [credential, credential_err] = x::uuid::UUID::parse(pb.credential());
    if (credential_err) return {{}, credential_err};
    return {
        Session{
            .key = key,
            .subject = subject_from_pb(pb.subject()),
            .credential = credential,
            .last_active = x::telem::Timestamp(pb.last_active()),
        },
        x::errors::NIL,
    };
}

Middleware::Middleware(
    std::unique_ptr<SessionCreateClient> create_client,
    std::unique_ptr<SessionDeleteClient> delete_client,
    grpc::auth::Proof proof,
    std::unique_ptr<apikey::RotateClient> rotate_client
):
    create_client(std::move(create_client)),
    delete_client(std::move(delete_client)),
    rotate_client(std::move(rotate_client)),
    proof(std::make_unique<grpc::auth::Proof>(std::move(proof))) {
    const auto header = std::make_shared<TokenHeader>([this] {
        return this->current_token();
    });
    if (this->delete_client) {
        this->delete_client->use(header);
        this->delete_client->use(std::make_shared<Deadline>(LOGOUT_TIMEOUT));
    }
    if (this->rotate_client) this->rotate_client->use(header);
}

Middleware::Middleware(const x::errors::Error &err): no_proof_err(err) {}

bool Middleware::uses_api_key() {
    std::lock_guard lock(this->mu);
    return this->proof != nullptr && this->proof->method() == METHOD_API_KEY;
}

Middleware::~Middleware() = default;

bool Middleware::keyed() {
    std::lock_guard lock(this->mu);
    return this->proof != nullptr && this->proof->method() == METHOD_API_KEY;
}

void Middleware::end_session(const std::string &token, const x::errors::Error &err) {
    const auto keyed = this->keyed();
    // An ended stream does not say why, so the next request asks with the same token.
    if (err.matches(ERR_SESSION_ENDED) && !keyed) return;
    std::lock_guard lock(this->mu);
    if (this->token != token) return;
    this->authenticated = false;
    this->token.clear();
    this->session = Session();
    if (err.matches(REVOKED_ERRORS) && !keyed) this->revocation = err;
}

x::errors::Error Middleware::create_session(
    const std::optional<std::chrono::system_clock::time_point> deadline,
    const std::shared_ptr<freighter::Canceler> &canceler
) {
    if (this->no_proof_err) return this->no_proof_err;
    grpc::auth::SessionCreateRequest req;
    {
        std::lock_guard lock(this->mu);
        *req.mutable_proof() = *this->proof;
    }
    auto [res, err] = create_client->send_with(
        "/auth/session/create",
        req,
        {.deadline = deadline, .canceler = canceler}
    );
    if (err) return err;
    auto [session, session_err] = session_from_pb(res.session());
    if (session_err) return session_err;
    std::lock_guard lock(this->mu);
    this->token = res.token();
    this->session = session;
    this->revocation = x::errors::NIL;
    this->authenticated = true;
    return x::errors::NIL;
}

x::errors::Error Middleware::delete_sessions(const std::vector<SessionKey> &keys) {
    if (!this->authenticated)
        if (const auto err = this->log_in({}, nullptr, true)) return err;
    const auto sent = this->current_token();
    const auto own = this->current_session().key;
    grpc::auth::SessionDeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    auto [_, err] = delete_client->send("/auth/session/delete", req);
    if (err.matches(ENDED_ERRORS)) this->end_session(sent, err);
    if (err) return err;
    if (std::ranges::find(keys, own) != keys.end()) this->forget(sent);
    return x::errors::NIL;
}

std::pair<apikey::New, x::errors::Error> Middleware::rotate_api_key(
    const std::function<x::errors::Error(const std::string &token)> &save
) {
    std::lock_guard rotate_lock(this->rotate_mu);
    if (!this->authenticated)
        if (const auto err = this->log_in({}, nullptr, true)) return {{}, err};
    const auto sent = this->current_token();
    grpc::auth::APIKeyRotateRequest req;
    {
        std::lock_guard lock(this->mu);
        req.set_token(this->proof->key());
    }
    auto [res, err] = this->rotate_client->send("/auth/api-key/rotate", req);
    if (err.matches(ENDED_ERRORS)) this->end_session(sent, err);
    if (err) return {{}, err};
    auto [rotated, pb_err] = apikey::new_from_pb(res);
    if (pb_err) return {{}, pb_err};
    if (save)
        if (const auto save_err = save(rotated.token)) return {rotated, save_err};
    std::lock_guard lock(this->mu);
    *this->proof = api_key_proof(rotated.token);
    return {rotated, x::errors::NIL};
}

x::errors::Error Middleware::log_out() {
    if (!this->authenticated) return x::errors::NIL;
    const auto sent = this->current_token();
    grpc::auth::SessionDeleteRequest req;
    req.add_keys(this->current_session().key.to_string());
    auto [_, err] = delete_client->send("/auth/session/delete", req);
    if (err && !err.matches(ENDED_ERRORS)) return err;
    this->forget(sent);
    return x::errors::NIL;
}
}
