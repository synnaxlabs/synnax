// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <memory>
#include <stdexcept>
#include <string>

#include "benchmark/benchmark.h"
#include "open62541/client_highlevel.h"

#include "x/cpp/telem/telem.h"

#include "driver/opcua/certificate/certificate.h"
#include "driver/opcua/connection/connection.h"
#include "driver/opcua/testutil/server.h"

namespace driver::opcua::connection {
namespace {
const std::string MODE = "SignAndEncrypt";

/// @brief a local server and a client identity, made once, since keys take seconds.
struct Fixture {
    certificate::Identity server_id;
    certificate::Identity client_id;
    std::unique_ptr<testutil::Server> server;

    Fixture() {
        this->server_id = testutil::create_server_identity().first;
        this->client_id = certificate::create(
                              "urn:synnax:test:client",
                              "Synnax Bench Client",
                              "localhost",
                              x::telem::DAY
        )
                              .first;
        auto cfg = testutil::ServerConfig::create_default();
        cfg.identity = this->server_id;
        this->server = std::make_unique<testutil::Server>(cfg);
        this->server->start();
        if (!this->server->wait_until_ready())
            throw std::runtime_error("the OPC UA server did not start");
    }

    ~Fixture() { this->server->stop(); }

    [[nodiscard]] Config config(const std::string &policy) const {
        Config cfg;
        cfg.endpoint = this->server->endpoint();
        cfg.security_mode = MODE;
        cfg.security_policy = policy;
        cfg.server_certificate = this->server_id.certificate;
        return cfg;
    }

    [[nodiscard]] Security security() const {
        return Security{.identity = this->client_id};
    }
};

Fixture &fixture() {
    static Fixture f;
    return f;
}

const std::string &policy(const benchmark::State &state) {
    static const std::array<std::string, 2> POLICIES = {
        "Basic256Sha256",
        "Aes256_Sha256_RsaPss",
    };
    return POLICIES.at(static_cast<size_t>(state.range(0)));
}
}

/// @brief opens a secure channel and activates a session, then closes both.
void BM_Connect(benchmark::State &state) {
    auto &f = fixture();
    const auto cfg = f.config(policy(state));
    const auto sec = f.security();
    state.SetLabel(policy(state) + " " + MODE);
    for (auto _: state) {
        auto [client, err] = connect(cfg, sec, "[bench] ");
        if (err) {
            state.SkipWithError(err.message());
            break;
        }
        UA_Client_disconnect(client.get());
    }
}
BENCHMARK(BM_Connect)->Arg(0)->Arg(1)->Unit(benchmark::kMillisecond);

/// @brief reads the server's current time over a signed and encrypted channel.
void BM_Read(benchmark::State &state) {
    auto &f = fixture();
    const auto cfg = f.config(policy(state));
    auto [client, err] = connect(cfg, f.security(), "[bench] ");
    if (err) {
        state.SkipWithError(err.message());
        return;
    }
    state.SetLabel(policy(state) + " " + MODE);
    const UA_NodeId node = UA_NODEID_NUMERIC(
        0,
        UA_NS0ID_SERVER_SERVERSTATUS_CURRENTTIME
    );
    UA_Variant value;
    for (auto _: state) {
        UA_Variant_init(&value);
        if (UA_Client_readValueAttribute(client.get(), node, &value) !=
            UA_STATUSCODE_GOOD) {
            state.SkipWithError("read failed");
            break;
        }
        UA_Variant_clear(&value);
    }
    UA_Client_disconnect(client.get());
}
BENCHMARK(BM_Read)->Arg(0)->Arg(1)->Unit(benchmark::kMicrosecond);
}
