// Copyright 2027 Synnax Labs, Inc.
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
#include <charconv>
#include <condition_variable>
#include <csignal>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <stdexcept>
#include <string>
#include <string_view>
#include <system_error>
#include <thread>
#include <utility>
#include <vector>

#include "openssl/evp.h"
#include "openssl/ssl.h"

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
namespace {
struct DigestHash {
    /// @brief the name in a challenge.
    std::string_view name;
    const EVP_MD *(*md)();
    /// @brief true when the login also hashes the nonces into the secret.
    bool session;
};

DigestHash digest_hash(const DigestAlgorithm algorithm) {
    switch (algorithm) {
        case DigestAlgorithm::MD5:
            return {.name = "MD5", .md = EVP_md5, .session = false};
        case DigestAlgorithm::MD5_SESS:
            return {.name = "MD5-sess", .md = EVP_md5, .session = true};
        case DigestAlgorithm::SHA256:
            return {.name = "SHA-256", .md = EVP_sha256, .session = false};
        case DigestAlgorithm::SHA256_SESS:
            return {.name = "SHA-256-sess", .md = EVP_sha256, .session = true};
        case DigestAlgorithm::SHA512_256:
            return {.name = "SHA-512-256", .md = EVP_sha512_256, .session = false};
        case DigestAlgorithm::SHA512_256_SESS:
            return {.name = "SHA-512-256-sess", .md = EVP_sha512_256, .session = true};
    }
    std::unreachable();
}

/// @returns the parameters of the Digest login in header, with the quotes removed, or
/// none when header holds another login.
std::map<std::string, std::string> parse_digest(const std::string_view header) {
    constexpr std::string_view SCHEME = "Digest ";
    std::map<std::string, std::string> params;
    if (!header.starts_with(SCHEME)) return params;
    std::string name;
    std::string value;
    bool in_value = false;
    bool quoted = false;
    const auto add = [&] {
        params[std::exchange(name, "")] = std::exchange(value, "");
        in_value = false;
    };
    for (std::size_t i = SCHEME.size(); i < header.size(); i++) {
        const char c = header[i];
        if (quoted && c == '\\' && i + 1 < header.size())
            value += header[++i];
        else if (in_value && c == '"')
            quoted = !quoted;
        else if (!quoted && c == ',')
            add();
        else if (!in_value && c == '=')
            in_value = true;
        else if (in_value)
            value += c;
        else if (c != ' ')
            name += c;
    }
    add();
    return params;
}

/// @returns the request count of a login, or none when nc is not 8 hex digits.
std::optional<std::uint32_t> parse_count(const std::string &nc) {
    std::uint32_t count = 0;
    const auto *end = nc.data() + nc.size();
    const auto [parsed, err] = std::from_chars(nc.data(), end, count, 16);
    if (nc.size() != 8 || err != std::errc() || parsed != end) return std::nullopt;
    return count;
}

/// @brief checks the Digest login of each request, as a device does.
class DigestGuard {
    DigestLogin login;
    std::mutex mu;
    /// @brief the last request count of each nonce that the guard gave.
    std::map<std::string, std::uint32_t> nonces;
    /// @brief the number of nonces that the guard gave, also before a restart, so that
    /// no two are the same.
    std::size_t issued = 0;

    /// @returns true when params prove the password for the method and target of req.
    [[nodiscard]] bool proves(
        const httplib::Request &req,
        std::map<std::string, std::string> &params
    ) const {
        if (params["username"] != this->login.username ||
            params["realm"] != this->login.realm || params["uri"] != req.target ||
            params["qop"] != "auth" || params["cnonce"].empty())
            return false;
        // An absent algorithm means MD5.
        const auto name = params["algorithm"].empty() ? "MD5" : params["algorithm"];
        return std::ranges::any_of(
            this->login.algorithms,
            [&](const DigestAlgorithm algorithm) {
                const auto kind = digest_hash(algorithm);
                if (name != kind.name) return false;
                const auto hash = [&](const std::string &text) {
                    return httplib::detail::message_digest(text, kind.md());
                };
                auto secret = hash(
                    this->login.username + ":" + this->login.realm + ":" +
                    this->login.password
                );
                if (kind.session)
                    secret = hash(
                        secret + ":" + params["nonce"] + ":" + params["cnonce"]
                    );
                return params["response"] ==
                       hash(
                           secret + ":" + params["nonce"] + ":" + params["nc"] + ":" +
                           params["cnonce"] +
                           ":auth:" + hash(req.method + ":" + req.target)
                       );
            }
        );
    }

public:
    explicit DigestGuard(DigestLogin login): login(std::move(login)) {}

    /// @brief forgets each nonce, as a device that restarts does.
    void restart() {
        std::lock_guard lock(this->mu);
        this->nonces.clear();
    }

    /// @brief checks the login of req, and sets res to a 401 when it is not good.
    /// @returns true when the login is good.
    bool accept(const httplib::Request &req, httplib::Response &res) {
        std::lock_guard lock(this->mu);
        auto params = parse_digest(req.get_header_value("Authorization"));
        const auto count = parse_count(params["nc"]);
        const bool proven = count.has_value() && this->proves(req, params);
        if (proven) {
            const auto nonce = this->nonces.find(params["nonce"]);
            const bool fresh = nonce != this->nonces.end() && *count > nonce->second &&
                               (this->login.nonce_uses == 0 ||
                                *count <= this->login.nonce_uses);
            if (fresh) {
                nonce->second = *count;
                return true;
            }
        }
        const auto nonce = "nonce-" + std::to_string(this->issued++);
        this->nonces[nonce] = 0;
        for (const auto algorithm: this->login.algorithms)
            res.headers.emplace(
                "WWW-Authenticate",
                R"(Digest realm=")" + this->login.realm +
                    R"(", qop="auth", algorithm=)" +
                    std::string(digest_hash(algorithm).name) + R"(, nonce=")" + nonce +
                    '"' + (proven ? ", stale=true" : "")
            );
        res.status = 401;
        return false;
    }
};
}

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
    std::unique_ptr<DigestGuard> digest;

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

    void log_request(const httplib::Request &req, const bool accepted) {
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
            .target = req.target,
            .body = req.body,
            .headers = std::move(headers),
            .query_params = std::move(params),
            .remote_port = req.remote_port,
            .accepted = accepted,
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
        if (this->digest != nullptr) this->digest->restart();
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
            const bool accepted = this->digest == nullptr || route.open ||
                                  this->digest->accept(req, res);
            log_request(req, accepted);
            if (!accepted) return;
            for (const auto &[name, value]: route.headers)
                res.set_header(name, value);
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
    if (config.digest.has_value())
        this->impl->digest = std::make_unique<DigestGuard>(*config.digest);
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

/// @brief an accepted connection, over TLS when ssl is set.
struct Connection {
    socket_t socket;
    std::unique_ptr<SSL, decltype(&SSL_free)> ssl{nullptr, &SSL_free};

    /// @returns the number of bytes read into buf, or 0 or less at the end.
    [[nodiscard]] int read(std::array<char, 4096> &buf) const {
        const auto size = static_cast<int>(buf.size());
        if (this->ssl) return SSL_read(this->ssl.get(), buf.data(), size);
        return static_cast<int>(::recv(this->socket, buf.data(), size, 0));
    }

    void write(const std::string &data) const {
        const auto size = static_cast<int>(data.size());
        if (this->ssl)
            SSL_write(this->ssl.get(), data.data(), size);
        else
            ::send(this->socket, data.data(), size, 0);
    }
};

/// @brief reads one request from conn. @returns true if it read the whole request.
bool read_request(const Connection &conn) {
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
        const auto n = conn.read(buf);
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
    HangupConfig config;
    std::unique_ptr<SSL_CTX, decltype(&SSL_CTX_free)> tls{nullptr, &SSL_CTX_free};
    socket_t listener = INVALID_SOCKET;
    int port = 0;
    std::atomic<bool> running = false;
    std::atomic<std::size_t> requests = 0;
    std::thread thread;

    /// @brief reads requests from conn and answers them until the answers run out.
    void answer(Connection &conn) {
        if (this->config.tunnel) {
            if (!read_request(conn)) return;
            conn.write("HTTP/1.1 200 Connection established\r\n\r\n");
        }
        if (this->tls) {
            conn.ssl.reset(SSL_new(this->tls.get()));
            SSL_set_fd(conn.ssl.get(), static_cast<int>(conn.socket));
            if (SSL_accept(conn.ssl.get()) != 1) return;
        }
        while (read_request(conn)) {
            const auto i = this->requests++;
            if (i >= this->config.answers.size()) {
                if (const auto &cut = this->config.cut_answer; !cut.empty())
                    conn.write(cut);
                return;
            }
            const auto &[bytes, delay, hangs_up] = this->config.answers[i];
            std::this_thread::sleep_for(delay.chrono());
            if (bytes.empty()) return;
            conn.write(bytes);
            if (hangs_up) return;
            if (this->config.single_use) {
                read_request(conn);
                return;
            }
        }
    }

    void serve() {
        while (this->running) {
            const auto conn = ::accept(this->listener, nullptr, nullptr);
            if (conn == INVALID_SOCKET) continue;
            if (!this->running) {
                httplib::detail::close_socket(conn);
                break;
            }
            {
                Connection c{.socket = conn};
                this->answer(c);
                if (c.ssl && this->config.tls_close) SSL_shutdown(c.ssl.get());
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

HangupServer::HangupServer(const Hangup hangup, HangupConfig config):
    impl(std::make_unique<Impl>()) {
    this->impl->hangup = hangup;
    this->impl->config = std::move(config);
}

HangupServer::~HangupServer() {
    this->stop();
}

x::errors::Error HangupServer::start() {
    if (this->impl->running) return x::errors::NIL;
#ifndef _WIN32
    // OpenSSL raises SIGPIPE when a client closes during the TLS handshake, which would
    // end the test.
    std::signal(SIGPIPE, SIG_IGN);
#endif
    if (const auto &cfg = this->impl->config; !cfg.cert_path.empty()) {
        this->impl->tls.reset(SSL_CTX_new(TLS_server_method()));
        auto *ctx = this->impl->tls.get();
        if (SSL_CTX_use_certificate_chain_file(ctx, cfg.cert_path.c_str()) != 1 ||
            SSL_CTX_use_PrivateKey_file(ctx, cfg.key_path.c_str(), SSL_FILETYPE_PEM) !=
                1)
            return x::errors::Error("failed to load the hangup server certificate");
    }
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
    const std::string scheme = this->impl->tls ? "https" : "http";
    return scheme + "://127.0.0.1:" + std::to_string(this->impl->port);
}

std::size_t HangupServer::requests() const {
    return this->impl->requests;
}
}
