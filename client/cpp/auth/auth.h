// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <functional>
#include <mutex>
#include <optional>
#include <string>
#include <tuple>
#include <vector>

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/auth/json.gen.h"
#include "client/cpp/auth/subject.h"
#include "client/cpp/auth/types.gen.h"
#include "client/cpp/resource/id.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

namespace google::protobuf {
class Empty;
}

namespace grpc::auth {
class Proof;
class Session;
class SessionCreateRequest;
class SessionCreateResponse;
class SessionDeleteRequest;
}

namespace synnax::auth {
/// @brief auth metadata key. It must be lowercase, as gRPC panics on uppercase keys.
const std::string HEADER_KEY = "authorization";
/// @brief auth token prefix that will be parsed by the cluster.
const std::string HEADER_VALUE_PREFIX = "Bearer ";

/// @brief transport that opens a session from a proof.
using SessionCreateClient = freighter::
    UnaryClient<grpc::auth::SessionCreateRequest, grpc::auth::SessionCreateResponse>;
/// @brief transport that ends sessions.
using SessionDeleteClient = freighter::
    UnaryClient<grpc::auth::SessionDeleteRequest, google::protobuf::Empty>;

inline const x::errors::Error ERR = x::errors::SY.sub("auth");
inline const x::errors::Error ERR_INVALID_TOKEN = ERR.sub("invalid_token");
/// @brief a person ended the session. Only a client without an API key returns it, as
/// a client with one logs in again.
inline const x::errors::Error ERR_SESSION_REVOKED = ERR_INVALID_TOKEN.sub(
    "session_revoked"
);
/// @brief the session ended because the password that opened it changed.
inline const x::errors::Error ERR_PASSWORD_CHANGED = ERR_INVALID_TOKEN.sub(
    "password_changed"
);
inline const x::errors::Error ERR_EXPIRED_TOKEN = ERR.sub("expired_token");
inline const x::errors::Error ERR_SESSION_ENDED = ERR.sub("session_ended");
inline const x::errors::Error ERR_INVALID_CREDENTIALS = ERR.sub("invalid-credentials");
inline const x::errors::Error ERR_ACCESS_DENIED = ERR.sub("access_denied");
/// @brief the Core runs too many password checks at once to check another. The
/// credentials are not rejected, so the caller can try again later.
inline const x::errors::Error ERR_BUSY = ERR.sub("busy");
/// @returns whether err refuses the client and not one request, so the Core decided
/// nothing about the request and accepts it once the client can log in.
inline bool refuses_login(const x::errors::Error &err) {
    return err.matches(ERR) && !err.matches(ERR_ACCESS_DENIED);
}
/// @brief errors after which a request logs in again and retries.
const std::vector RETRY_ON_ERRORS = {ERR_INVALID_TOKEN, ERR_EXPIRED_TOKEN};
/// @brief the most times a request logs in again after a token error.
constexpr int MAX_RETRIES = 3;
/// @brief errors after which a client with a password does not log in again by itself.
const std::vector REVOKED_ERRORS = {ERR_SESSION_REVOKED, ERR_PASSWORD_CHANGED};
/// @brief errors meaning the Core no longer holds the session.
const std::vector ENDED_ERRORS = {
    ERR_INVALID_TOKEN,
    ERR_EXPIRED_TOKEN,
    ERR_SESSION_ENDED
};

/// @brief returns a proof that logs in with a username and password.
grpc::auth::Proof
password_proof(const std::string &username, const std::string &password);

/// @brief returns a proof that logs in with an API key.
grpc::auth::Proof api_key_proof(const std::string &key);

/// @brief returns the session in a gRPC message. Returns an error when a key in the
/// message is not a UUID.
std::pair<Session, x::errors::Error> session_from_pb(const grpc::auth::Session &pb);

/// @brief auth::Middleware logs in with its proof, a password or an API key, holds the
/// session, and attaches its token to every request. Middleware has no preference on
/// order when provided to use. It is safe to use concurrently.
class Middleware final : public freighter::PassthroughMiddleware {
    /// @brief how long a logout waits for the Core before giving up. The client's
    /// destructor logs out, so an unanswered request must not hang it.
    static constexpr auto LOGOUT_TIMEOUT = std::chrono::seconds(5);

    /// @brief adds the token to the session requests the Middleware sends itself.
    class TokenHeader final : public freighter::PassthroughMiddleware {
        std::function<std::string()> token;

    public:
        explicit TokenHeader(std::function<std::string()> token):
            token(std::move(token)) {}

        std::pair<freighter::Context, x::errors::Error>
        operator()(freighter::Context context, freighter::Next &next) override {
            context.set(HEADER_KEY, HEADER_VALUE_PREFIX + this->token());
            return next(context);
        }
    };

    class Deadline final : public freighter::PassthroughMiddleware {
        std::chrono::milliseconds timeout;

    public:
        explicit Deadline(const std::chrono::milliseconds timeout): timeout(timeout) {}

        std::pair<freighter::Context, x::errors::Error>
        operator()(freighter::Context context, freighter::Next &next) override {
            context.deadline = std::chrono::system_clock::now() + this->timeout;
            return next(context);
        }
    };

    std::string token;
    /// Valid only when authenticated.
    Session session;
    /// Whether the middleware has successfully authenticated with the server.
    std::atomic<bool> authenticated = false;
    std::unique_ptr<SessionCreateClient> create_client;
    std::unique_ptr<SessionDeleteClient> delete_client;
    std::unique_ptr<apikey::RotateClient> rotate_client;
    std::unique_ptr<grpc::auth::Proof> proof;
    /// The error of every login, when there is no proof to log in with.
    x::errors::Error no_proof_err;
    /// Why the Core revoked the session, until authenticate opens another.
    x::errors::Error revocation;
    /// Guards token, session, proof, and revocation.
    std::mutex mu;
    /// Guards logging_in, so that one thread logs in at a time.
    std::mutex login_mu;
    /// @brief held for a whole rotation, so that a second one never sends a token that
    /// the first one replaces.
    std::mutex rotate_mu;
    std::condition_variable login_cv;
    bool logging_in = false;

    std::string current_token() {
        std::lock_guard lock(mu);
        return this->token;
    }

    /// Clears the session only if it still holds token, so a late failure from an
    /// older session does not erase a newer one.
    void forget(const std::string &token) {
        std::lock_guard lock(mu);
        if (this->token != token) return;
        this->authenticated = false;
        this->token.clear();
        this->session = Session();
    }

    /// Whether the proof is an API key, which works until it is deleted.
    bool keyed();

    /// Forgets the session of token after err, a token error. After a revocation, a
    /// client without an API key does not log in again.
    void end_session(const std::string &token, const x::errors::Error &err);

    /// Returns why the Core revoked the session, or NIL when a request may log in.
    x::errors::Error revoked() {
        std::lock_guard lock(mu);
        return this->authenticated ? x::errors::NIL : this->revocation;
    }

    x::errors::Error create_session(
        std::optional<std::chrono::system_clock::time_point> deadline,
        const std::shared_ptr<freighter::Canceler> &canceler
    );

    /// Logs in. When only_if_needed is set, it first waits for a login in flight and
    /// does not log in again if that login opened a session. The wait ends at the
    /// deadline with freighter::TIMEOUT. It returns the reason when the Core revoked
    /// the last session.
    x::errors::Error log_in(
        const std::optional<std::chrono::system_clock::time_point> deadline,
        const std::shared_ptr<freighter::Canceler> &canceler,
        const bool only_if_needed
    ) {
        if (only_if_needed)
            if (const auto err = this->revoked()) return err;
        // Guarded by login_mu. The hold comes before login_mu is locked, as cancel
        // calls the held function under the canceler's own lock.
        bool cancelled = false;
        std::optional<freighter::Canceler::Hold> held;
        if (canceler != nullptr) {
            held = canceler->hold([this, &cancelled] {
                std::lock_guard lock(this->login_mu);
                cancelled = true;
                this->login_cv.notify_all();
            });
            if (!held.has_value()) return x::errors::CANCELLED;
        }
        std::unique_lock lock(this->login_mu);
        const auto idle = [&] { return !this->logging_in || cancelled; };
        if (!deadline.has_value())
            this->login_cv.wait(lock, idle);
        else if (!this->login_cv.wait_until(lock, *deadline, idle))
            return freighter::TIMEOUT;
        const auto was_cancelled = cancelled;
        const auto skip = !was_cancelled && only_if_needed && this->authenticated;
        if (!was_cancelled && !skip) this->logging_in = true;
        lock.unlock();
        held.reset();
        if (was_cancelled) return x::errors::CANCELLED;
        if (skip) return x::errors::NIL;
        const auto err = this->create_session(deadline, canceler);
        lock.lock();
        this->logging_in = false;
        this->login_cv.notify_all();
        return err;
    }

public:
    Middleware(
        std::unique_ptr<SessionCreateClient> create_client,
        std::unique_ptr<SessionDeleteClient> delete_client,
        grpc::auth::Proof proof,
        std::unique_ptr<apikey::RotateClient> rotate_client = nullptr
    );

    /// @brief makes a Middleware that has no proof, so every login fails with err and
    /// sends nothing.
    explicit Middleware(const x::errors::Error &err);

    ~Middleware() override;

    /// @returns whether the middleware logs in with an API key.
    [[nodiscard]] bool uses_api_key();

    /// @brief opens a session with the proof provided when constructing the Synnax
    /// client, or the token of the last rotation. It also logs in after the Core
    /// revoked the last session.
    /// @param deadline the time at which the login gives up with freighter::TIMEOUT,
    /// also while it waits for the login of another thread. Unset means the
    /// transport's own timeout.
    /// @param canceler ends the login from another thread, which then returns
    /// x::errors::CANCELLED. Null leaves the login to synnax::Config::canceler.
    x::errors::Error authenticate(
        const std::optional<std::chrono::system_clock::time_point> deadline = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) {
        return this->log_in(deadline, canceler, false);
    }

    /// @brief returns the session the client holds. Only valid once authenticated.
    Session current_session() {
        std::lock_guard lock(mu);
        return this->session;
    }

    /// @brief deprecated: use Synnax::sessions.del. Removed in 0.64. Ends the given
    /// sessions. Ending the client's own session forgets it.
    [[deprecated("Use Synnax::sessions.del. Removed in 0.64.")]] x::errors::Error
    delete_sessions(const std::vector<SessionKey> &keys);

    /// @brief gives the API key that the client logged in with a new secret, and
    /// returns the key with its new token. The session stays open, and later logins
    /// use the new token. The old token logs in until the new token does. The key
    /// lasts as long as before, at most the Core's maximum key lifetime. Waits for a
    /// rotation that another thread runs, so save must not rotate the key.
    /// @param save runs with the new token before the client uses it. When it returns
    /// an error, later logins keep the old token, and rotate_api_key returns the new
    /// key and token with that error. Null means nothing runs.
    /// Returns a validation error when the client did not log in with an API key, and
    /// ERR_INVALID_CREDENTIALS when the key has expired.
    std::pair<apikey::New, x::errors::Error> rotate_api_key(
        const std::function<x::errors::Error(const std::string &token)> &save = nullptr
    );

    /// @brief ends the client's own session and forgets it. A later request logs in
    /// again. Does nothing when no session is open, and a session the Core already
    /// ended counts as logged out.
    x::errors::Error log_out();

    /// @brief deprecated alias of log_out. The next minor release removes it.
    [[deprecated("Use log_out.")]] x::errors::Error logout() { return this->log_out(); }

    /// @brief implements `freighter::Middleware`, ensuring that all requests to the
    /// Synnax Core are appropriately authenticated.
    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        return this->attempt(context, next, 0);
    }

private:
    std::pair<freighter::Context, x::errors::Error>
    attempt(freighter::Context context, freighter::Next &next, const int retries) {
        if (!this->authenticated)
            if (const auto err = this->log_in(context.deadline, context.canceler, true))
                return {context, err};
        const auto sent = this->current_token();
        context.set(HEADER_KEY, HEADER_VALUE_PREFIX + sent);
        auto [res_ctx, err] = next(context);
        // A session ending under an open stream closes that stream for good, so it
        // goes back to the caller to reopen.
        if (err.matches(ERR_SESSION_ENDED)) {
            this->end_session(sent, err);
            return {res_ctx, err};
        }
        if (err.matches(RETRY_ON_ERRORS) && retries < MAX_RETRIES) {
            this->end_session(sent, err);
            return this->attempt(context, next, retries + 1);
        }
        // The next request logs in with the API key, so the caller can try again.
        if (err.matches(REVOKED_ERRORS) && this->keyed())
            return {res_ctx, x::errors::Error(ERR_INVALID_TOKEN, err.data())};
        return {res_ctx, err};
    }
};
}
