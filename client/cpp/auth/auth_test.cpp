// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <future>
#include <latch>
#include <memory>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"
#include <grpcpp/security/server_credentials.h>
#include <grpcpp/server.h>
#include <grpcpp/server_builder.h>

#include "client/cpp/auth/auth.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/auth/auth.grpc.pb.h"
#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth {
namespace {
const std::string CREDENTIAL = "8c1d2e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f";

using MockCreateClient = freighter::testutil::
    UnaryClient<grpc::auth::SessionCreateRequest, grpc::auth::SessionCreateResponse>;

using MockDeleteClient = freighter::testutil::
    UnaryClient<grpc::auth::SessionDeleteRequest, google::protobuf::Empty>;

grpc::auth::SessionCreateResponse session_response(const std::string &token) {
    grpc::auth::SessionCreateResponse res;
    res.set_token(token);
    res.mutable_session()->set_key("3f3a1b0e-7c2e-4a8f-9d6b-2a1c5e8f0b41");
    res.mutable_session()->set_credential(CREDENTIAL);
    res.mutable_session()->mutable_subject()->set_type("user");
    res.mutable_session()->mutable_subject()->set_key("u");
    return res;
}

/// @brief a login transport that answers one login with the session "abc" and err.
std::unique_ptr<MockCreateClient>
login_client(const x::errors::Error &err = x::errors::NIL) {
    return std::make_unique<MockCreateClient>(session_response("abc"), err);
}

/// @brief a login transport that answers two logins with the sessions "abc" and
/// "def".
std::unique_ptr<MockCreateClient> two_login_client() {
    return std::make_unique<MockCreateClient>(
        std::vector{session_response("abc"), session_response("def")},
        std::vector<x::errors::Error>{x::errors::NIL, x::errors::NIL}
    );
}

/// @brief a logout transport that answers one logout with err.
std::unique_ptr<MockDeleteClient>
logout_client(const x::errors::Error &err = x::errors::NIL) {
    return std::make_unique<MockDeleteClient>(google::protobuf::Empty(), err);
}

/// @brief a login transport whose first login waits for release.
class HeldCreateClient final : public SessionCreateClient {
public:
    std::atomic<int> logins = 0;
    std::promise<void> entered;
    std::promise<void> released;
    std::shared_future<void> release = released.get_future().share();

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::auth::SessionCreateResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::auth::SessionCreateRequest &,
        const freighter::SendOptions &
    ) override {
        if (this->logins++ == 0) {
            this->entered.set_value();
            this->release.wait();
        }
        return {session_response("abc"), x::errors::NIL};
    }
};

std::shared_ptr<Middleware> middleware_with(
    std::unique_ptr<SessionCreateClient> create,
    std::unique_ptr<SessionDeleteClient> del = nullptr
) {
    return std::make_shared<Middleware>(
        std::move(create),
        std::move(del),
        password_proof("synnax", "seldon")
    );
}
}

/// @brief it should correctly authenticate with a Synnax cluster.
TEST(TestAuth, LoginHappyPath) {
    const auto mw = middleware_with(login_client());
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    auto v = 1;
    const auto r = ASSERT_NIL_P(mock_client.send("", v));
    ASSERT_EQ(r, 1);
    ASSERT_EQ(mw->current_session().subject.type, "user");
}

/// @brief it should log in by the deadline of the request that needs the session.
TEST(TestAuth, LoginUsesTheDeadlineOfTheRequest) {
    auto mock_create_client = login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    auto v = 1;
    const auto deadline = std::chrono::system_clock::now() + std::chrono::seconds(10);
    ASSERT_NIL_P(mock_client.send_until("", v, deadline));
    ASSERT_EQ(create->deadlines.size(), 1);
    ASSERT_EQ(create->deadlines[0], deadline);
}

/// @brief it should log in by the deadline of a request that also has a canceler.
TEST(TestAuth, LoginUsesTheDeadlineOfACancellableRequest) {
    auto mock_create_client = login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    const auto deadline = std::chrono::system_clock::now() + std::chrono::seconds(10);
    ASSERT_NIL(mw->authenticate(deadline, std::make_shared<freighter::Canceler>()));
    ASSERT_EQ(create->deadlines.size(), 1);
    ASSERT_EQ(create->deadlines[0], deadline);
}

/// @brief it should not send the login of a request whose canceler cancelled.
TEST(TestAuth, LoginCancelledWithRequest) {
    auto mock_create_client = login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    auto v = 1;
    ASSERT_OCCURRED_AS_P(
        mock_client.send_cancellable("", v, canceler),
        x::errors::CANCELLED
    );
    ASSERT_EQ(create->requests.size(), 0);
    ASSERT_EQ(ASSERT_NIL_P(mock_client.send("", v)), 1);
    ASSERT_EQ(create->requests.size(), 1);
}

/// @brief it should end the wait of a cancelled login on the login of another thread.
TEST(TestAuth, LoginCancelledWhileOtherLoginRuns) {
    auto create = std::make_unique<HeldCreateClient>();
    auto *held = create.get();
    auto entered = held->entered.get_future();
    const auto mw = middleware_with(std::move(create));
    auto first = std::async(std::launch::async, [&] { return mw->authenticate(); });
    entered.wait();
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto second = std::async(std::launch::async, [&] {
        return mw->authenticate({}, canceler);
    });
    EXPECT_EQ(
        second.wait_for(std::chrono::milliseconds(50)),
        std::future_status::timeout
    );
    canceler->cancel();
    ASSERT_OCCURRED_AS(second.get(), x::errors::CANCELLED);
    held->released.set_value();
    ASSERT_NIL(first.get());
}

/// @brief it should end the wait of a login on the login of another thread at its
/// deadline.
TEST(TestAuth, LoginTimesOutWhileOtherLoginRuns) {
    auto create = std::make_unique<HeldCreateClient>();
    auto *held = create.get();
    auto entered = held->entered.get_future();
    const auto mw = middleware_with(std::move(create));
    auto first = std::async(std::launch::async, [&] { return mw->authenticate(); });
    entered.wait();
    const auto deadline = std::chrono::system_clock::now() +
                          std::chrono::milliseconds(50);
    const auto err = mw->authenticate(deadline);
    held->released.set_value();
    ASSERT_OCCURRED_AS(err, freighter::TIMEOUT);
    ASSERT_NIL(first.get());
}

namespace {
/// @brief a Core that answers no login. Each login waits until it is cancelled.
class UnresponsiveLogin final : public grpc::auth::AuthSessionCreateService::Service {
public:
    ::grpc::Status Exec(
        ::grpc::ServerContext *context,
        const grpc::auth::SessionCreateRequest *,
        grpc::auth::SessionCreateResponse *
    ) override {
        while (!context->IsCancelled())
            std::this_thread::sleep_for(std::chrono::milliseconds(10));
        return {::grpc::StatusCode::CANCELLED, "cancelled"};
    }
};
}

/// @brief it should return at its deadline a login to a Core that does not answer.
TEST(TestAuth, LoginToUnresponsiveCoreTimesOut) {
    UnresponsiveLogin service;
    int port = 0;
    ::grpc::ServerBuilder builder;
    builder.AddListeningPort("127.0.0.1:0", ::grpc::InsecureServerCredentials(), &port);
    builder.RegisterService(&service);
    const auto server = builder.BuildAndStart();
    const auto mw = middleware_with(
        std::make_unique<freighter::grpc::UnaryClient<
            grpc::auth::SessionCreateRequest,
            grpc::auth::SessionCreateResponse,
            grpc::auth::AuthSessionCreateService>>(
            std::make_shared<freighter::grpc::Pool>(),
            "127.0.0.1:" + std::to_string(port)
        )
    );
    const auto deadline = std::chrono::system_clock::now() +
                          std::chrono::milliseconds(100);
    auto login = std::async(std::launch::async, [&] {
        return mw->authenticate(deadline);
    });
    // Far shorter than the pool's own timeout, so a login without the deadline fails.
    const auto status = login.wait_for(std::chrono::seconds(5));
    server->Shutdown(std::chrono::system_clock::now());
    ASSERT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS(login.get(), freighter::TIMEOUT);
}

/// @brief it should open one session for requests that start while a login runs.
TEST(TestAuth, ConcurrentRequestsShareLogin) {
    auto create = std::make_unique<HeldCreateClient>();
    auto *held = create.get();
    auto entered = held->entered.get_future();
    const auto mw = middleware_with(std::move(create));
    auto first_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    auto second_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    first_client.use(mw);
    second_client.use(mw);
    auto first = std::async(std::launch::async, [&] {
        auto v = 1;
        return first_client.send("", v);
    });
    entered.wait();
    auto second = std::async(std::launch::async, [&] {
        auto v = 1;
        return second_client.send("", v);
    });
    EXPECT_EQ(
        second.wait_for(std::chrono::milliseconds(50)),
        std::future_status::timeout
    );
    held->released.set_value();
    ASSERT_EQ(ASSERT_NIL_P(first.get()), 1);
    ASSERT_EQ(ASSERT_NIL_P(second.get()), 1);
    ASSERT_EQ(held->logins, 1);
}

/// @brief it should send a password proof when logging in.
TEST(TestAuth, LoginSendsPasswordProof) {
    auto mock_create_client = login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    ASSERT_NIL(mw->authenticate());
    ASSERT_EQ(create->requests.size(), 1);
    ASSERT_EQ(create->requests[0].proof().method(), "password");
    ASSERT_EQ(create->requests[0].proof().username(), "synnax");
    ASSERT_EQ(create->requests[0].proof().password(), "seldon");
}

/// @brief it should fail every login and request with the error it was given in place
/// of a proof.
TEST(TestAuth, FailsWithoutProof) {
    const x::errors::Error err(x::errors::VALIDATION, "no credentials");
    const auto mw = std::make_shared<Middleware>(err);
    ASSERT_OCCURRED_AS(mw->authenticate(), x::errors::VALIDATION);
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), x::errors::VALIDATION);
    ASSERT_NIL(mw->log_out());
}

/// @brief it should log in with an API key proof.
TEST(TestAuth, LoginSendsAPIKeyProof) {
    auto mock_create_client = login_client();
    auto *create = mock_create_client.get();
    const auto mw = std::make_shared<Middleware>(
        std::move(mock_create_client),
        nullptr,
        api_key_proof("syk_key")
    );
    ASSERT_NIL(mw->authenticate());
    ASSERT_EQ(create->requests.size(), 1);
    ASSERT_EQ(create->requests[0].proof().method(), "api_key");
    ASSERT_EQ(create->requests[0].proof().key(), "syk_key");
    ASSERT_TRUE(create->requests[0].proof().username().empty());
}

/// @brief it should return an error if credentials are invalid.
TEST(TestAuth, LoginInvalidCredentials) {
    const auto mw = middleware_with(login_client(ERR_INVALID_CREDENTIALS));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_INVALID_CREDENTIALS);
}

/// @brief it should retry authentication if the authentication token is invalid.
TEST(TestAuth, LoginRetry) {
    const auto mw = middleware_with(two_login_client());
    auto mock_client = freighter::testutil::UnaryClient<int, int>{
        {1, 1},
        {x::errors::Error(ERR_INVALID_TOKEN, ""), x::errors::NIL}
    };
    mock_client.use(mw);
    auto v = 1;
    const auto r = ASSERT_NIL_P(mock_client.send("", v));
    ASSERT_EQ(r, 1);
}

/// @brief fails every request with an invalid-token error.
class RejectAll final : public freighter::PassthroughMiddleware {
public:
    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &) override {
        return {context, x::errors::Error(ERR_INVALID_TOKEN, "")};
    }
};

/// @brief it should return the token error after a bounded number of logins when the
/// Core rejects every fresh session.
TEST(TestAuth, LoginRetryGivesUp) {
    auto mock_create_client = std::make_unique<MockCreateClient>(
        std::vector(10, session_response("abc")),
        std::vector(10, x::errors::NIL)
    );
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    mock_client.use(std::make_shared<RejectAll>());
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_INVALID_TOKEN);
    ASSERT_EQ(create->requests.size(), 4);
}

/// @brief it should not log in again with a password after a revocation, until the
/// caller does.
TEST(TestAuth, RevocationStopsPassword) {
    for (const auto &revoked: REVOKED_ERRORS) {
        auto mock_create_client = two_login_client();
        auto *create = mock_create_client.get();
        const auto mw = middleware_with(std::move(mock_create_client));
        auto mock_client = freighter::testutil::UnaryClient<int, int>{
            {1, 1},
            {x::errors::Error(revoked, "ended"), x::errors::NIL}
        };
        mock_client.use(mw);
        auto v = 1;
        ASSERT_OCCURRED_AS_P(mock_client.send("", v), revoked);
        ASSERT_OCCURRED_AS_P(mock_client.send("", v), revoked);
        ASSERT_EQ(create->requests.size(), 1);
        ASSERT_NIL(mw->authenticate());
        ASSERT_NIL_P(mock_client.send("", v));
        ASSERT_EQ(create->requests.size(), 2);
    }
}

/// @brief it should log in again with an API key after a revocation, as a Driver does.
TEST(TestAuth, RevocationKeepsAPIKey) {
    for (const auto &revoked: REVOKED_ERRORS) {
        auto mock_create_client = two_login_client();
        auto *create = mock_create_client.get();
        const auto mw = std::make_shared<Middleware>(
            std::move(mock_create_client),
            nullptr,
            api_key_proof("syk_key")
        );
        auto mock_client = freighter::testutil::UnaryClient<int, int>{
            {1, 1},
            {x::errors::Error(revoked, "ended"), x::errors::NIL}
        };
        mock_client.use(mw);
        auto v = 1;
        ASSERT_NIL_P(mock_client.send("", v));
        ASSERT_EQ(create->requests.size(), 2);
    }
}

/// @brief fails every request as revoked.
class RevokeAll final : public freighter::PassthroughMiddleware {
public:
    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &) override {
        return {context, x::errors::Error(ERR_SESSION_REVOKED, "ended")};
    }
};

/// @brief it should return an error that a caller retries when a stream of a client
/// with an API key ends, so that a rack comes back.
TEST(TestAuth, RevocationIsTransientWithAPIKey) {
    const auto mw = std::make_shared<Middleware>(
        std::make_unique<MockCreateClient>(
            std::vector(10, session_response("abc")),
            std::vector(10, x::errors::NIL)
        ),
        nullptr,
        api_key_proof("syk_key")
    );
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    mock_client.use(std::make_shared<RevokeAll>());
    auto v = 1;
    const auto [_, err] = mock_client.send("", v);
    ASSERT_TRUE(err.matches(ERR_INVALID_TOKEN));
    ASSERT_FALSE(err.matches(REVOKED_ERRORS));
}

/// @brief it should ask why the session ended with the same token before it logs in
/// again with a password.
TEST(TestAuth, SessionEndedAsksWhyWithPassword) {
    auto mock_create_client = two_login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{
        {1, 1},
        {x::errors::Error(ERR_SESSION_ENDED, ""),
         x::errors::Error(ERR_SESSION_REVOKED, "")}
    };
    mock_client.use(mw);
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_SESSION_ENDED);
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_SESSION_REVOKED);
    ASSERT_EQ(create->requests.size(), 1);
}

/// @brief it should return a session-ended error instead of retrying, and log in again
/// with an API key on the next request.
TEST(TestAuth, SessionEndedReturnsWithoutRetry) {
    auto mock_create_client = two_login_client();
    auto *create = mock_create_client.get();
    const auto mw = std::make_shared<Middleware>(
        std::move(mock_create_client),
        nullptr,
        api_key_proof("syk_key")
    );
    auto mock_client = freighter::testutil::UnaryClient<int, int>{
        {1, 1},
        {x::errors::Error(ERR_SESSION_ENDED, ""), x::errors::NIL}
    };
    mock_client.use(mw);
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_SESSION_ENDED);
    ASSERT_EQ(create->requests.size(), 1);
    ASSERT_NIL_P(mock_client.send("", v));
    ASSERT_EQ(create->requests.size(), 2);
}

/// @brief logs in again once while a request is in flight, then fails that request as
/// if its older session had ended.
class ReloginThenEnd final : public freighter::PassthroughMiddleware {
    auth::Middleware &mw;
    bool done = false;

public:
    explicit ReloginThenEnd(auth::Middleware &mw): mw(mw) {}

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        if (this->done) return next(context);
        this->done = true;
        if (const auto err = this->mw.authenticate()) return {context, err};
        return {context, x::errors::Error(ERR_SESSION_ENDED, "")};
    }
};

/// @brief it should keep a newer session when a request on an older one fails.
TEST(TestAuth, StaleFailureKeepsNewerSession) {
    auto mock_create_client = two_login_client();
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    auto mock_client = freighter::testutil::UnaryClient<int, int>{
        {1, 1},
        {x::errors::NIL, x::errors::NIL}
    };
    mock_client.use(mw);
    mock_client.use(std::make_shared<ReloginThenEnd>(*mw));
    auto v = 1;
    ASSERT_OCCURRED_AS_P(mock_client.send("", v), ERR_SESSION_ENDED);
    ASSERT_EQ(create->requests.size(), 2);
    ASSERT_NIL_P(mock_client.send("", v));
    ASSERT_EQ(create->requests.size(), 2);
}

/// @brief it should end the session on logout and send the token with the request.
TEST(TestAuth, Logout) {
    auto mock_create_client = login_client();
    auto mock_delete_client = logout_client();
    auto *del = mock_delete_client.get();
    const auto mw = middleware_with(
        std::move(mock_create_client),
        std::move(mock_delete_client)
    );
    ASSERT_NIL(mw->authenticate());
    const auto key = mw->current_session().key;
    ASSERT_NIL(mw->log_out());
    ASSERT_EQ(del->requests.size(), 1);
    ASSERT_EQ(del->requests[0].keys_size(), 1);
    ASSERT_EQ(del->requests[0].keys(0), key.to_string());
    ASSERT_TRUE(mw->current_session().key.is_nil());
    ASSERT_NIL(mw->log_out());
    ASSERT_EQ(del->requests.size(), 1);
}

class DeadlineProbe final : public freighter::PassthroughMiddleware {
public:
    std::vector<bool> deadlines;

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        deadlines.push_back(context.deadline.has_value());
        return next(context);
    }
};

/// @brief it should bound the logout request so an unanswered Core cannot hang it.
TEST(TestAuth, LogoutCarriesDeadline) {
    auto mock_create_client = login_client();
    auto mock_delete_client = logout_client();
    auto *del = mock_delete_client.get();
    const auto mw = middleware_with(
        std::move(mock_create_client),
        std::move(mock_delete_client)
    );
    const auto probe = std::make_shared<DeadlineProbe>();
    del->use(probe);
    ASSERT_NIL(mw->authenticate());
    ASSERT_NIL(mw->log_out());
    ASSERT_EQ(probe->deadlines, std::vector{true});
}

/// @brief it should treat a session the Core already ended as logged out.
TEST(TestAuth, LogoutAfterSessionEnded) {
    const auto mw = middleware_with(
        login_client(),
        logout_client(x::errors::Error(ERR_SESSION_ENDED, ""))
    );
    ASSERT_NIL(mw->authenticate());
    ASSERT_NIL(mw->log_out());
    ASSERT_TRUE(mw->current_session().key.is_nil());
}

// Middleware::delete_sessions is deprecated, but keeps its specs until its removal.
#ifdef __GNUC__
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wdeprecated-declarations"
#endif
/// @brief it should keep its own session when ending another one.
TEST(TestAuth, DeleteOtherSession) {
    auto mock_create_client = login_client();
    auto mock_delete_client = logout_client();
    auto *del = mock_delete_client.get();
    const auto mw = middleware_with(
        std::move(mock_create_client),
        std::move(mock_delete_client)
    );
    const auto other = x::uuid::create();
    ASSERT_NIL(mw->delete_sessions({other}));
    ASSERT_EQ(del->requests.size(), 1);
    ASSERT_EQ(del->requests[0].keys(0), other.to_string());
    ASSERT_FALSE(mw->current_session().key.is_nil());
}

/// @brief it should forget its own session when ending it.
TEST(TestAuth, DeleteOwnSession) {
    const auto mw = middleware_with(login_client(), logout_client());
    ASSERT_NIL(mw->authenticate());
    ASSERT_NIL(mw->delete_sessions({mw->current_session().key}));
    ASSERT_TRUE(mw->current_session().key.is_nil());
}
#ifdef __GNUC__
#pragma GCC diagnostic pop
#endif

/// @brief it should reject a session whose key is not a UUID and log in again on the
/// next request.
TEST(TestAuth, AuthenticateRejectsNonUUIDSessionKey) {
    auto bad = session_response("abc");
    bad.mutable_session()->set_key("not-a-uuid");
    auto mock_create_client = std::make_unique<MockCreateClient>(
        std::vector{bad, session_response("def")},
        std::vector<x::errors::Error>{x::errors::NIL, x::errors::NIL}
    );
    auto *create = mock_create_client.get();
    const auto mw = middleware_with(std::move(mock_create_client));
    ASSERT_OCCURRED_AS(mw->authenticate(), x::uuid::INVALID);
    ASSERT_TRUE(mw->current_session().key.is_nil());
    auto mock_client = freighter::testutil::UnaryClient<int, int>{1, x::errors::NIL};
    mock_client.use(mw);
    auto v = 1;
    ASSERT_NIL_P(mock_client.send("", v));
    ASSERT_EQ(create->requests.size(), 2);
}

/// @brief it should reject a session whose credential is not a UUID and stay logged
/// out.
TEST(TestAuth, AuthenticateRejectsNonUUIDCredential) {
    auto bad = session_response("abc");
    bad.mutable_session()->set_credential("not-a-uuid");
    auto mock_create_client = std::make_unique<MockCreateClient>(
        std::vector{bad, session_response("def")},
        std::vector<x::errors::Error>{x::errors::NIL, x::errors::NIL}
    );
    auto *create = mock_create_client.get();
    const auto mw = std::make_shared<Middleware>(
        std::move(mock_create_client),
        nullptr,
        api_key_proof("syk_key")
    );
    ASSERT_OCCURRED_AS(mw->authenticate(), x::uuid::INVALID);
    ASSERT_TRUE(mw->current_session().key.is_nil());
    ASSERT_NIL(mw->authenticate());
    ASSERT_EQ(create->requests.size(), 2);
}
}

namespace synnax::auth {
namespace {
using MockRotateClient = freighter::testutil::
    UnaryClient<grpc::auth::APIKeyRotateRequest, grpc::auth::APIKeyCreateResponse>;

std::shared_ptr<Middleware>
rotating_middleware(std::unique_ptr<MockRotateClient> rotate) {
    return std::make_shared<Middleware>(
        login_client(),
        nullptr,
        api_key_proof("syk_old"),
        std::move(rotate)
    );
}
}

/// @brief it should log in, send the API key it logs in with, keep its session, and
/// use the new key from then on.
TEST(TestAuth, RotateAPIKey) {
    grpc::auth::APIKeyCreateResponse res;
    res.set_token("syk_new");
    res.mutable_key()->set_key(CREDENTIAL);
    auto rotate = std::make_unique<MockRotateClient>(
        std::vector{res, res},
        std::vector<x::errors::Error>{x::errors::NIL, x::errors::NIL}
    );
    const auto *sent = rotate.get();
    const auto mw = rotating_middleware(std::move(rotate));
    const auto rotated = ASSERT_NIL_P(mw->rotate_api_key());
    ASSERT_EQ(rotated.token, "syk_new");
    ASSERT_EQ(rotated.key.key.to_string(), CREDENTIAL);
    ASSERT_EQ(sent->requests[0].token(), "syk_old");
    ASSERT_EQ(sent->params[0].at(HEADER_KEY), HEADER_VALUE_PREFIX + "abc");
    const auto session = mw->current_session().key;
    ASSERT_FALSE(session.is_nil());
    ASSERT_NIL_P(mw->rotate_api_key());
    ASSERT_EQ(sent->requests[1].token(), "syk_new");
    ASSERT_EQ(mw->current_session().key, session);
}

/// @brief it should run save with the new key before it uses the key, and keep the old
/// key when save fails.
TEST(TestAuth, RotateAPIKeySave) {
    grpc::auth::APIKeyCreateResponse res;
    res.set_token("syk_new");
    res.mutable_key()->set_key(CREDENTIAL);
    auto rotate = std::make_unique<MockRotateClient>(
        std::vector{res, res, res},
        std::vector<x::errors::Error>{x::errors::NIL, x::errors::NIL, x::errors::NIL}
    );
    const auto *sent = rotate.get();
    const auto mw = rotating_middleware(std::move(rotate));
    std::vector<std::string> saved;
    const auto rotated = ASSERT_OCCURRED_AS_P(
        mw->rotate_api_key([&](const std::string &token) {
            saved.push_back(token);
            return x::errors::Error(x::errors::VALIDATION, "disk full");
        }),
        x::errors::VALIDATION
    );
    ASSERT_EQ(rotated.token, "syk_new");
    ASSERT_NIL_P(mw->rotate_api_key([&](const std::string &token) {
        saved.push_back(token);
        return x::errors::NIL;
    }));
    ASSERT_EQ(sent->requests[1].token(), "syk_old");
    ASSERT_EQ(saved, (std::vector<std::string>{"syk_new", "syk_new"}));
    ASSERT_NIL_P(mw->rotate_api_key());
    ASSERT_EQ(sent->requests[2].token(), "syk_new");
}

/// @brief it should send each rotation with the token of the one before it when several
/// threads rotate the key at once.
TEST(TestAuth, RotateAPIKeyFromSeveralThreads) {
    constexpr int COUNT = 8;
    std::vector<grpc::auth::APIKeyCreateResponse> responses;
    std::vector<std::string> expected{"syk_old"};
    for (int i = 0; i < COUNT; i++) {
        responses.emplace_back();
        responses.back().set_token("syk_" + std::to_string(i));
        responses.back().mutable_key()->set_key(CREDENTIAL);
        expected.push_back(responses.back().token());
    }
    expected.pop_back();
    auto rotate = std::make_unique<MockRotateClient>(
        responses,
        std::vector<x::errors::Error>(COUNT, x::errors::NIL)
    );
    const auto *sent = rotate.get();
    const auto mw = rotating_middleware(std::move(rotate));
    std::latch start(COUNT);
    std::vector<std::thread> threads;
    threads.reserve(COUNT);
    for (int i = 0; i < COUNT; i++)
        threads.emplace_back([&] {
            start.arrive_and_wait();
            ASSERT_NIL_P(mw->rotate_api_key());
        });
    for (auto &thread: threads)
        thread.join();
    std::vector<std::string> tokens;
    tokens.reserve(sent->requests.size());
    for (const auto &req: sent->requests)
        tokens.push_back(req.token());
    ASSERT_EQ(tokens, expected);
}

/// @brief it should forget its session when the Core no longer holds it.
TEST(TestAuth, RotateAPIKeyEndedSession) {
    const auto mw = rotating_middleware(
        std::make_unique<MockRotateClient>(
            grpc::auth::APIKeyCreateResponse(),
            ERR_INVALID_TOKEN
        )
    );
    ASSERT_OCCURRED_AS_P(mw->rotate_api_key(), ERR_INVALID_TOKEN);
    ASSERT_TRUE(mw->current_session().key.is_nil());
}
}
