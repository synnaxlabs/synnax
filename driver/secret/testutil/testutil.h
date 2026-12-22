// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>
#include <fstream>
#include <memory>
#include <string>
#include <system_error>
#include <variant>
#include <vector>

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/http/processor/processor.h"
#include "driver/http/types/types.h"
#include "driver/secret/secret.h"

namespace driver::secret::testutil {
/// @returns a new stored certificate of pem. Its private key secret holds private_key,
/// or it has none when private_key is empty.
[[nodiscard]] inline synnax::certificate::StoredCertificate create_stored_certificate(
    synnax::Synnax &client,
    const std::string &pem = x::x509::testutil::CERTIFICATE,
    const std::string &private_key = x::x509::testutil::KEY
) {
    synnax::certificate::Certificate c = synnax::certificate::StoredCertificate{};
    auto &stored = std::get<synnax::certificate::StoredCertificate>(c);
    stored.name = "certificate " + x::uuid::create().to_string();
    stored.pem = pem;
    EXPECT_NIL(client.certificates.create(c, private_key));
    return std::get<synnax::certificate::StoredCertificate>(c);
}

/// @returns the key of a new stored certificate of pem, with no private key.
[[nodiscard]] inline synnax::certificate::Key
create_certificate(synnax::Synnax &client, const std::string &pem) {
    return create_stored_certificate(client, pem, "").key;
}

/// @returns the key of a stored secret that holds x::x509::testutil::KEY. The C++
/// client writes secrets only as the private keys of stored certificates.
[[nodiscard]] inline synnax::secret::Key create_secret(synnax::Synnax &client) {
    return create_stored_certificate(client).private_key.value();
}

/// @returns the response to a POST of body to path on the HTTP route of the Core that
/// test_client_config names, as its admin user. The C++ client has no route for the
/// grant and secret creates that specs need.
[[nodiscard]] inline x::json::json
post_as_admin(const std::string &path, const x::json::json &body) {
    const auto cfg = test_client_config();
    const auto base = "http://" + cfg.host + ":" + std::to_string(cfg.port);
    driver::http::Processor processor;
    const auto post =
        [&](const std::string &p, const x::json::json &b, const std::string &token) {
            std::vector<std::string> headers{"Content-Type: application/json"};
            if (!token.empty()) headers.push_back("Authorization: Bearer " + token);
            const auto res = ASSERT_NIL_P(processor.execute(
                driver::http::Request{
                    .url = base + "/api/v1" + p,
                    .base_url = base,
                    .method = driver::http::Method::POST,
                    .timeout = 5 * x::telem::SECOND,
                    .headers = headers,
                    .body = b.dump(),
                }
            ));
            EXPECT_EQ(res.status_code, 200) << res.body;
            return x::json::json::parse(res.body);
        };
    const auto session = post(
        "/auth/session/create",
        {{"proof",
          {{"method", "password"},
           {"username", cfg.username},
           {"password", cfg.password}}}},
        ""
    );
    return post(path, body, session.at("token").get<std::string>());
}

/// @returns the key of a grant that lets rack run cmd once with secrets.
[[nodiscard]] inline x::uuid::UUID create_grant(
    const synnax::rack::Key rack,
    const synnax::task::Command &cmd,
    const std::vector<synnax::secret::Key> &secrets
) {
    x::json::json keys = x::json::json::array();
    for (const auto &k: secrets)
        keys.push_back(k.to_string());
    const auto res = post_as_admin(
        "/secret/grant/create",
        {{"subject", {{"type", "rack"}, {"key", std::to_string(rack)}}},
         {"secrets", keys},
         {"command", cmd.to_json()}}
    );
    return ASSERT_NIL_P(x::uuid::UUID::parse(res.at("grant").get<std::string>()));
}

/// @returns the key of a new file secret that rack reads from filename.
[[nodiscard]] inline synnax::secret::Key
create_file_secret(const synnax::rack::Key rack, const std::string &filename) {
    const auto res = post_as_admin(
        "/secret/create",
        {{"secrets",
          {{{"source", "file"},
            {"name", "secret " + x::uuid::create().to_string()},
            {"filename", filename},
            {"rack", rack}}}}}
    );
    return ASSERT_NIL_P(
        x::uuid::UUID::parse(res.at("secrets").at(0).at("key").get<std::string>())
    );
}

/// @brief FileSecret is a file secret of a rack, in a secrets folder of its own that it
/// deletes.
class FileSecret {
    std::filesystem::path dir = std::filesystem::temp_directory_path() /
                                ("synnax-secret-" + x::uuid::create().to_string());
    synnax::rack::Key rack;

public:
    const synnax::secret::Key key;

    FileSecret(const synnax::rack::Key rack, const std::string &value):
        rack(rack), key(create_file_secret(rack, "secret")) {
        std::filesystem::create_directories(this->dir);
        this->write(value);
    }

    ~FileSecret() {
        std::error_code err;
        std::filesystem::remove_all(this->dir, err);
    }

    FileSecret(const FileSecret &) = delete;
    FileSecret &operator=(const FileSecret &) = delete;

    /// @brief replaces the contents of the file with value.
    void write(const std::string &value) const {
        std::ofstream(this->dir / "secret") << value;
    }

    /// @brief deletes the file.
    void remove() const { std::filesystem::remove(this->dir / "secret"); }

    /// @returns a reader that reads the secret as the rack.
    [[nodiscard]] secret::Reader reader(const synnax::Synnax &client) const {
        return secret::Reader(
            std::make_shared<synnax::Synnax>(rack_client_config(client, this->rack)),
            secret::Config{.secrets_dir = this->dir, .rack = this->rack}
        );
    }
};
}
