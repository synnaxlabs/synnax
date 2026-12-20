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
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <optional>
#include <span>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/curl/curl.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"
#include "driver/websocket/client.h"

namespace driver::websocket {
namespace {
using Clock = std::chrono::steady_clock;

/// @brief waits on waiter until socket is ready for events or deadline passes, and
/// returns at once when deadline has passed.
/// @returns UNREACHABLE_ERROR, whose message is context followed by what went wrong,
/// when the wait fails.
x::errors::Error wait(
    CURLM *waiter,
    const curl_socket_t socket,
    const short events,
    const Clock::time_point deadline,
    const std::string &context
) {
    const auto left = std::chrono::ceil<std::chrono::milliseconds>(
        deadline - Clock::now()
    );
    curl_waitfd fd{.fd = socket, .events = events, .revents = 0};
    const auto timeout = static_cast<int>(std::max<std::int64_t>(left.count(), 0));
    const auto code = curl_multi_poll(waiter, &fd, 1, timeout, nullptr);
    if (code == CURLM_OK) return x::errors::NIL;
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        context + ": " + curl_multi_strerror(code)
    );
}

/// @brief aborts a transfer once the deadline at clientp passes.
int abort_after(
    void *clientp,
    curl_off_t /*dltotal*/,
    curl_off_t /*dlnow*/,
    curl_off_t /*ultotal*/,
    curl_off_t /*ulnow*/
) {
    const auto *deadline = static_cast<const Clock::time_point *>(clientp);
    return Clock::now() >= *deadline ? 1 : 0;
}

/// @returns true when frame flags mark a data frame, as opposed to a control frame.
bool is_data(const int flags) {
    return (flags & (CURLWS_TEXT | CURLWS_BINARY)) != 0;
}
}

x::json::json Config::to_json() const {
    return {
        {"url", this->url},
        {"headers", this->headers},
        {"tls",
         {
             {"verification_disabled", this->tls.verification_disabled},
             {"certificate_authority", this->tls.certificate_authority},
             {"certificate", this->tls.certificate},
             {"private_key", this->tls.private_key},
         }},
        {"max_message_size", this->max_message_size},
        {"connect_timeout", this->connect_timeout.nanoseconds()},
        {"ping_interval", this->ping_interval.nanoseconds()},
        {"pong_timeout", this->pong_timeout.nanoseconds()},
    };
}

Client::Client(Config cfg): cfg(std::move(cfg)) {}

Client::~Client() {
    {
        std::lock_guard lock(this->mu);
        this->stopping = true;
    }
    this->cv.notify_all();
    if (this->recv_waiter != nullptr) curl_multi_wakeup(this->recv_waiter);
    if (this->io.joinable()) this->io.join();
    if (this->handle != nullptr && this->socket != CURL_SOCKET_BAD && !this->failure) {
        // A close frame tells the server that the Driver left on purpose. It is too
        // small to fill the socket, so it never waits.
        std::size_t sent = 0;
        curl_ws_send(this->handle, "", 0, &sent, 0, CURLWS_CLOSE);
    }
    if (this->handle != nullptr) curl_easy_cleanup(this->handle);
    if (this->headers != nullptr) curl_slist_free_all(this->headers);
    if (this->recv_waiter != nullptr) curl_multi_cleanup(this->recv_waiter);
    if (this->send_waiter != nullptr) curl_multi_cleanup(this->send_waiter);
}

x::errors::Error Client::translate(const CURLcode code, const std::string &context) {
    std::string message = context + ": ";
    message += this->detail[0] != '\0' ? this->detail.data() : curl_easy_strerror(code);
    this->detail[0] = '\0';
    switch (code) {
        case CURLE_URL_MALFORMAT:
        case CURLE_UNSUPPORTED_PROTOCOL:
        case CURLE_NOT_BUILT_IN:
        case CURLE_BAD_FUNCTION_ARGUMENT:
        case CURLE_SSL_CERTPROBLEM:
        case CURLE_SSL_CACERT_BADFILE:
        case CURLE_SSL_CIPHER:
            return x::errors::Error(transport::CONFIG_ERROR, message);
        case CURLE_OUT_OF_MEMORY:
        case CURLE_FAILED_INIT:
            return x::errors::Error(transport::CRITICAL_ERROR, message);
        case CURLE_HTTP_RETURNED_ERROR: {
            long status = 0;
            curl_easy_getinfo(this->handle, CURLINFO_RESPONSE_CODE, &status);
            // Another try soon cannot fix a 4xx, such as for a wrong password. A server
            // that starts up can answer with a 5xx.
            const bool rejected = status >= 400 && status < 500;
            return x::errors::Error(
                rejected ? transport::REJECTED_ERROR : transport::UNREACHABLE_ERROR,
                message
            );
        }
        default:
            // The rest are failures of the network, the server, or the TLS handshake,
            // which a reopen can get past.
            return x::errors::Error(transport::UNREACHABLE_ERROR, message);
    }
}

std::pair<std::unique_ptr<Client>, x::errors::Error>
Client::connect(const Config &cfg) {
    curl::init();
    auto client = std::unique_ptr<Client>(new Client(cfg));
    const auto context = "failed to connect to " + cfg.address;
    auto *h = curl_easy_init();
    client->recv_waiter = curl_multi_init();
    client->send_waiter = curl_multi_init();
    if (h == nullptr || client->recv_waiter == nullptr ||
        client->send_waiter == nullptr) {
        if (h != nullptr) curl_easy_cleanup(h);
        return {
            nullptr,
            x::errors::Error(
                transport::CRITICAL_ERROR,
                context + ": curl failed to start"
            )
        };
    }
    client->handle = h;
    const auto deadline = Clock::now() + cfg.connect_timeout.chrono();
    curl_easy_setopt(h, CURLOPT_URL, cfg.url.c_str());
    curl_easy_setopt(h, CURLOPT_CONNECT_ONLY, 2L);
    curl_easy_setopt(h, CURLOPT_NOSIGNAL, 1L);
    curl_easy_setopt(
        h,
        CURLOPT_CONNECTTIMEOUT_MS,
        static_cast<long>(cfg.connect_timeout.milliseconds())
    );
    // curl ignores CURLOPT_TIMEOUT_MS in connect-only mode once the connection is
    // up, so the wait for the upgrade response would have no bound. The progress
    // callback runs at least once a second during the perform, and aborts it past
    // the deadline.
    curl_easy_setopt(h, CURLOPT_NOPROGRESS, 0L);
    curl_easy_setopt(h, CURLOPT_XFERINFOFUNCTION, abort_after);
    curl_easy_setopt(h, CURLOPT_XFERINFODATA, &deadline);
    curl_easy_setopt(h, CURLOPT_WS_OPTIONS, static_cast<long>(CURLWS_NOAUTOPONG));
    curl_easy_setopt(h, CURLOPT_ERRORBUFFER, client->detail.data());
    for (const auto &header: cfg.headers)
        client->headers = curl_slist_append(client->headers, header.c_str());
    if (client->headers != nullptr)
        curl_easy_setopt(h, CURLOPT_HTTPHEADER, client->headers);
    curl::set_tls(h, cfg.tls);
    const auto code = curl_easy_perform(h);
    // The deadline goes out of scope, so no later call may reach the callback.
    curl_easy_setopt(h, CURLOPT_NOPROGRESS, 1L);
    curl_easy_setopt(h, CURLOPT_XFERINFODATA, nullptr);
    if (code == CURLE_ABORTED_BY_CALLBACK)
        return {
            nullptr,
            x::errors::Error(
                transport::UNREACHABLE_ERROR,
                context + ": the server did not finish the upgrade within " +
                    cfg.connect_timeout.to_string()
            )
        };
    if (code != CURLE_OK) return {nullptr, client->translate(code, context)};
    curl_easy_getinfo(h, CURLINFO_ACTIVESOCKET, &client->socket);
    if (client->socket == CURL_SOCKET_BAD)
        return {
            nullptr,
            x::errors::Error(
                transport::UNREACHABLE_ERROR,
                context + ": the connection closed during the upgrade"
            )
        };
    client->io = std::thread([c = client.get()] { c->receive(); });
    return {std::move(client), x::errors::NIL};
}

x::errors::Error Client::fail(const x::errors::Error &err) {
    x::errors::Error first;
    {
        std::lock_guard lock(this->mu);
        if (!this->failure) this->failure = err;
        first = this->failure;
    }
    this->cv.notify_all();
    curl_multi_wakeup(this->recv_waiter);
    return first;
}

x::errors::Error Client::failed() {
    std::lock_guard lock(this->mu);
    return this->failure;
}

x::errors::Error Client::send(
    const std::span<const std::uint8_t> data,
    const unsigned int flags,
    const Clock::time_point deadline
) {
    std::size_t done = 0;
    while (true) {
        std::size_t sent = 0;
        const auto code = curl_ws_send(
            this->handle,
            data.data() + done,
            data.size() - done,
            &sent,
            0,
            flags
        );
        done += sent;
        if (code == CURLE_OK) {
            if (done >= data.size()) return x::errors::NIL;
            continue;
        }
        const auto context = "failed to write to " + this->cfg.address;
        if (code != CURLE_AGAIN) return this->fail(this->translate(code, context));
        if (Clock::now() >= deadline)
            return this->fail(
                x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    "timed out writing to " + this->cfg.address
                )
            );
        if (auto err = wait(
                this->send_waiter,
                this->socket,
                CURL_WAIT_POLLOUT,
                deadline,
                context
            ))
            return this->fail(err);
    }
}

void Client::push(Message msg) {
    {
        std::lock_guard lock(this->mu);
        while (!this->queue.empty() &&
               this->queued + msg.data.size() > this->cfg.max_message_size) {
            this->queued -= this->queue.front().data.size();
            this->queue.pop_front();
            this->dropped++;
        }
        this->queued += msg.data.size();
        this->queue.push_back(std::move(msg));
    }
    this->cv.notify_one();
}

void Client::receive() {
    std::vector<std::uint8_t> buf(transport::BUFFER_SIZE);
    std::vector<std::uint8_t> partial;
    std::vector<std::uint8_t> ping;
    bool skipping = false;
    const auto interval = this->cfg.ping_interval.chrono();
    auto next_ping = Clock::now() + interval;
    std::optional<Clock::time_point> pong_due;
    while (true) {
        {
            std::lock_guard lock(this->mu);
            if (this->stopping || this->failure) return;
        }
        const auto now = Clock::now();
        if (pong_due.has_value() && now >= *pong_due) {
            this->fail(
                x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    this->cfg.address + " did not answer a ping within " +
                        this->cfg.pong_timeout.to_string()
                )
            );
            return;
        }
        if (now >= next_ping) {
            std::lock_guard lock(this->curl_mu);
            const auto deadline = now + transport::WRITE_TIMEOUT.chrono();
            if (this->send({}, CURLWS_PING, deadline)) return;
            if (!pong_due.has_value()) pong_due = now + this->cfg.pong_timeout.chrono();
            next_ping = now + interval;
        }
        std::size_t n = 0;
        int flags = 0;
        curl_off_t left = 0;
        CURLcode code = CURLE_OK;
        x::errors::Error err;
        {
            std::lock_guard lock(this->curl_mu);
            const curl_ws_frame *meta = nullptr;
            code = curl_ws_recv(this->handle, buf.data(), buf.size(), &n, &meta);
            if (code == CURLE_OK) {
                flags = meta->flags;
                left = meta->bytesleft;
            } else if (code == CURLE_GOT_NOTHING)
                err = x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    this->cfg.address + " closed the connection"
                );
            else if (code != CURLE_AGAIN)
                err = this->translate(code, "failed to read from " + this->cfg.address);
        }
        if (err) {
            this->fail(err);
            return;
        }
        if (code == CURLE_AGAIN) {
            auto until = next_ping;
            if (pong_due.has_value()) until = std::min(until, *pong_due);
            if (const auto wait_err = wait(
                    this->recv_waiter,
                    this->socket,
                    CURL_WAIT_POLLIN,
                    until,
                    "failed to read from " + this->cfg.address
                )) {
                this->fail(wait_err);
                return;
            }
            continue;
        }
        const auto bytes = std::span<const std::uint8_t>(buf.data(), n);
        if ((flags & CURLWS_CLOSE) != 0) {
            this->fail(
                x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    this->cfg.address + " closed the connection"
                )
            );
            return;
        }
        if ((flags & CURLWS_PING) != 0) {
            ping.insert(ping.end(), bytes.begin(), bytes.end());
            if (left != 0) continue;
            std::lock_guard lock(this->curl_mu);
            const auto deadline = Clock::now() + transport::WRITE_TIMEOUT.chrono();
            if (this->send(ping, CURLWS_PONG, deadline)) return;
            ping.clear();
            continue;
        }
        if ((flags & CURLWS_PONG) != 0) {
            if (left == 0) pong_due.reset();
            continue;
        }
        if (!is_data(flags)) continue;
        if (!skipping && partial.size() + n > this->cfg.max_message_size) {
            skipping = true;
            partial.clear();
        }
        if (!skipping) partial.insert(partial.end(), bytes.begin(), bytes.end());
        if (left != 0 || (flags & CURLWS_CONT) != 0) continue;
        if (skipping) {
            skipping = false;
            std::lock_guard lock(this->mu);
            this->dropped++;
            continue;
        }
        if (partial.empty()) continue;
        this->push({.data = std::move(partial), .time = x::telem::Timestamp::now()});
        partial = {};
    }
}

std::pair<transport::Chunk, x::errors::Error>
Client::read(const x::telem::TimeSpan timeout) {
    std::unique_lock lock(this->mu);
    this->cv.wait_for(lock, timeout.chrono(), [this] {
        return !this->queue.empty() || this->failure || this->stopping;
    });
    transport::Chunk chunk{.dropped = std::exchange(this->dropped, 0)};
    if (this->queue.empty()) return {chunk, this->failure};
    auto msg = std::move(this->queue.front());
    this->queue.pop_front();
    this->queued -= msg.data.size();
    this->current = std::move(msg.data);
    chunk.data = this->current;
    chunk.time = msg.time;
    return {chunk, x::errors::NIL};
}

x::errors::Error Client::write(
    const std::span<const std::uint8_t> data,
    const transport::FrameKind kind,
    const x::telem::TimeSpan timeout
) {
    if (auto err = this->failed()) return err;
    const auto deadline = Clock::now() + timeout.chrono();
    const unsigned int flags = kind == transport::FrameKind::BINARY ? CURLWS_BINARY
                                                                    : CURLWS_TEXT;
    std::lock_guard lock(this->curl_mu);
    return this->send(data, flags, deadline);
}
}
