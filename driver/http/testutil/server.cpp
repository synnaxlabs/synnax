// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <atomic>
#include <cctype>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <stdexcept>
#include <thread>

#include "driver/http/testutil/server.h"
// Disable GCC 13 false positive warning in <regex> header (included by httplib.h)
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include "httplib.h"
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif

namespace driver::http::testutil {
struct Server::Impl {
    std::unique_ptr<httplib::Server> svr;
    std::thread thread;
    std::atomic<bool> running{false};
    std::mutex stop_mu;
    std::condition_variable stop_cv;
    std::string host;
    bool secure{};
    std::string cert_path;
    std::string key_path;
    std::string client_ca_path;
    x::telem::TimeSpan handshake_delay;
    int port = 0;
    mutable std::mutex mu;
    std::vector<ReceivedRequest> requests;
    std::vector<Route> routes;
    std::vector<std::shared_ptr<std::atomic<int>>> failure_counters;

    static Method parse_httplib_method(const std::string &m) {
        if (m == "GET") return Method::GET;
        if (m == "HEAD") return Method::HEAD;
        if (m == "POST") return Method::POST;
        if (m == "PUT") return Method::PUT;
        if (m == "DELETE") return Method::DEL;
        if (m == "PATCH") return Method::PATCH;
        if (m == "OPTIONS") return Method::OPTIONS;
        if (m == "QUERY") return Method::QUERY_METHOD;
        throw std::runtime_error("unsupported HTTP method: " + m);
    }

    void log_request(const httplib::Request &req) {
        std::lock_guard lock(this->mu);
        std::multimap<std::string, std::string> headers(
            req.headers.begin(),
            req.headers.end()
        );
        std::multimap<std::string, std::string> params(
            req.params.begin(),
            req.params.end()
        );
        this->requests.push_back({
            .method = parse_httplib_method(req.method),
            .path = req.path,
            .body = req.body,
            .headers = std::move(headers),
            .query_params = std::move(params),
            .remote_port = req.remote_port,
        });
    }

    /// @brief waits for delay, or until the server stops, so tests never wait out a
    /// long delay.
    void wait(const x::telem::TimeSpan delay) {
        std::unique_lock lock(this->stop_mu);
        this->stop_cv.wait_for(lock, delay.chrono(), [this] {
            return !this->running.load();
        });
    }

    /// @brief OpenSSL callback on the first message of each TLS handshake.
    static int client_hello_callback(SSL *, int *, void *data) {
        auto *server = static_cast<Impl *>(data);
        server->wait(server->handshake_delay);
        return SSL_CLIENT_HELLO_SUCCESS;
    }

    void create_server() {
        if (this->secure) {
            auto ssl = std::make_unique<httplib::SSLServer>(
                this->cert_path.c_str(),
                this->key_path.c_str(),
                this->client_ca_path.empty() ? nullptr : this->client_ca_path.c_str()
            );
            if (ssl->is_valid() && this->handshake_delay > x::telem::TimeSpan::ZERO())
                SSL_CTX_set_client_hello_cb(
                    static_cast<SSL_CTX *>(ssl->tls_context()),
                    client_hello_callback,
                    this
                );
            this->svr = std::move(ssl);
        } else {
            this->svr = std::make_unique<httplib::Server>();
        }
        this->failure_counters.clear();
        for (const auto &route: this->routes)
            this->failure_counters.push_back(
                std::make_shared<std::atomic<int>>(route.remaining_failures)
            );
        for (size_t i = 0; i < this->routes.size(); i++)
            this->register_route(this->routes[i], this->failure_counters[i]);
    }

    void register_route(
        const Route &route,
        const std::shared_ptr<std::atomic<int>> &counter
    ) {
        auto handler = [this,
                        route,
                        counter](const httplib::Request &req, httplib::Response &res) {
            log_request(req);
            if (route.delay > x::telem::TimeSpan::ZERO()) this->wait(route.delay);
            if (!route.redirect_to.empty()) {
                res.status = route.status_code;
                res.set_redirect(route.redirect_to, route.status_code);
                return;
            }
            if (route.body_delay > x::telem::TimeSpan::ZERO()) {
                res.status = route.status_code;
                res.set_chunked_content_provider(
                    route.content_type,
                    [this, route](size_t, httplib::DataSink &sink) {
                        this->wait(route.body_delay);
                        sink.write(
                            route.response_body.data(),
                            route.response_body.size()
                        );
                        sink.done();
                        return true;
                    }
                );
                return;
            }
            if (route.remaining_failures > 0 && counter->fetch_sub(1) <= 0) {
                res.status = route.recovered_status_code;
                res.set_content(R"({"status":"ok"})", route.content_type);
            } else {
                res.status = route.live_status_code ? route.live_status_code->load()
                                                    : route.status_code;
                res.set_content(route.response_body, route.content_type);
            }
        };

        switch (route.method) {
            case Method::GET:
                this->svr->Get(route.path, handler);
                break;
            case Method::POST:
                this->svr->Post(route.path, handler);
                break;
            case Method::PUT:
                this->svr->Put(route.path, handler);
                break;
            case Method::DEL:
                this->svr->Delete(route.path, handler);
                break;
            case Method::PATCH:
                this->svr->Patch(route.path, handler);
                break;
            case Method::OPTIONS:
                this->svr->Options(route.path, handler);
                break;
            case Method::HEAD:
                throw std::runtime_error("httplib does not support HEAD methods");
            case Method::QUERY_METHOD:
                throw std::runtime_error("httplib does not support QUERY methods");
        }
    }
};

Server::Server(const ServerConfig &config): impl(std::make_unique<Impl>()) {
    this->impl->host = config.host;
    this->impl->secure = config.secure;
    this->impl->cert_path = config.cert_path;
    this->impl->key_path = config.key_path;
    this->impl->client_ca_path = config.client_ca_path;
    this->impl->handshake_delay = config.handshake_delay;
    this->impl->routes = config.routes;
    this->impl->create_server();
}

Server::~Server() {
    this->stop();
}

x::errors::Error Server::start() {
    if (this->impl->running) return x::errors::NIL;
    // Recreate the httplib server so that start() works after a stop().
    this->impl->create_server();
    if (!this->impl->svr->is_valid())
        return x::errors::Error("mock server is not valid (bad TLS cert?)");
    // If we have a previous port (restart), reuse it so existing clients keep working.
    if (this->impl->port > 0) {
        if (!this->impl->svr->bind_to_port(this->impl->host, this->impl->port))
            return x::errors::Error(
                "failed to re-bind mock HTTP server to port " +
                std::to_string(this->impl->port)
            );
    } else {
        this->impl->port = this->impl->svr->bind_to_any_port(this->impl->host);
        if (this->impl->port < 0)
            return x::errors::Error("failed to bind mock HTTP server");
    }
    this->impl->running = true;
    this->impl->thread = std::thread([this] { this->impl->svr->listen_after_bind(); });
    this->impl->svr->wait_until_ready();
    return x::errors::NIL;
}

void Server::stop() {
    if (!this->impl->running) return;
    {
        std::lock_guard lock(this->impl->stop_mu);
        this->impl->running = false;
    }
    this->impl->stop_cv.notify_all();
    this->impl->svr->stop();
    if (this->impl->thread.joinable()) this->impl->thread.join();
}

std::string Server::base_url() const {
    const std::string scheme = this->impl->secure ? "https" : "http";
    return scheme + "://" + this->impl->host + ":" + std::to_string(this->impl->port);
}

std::vector<ReceivedRequest> Server::received_requests() const {
    std::lock_guard lock(this->impl->mu);
    return this->impl->requests;
}

void Server::clear_requests() {
    std::lock_guard lock(this->impl->mu);
    this->impl->requests.clear();
}
}

namespace driver::http::testutil {
namespace {
/// @returns the Content-Length of a request whose headers are head, or 0 if it has
/// none.
std::size_t content_length(std::string head) {
    std::ranges::transform(head, head.begin(), [](const unsigned char c) {
        return static_cast<char>(std::tolower(c));
    });
    const std::string key = "\r\ncontent-length:";
    const auto pos = head.find(key);
    if (pos == std::string::npos) return 0;
    return std::stoul(head.substr(pos + key.size()));
}

/// @brief reads one request from conn. @returns true if it read the whole request.
bool read_request(const socket_t conn) {
    std::string data;
    std::array<char, 4096> buf{};
    auto body_start = std::string::npos;
    std::size_t length = 0;
    while (true) {
        if (body_start == std::string::npos) {
            const auto end = data.find("\r\n\r\n");
            if (end != std::string::npos) {
                body_start = end + 4;
                length = content_length(data.substr(0, end));
            }
        }
        if (body_start != std::string::npos && data.size() >= body_start + length)
            return true;
        const auto n = ::recv(conn, buf.data(), static_cast<int>(buf.size()), 0);
        if (n <= 0) return false;
        data.append(buf.data(), static_cast<std::size_t>(n));
    }
}

/// @returns the loopback address at port.
sockaddr_in loopback(const int port) {
    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_port = htons(static_cast<std::uint16_t>(port));
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    return addr;
}
}

struct HangupServer::Impl {
    Hangup hangup = Hangup::CLOSE;
    std::vector<RawResponse> responses;
    socket_t listener = INVALID_SOCKET;
    int port = 0;
    std::atomic<bool> running = false;
    std::atomic<std::size_t> requests = 0;
    std::thread thread;

    void serve() {
        while (this->running) {
            const auto conn = ::accept(this->listener, nullptr, nullptr);
            if (conn == INVALID_SOCKET) continue;
            if (!this->running) {
                httplib::detail::close_socket(conn);
                break;
            }
            if (read_request(conn)) {
                const std::size_t i = this->requests++;
                if (i < this->responses.size()) {
                    const auto &[bytes, delay] = this->responses[i];
                    std::this_thread::sleep_for(delay.chrono());
                    ::send(conn, bytes.data(), static_cast<int>(bytes.size()), 0);
                }
            }
            if (this->hangup == Hangup::RESET) {
                linger l{};
                l.l_onoff = 1;
                l.l_linger = 0;
                ::setsockopt(
                    conn,
                    SOL_SOCKET,
                    SO_LINGER,
                    reinterpret_cast<const char *>(&l),
                    sizeof(l)
                );
            }
            httplib::detail::close_socket(conn);
        }
    }
};

HangupServer::HangupServer(const Hangup hangup, std::vector<RawResponse> responses):
    impl(std::make_unique<Impl>()) {
    this->impl->hangup = hangup;
    this->impl->responses = std::move(responses);
}

HangupServer::~HangupServer() {
    this->stop();
}

x::errors::Error HangupServer::start() {
    if (this->impl->running) return x::errors::NIL;
    this->impl->listener = ::socket(AF_INET, SOCK_STREAM, 0);
    if (this->impl->listener == INVALID_SOCKET)
        return x::errors::Error("failed to open the hangup server socket");
    auto addr = loopback(0);
    socklen_t len = sizeof(addr);
    if (::bind(this->impl->listener, reinterpret_cast<sockaddr *>(&addr), len) != 0 ||
        ::listen(this->impl->listener, 8) != 0 ||
        ::getsockname(
            this->impl->listener,
            reinterpret_cast<sockaddr *>(&addr),
            &len
        ) != 0) {
        httplib::detail::close_socket(this->impl->listener);
        this->impl->listener = INVALID_SOCKET;
        return x::errors::Error("failed to bind the hangup server");
    }
    this->impl->port = ntohs(addr.sin_port);
    this->impl->running = true;
    this->impl->thread = std::thread([this] { this->impl->serve(); });
    return x::errors::NIL;
}

void HangupServer::stop() {
    if (!this->impl->running.exchange(false)) return;
    // A connection wakes the blocked accept, which then sees that the server stopped.
    const auto wake = ::socket(AF_INET, SOCK_STREAM, 0);
    if (wake != INVALID_SOCKET) {
        const auto addr = loopback(this->impl->port);
        const auto rc = ::connect(
            wake,
            reinterpret_cast<const sockaddr *>(&addr),
            sizeof(addr)
        );
        httplib::detail::close_socket(wake);
        // stop runs in the destructor, so it fails loudly without a throw.
        if (rc != 0) {
            std::fputs("failed to wake the hangup server\n", stderr);
            std::abort();
        }
    }
    this->impl->thread.join();
    httplib::detail::close_socket(this->impl->listener);
    this->impl->listener = INVALID_SOCKET;
}

std::string HangupServer::base_url() const {
    return "http://127.0.0.1:" + std::to_string(this->impl->port);
}

std::size_t HangupServer::requests() const {
    return this->impl->requests;
}
}
