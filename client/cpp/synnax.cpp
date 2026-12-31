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

#include "client/cpp/synnax.h"
#include "freighter/cpp/grpc/grpc.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::details {
std::shared_ptr<freighter::grpc::Pool> new_pool(Config cfg) {
    if (const auto err = cfg.override_tls_default())
        return std::make_shared<freighter::grpc::Pool>(err);
    const auto [tls, tls_err] = cfg.tls();
    if (tls_err) return std::make_shared<freighter::grpc::Pool>(tls_err);
    if (!tls.enabled)
        return std::make_shared<freighter::grpc::Pool>(
            ::grpc::InsecureChannelCredentials(),
            cfg.keepalive,
            freighter::grpc::UNARY_TIMEOUT,
            cfg.canceler
        );
    auto [creds, err] = freighter::grpc::ssl_credentials(tls.ca_cert);
    if (err) return std::make_shared<freighter::grpc::Pool>(err);
    return std::make_shared<freighter::grpc::Pool>(
        creds,
        cfg.keepalive,
        freighter::grpc::UNARY_TIMEOUT,
        cfg.canceler
    );
}

std::shared_ptr<auth::Middleware> new_auth(Transport &t, const Config &cfg) {
    if (const auto err = cfg.check_credentials())
        return std::make_shared<auth::Middleware>(err);
    return std::make_shared<auth::Middleware>(
        std::move(t.auth_session_create),
        std::move(t.auth_session_delete),
        cfg.api_key.empty() ? auth::password_proof(cfg.username, cfg.password)
                            : auth::api_key_proof(cfg.api_key),
        std::move(t.auth_api_key_rotate)
    );
}
}
