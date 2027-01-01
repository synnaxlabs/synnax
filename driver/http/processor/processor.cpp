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
#include <string>
#include <string_view>
#include <utility>

#include "absl/log/log.h"
#include "absl/strings/ascii.h"
#include "absl/strings/match.h"

#include "driver/curl/curl.h"
#include "driver/http/errors/errors.h"
#include "driver/http/processor/processor.h"

namespace driver::http {
namespace {
/// @brief maximum time the event loop blocks when no transfers are active. Only affects
/// shutdown latency — new submissions interrupt the wait immediately via
/// curl_multi_wakeup.
const auto IDLE_POLL_TIMEOUT = static_cast<int>(x::telem::SECOND.milliseconds());

/// @brief the most connections the pool keeps. Without a limit, curl closes a
/// connection idle for more than one second once the pool holds more than twice the
/// transfers in progress, so a device polled at 1 Hz or slower connects again each
/// poll. curl still closes a connection idle for more than CURLOPT_MAXAGE_CONN.
constexpr long MAX_CONNECTIONS = 256;

const auto SKIPPED = x::errors::Error(
    http::errors::SKIPPED_ERROR,
    "not sent, an earlier request to the device was unreachable"
);
size_t write_callback(char *ptr, size_t size, size_t nmemb, void *userdata) {
    auto *response = static_cast<std::string *>(userdata);
    response->append(ptr, size * nmemb);
    return size * nmemb;
}

/// @brief returns the scheme, host, and port of url, or an empty string if curl cannot
/// parse it.
std::string origin(const std::string &url) {
    CURLU *u = curl_url();
    std::string result;
    if (curl_url_set(u, CURLUPART_URL, url.c_str(), 0) == CURLUE_OK) {
        const auto get = [u](const CURLUPart part) {
            char *value = nullptr;
            curl_url_get(u, part, &value, CURLU_DEFAULT_PORT);
            std::string part_value = value == nullptr ? "" : value;
            curl_free(value);
            return part_value;
        };
        result = get(CURLUPART_SCHEME) + "://" + get(CURLUPART_HOST) + ":" +
                 get(CURLUPART_PORT);
        absl::AsciiStrToLower(&result);
    }
    curl_url_cleanup(u);
    return result;
}

/// @brief returns the path of url, or "/" if curl cannot parse it. The query is left
/// out, since it can hold credentials.
std::string path(const std::string &url) {
    CURLU *u = curl_url();
    std::string result = "/";
    if (curl_url_set(u, CURLUPART_URL, url.c_str(), 0) == CURLUE_OK) {
        char *value = nullptr;
        if (curl_url_get(u, CURLUPART_PATH, &value, 0) == CURLUE_OK && value != nullptr)
            result = value;
        curl_free(value);
    }
    curl_url_cleanup(u);
    return result;
}

/// @returns the URL that the transfer of handle goes to next, after any redirect.
std::string effective_url(CURL *handle) {
    char *url = nullptr;
    curl_easy_getinfo(handle, CURLINFO_EFFECTIVE_URL, &url);
    return url == nullptr ? "" : url;
}

/// @param tls whether the transfer used TLS.
x::errors::Error parse_curl_error(const CURLcode code, const bool tls) {
    if (code == CURLE_OK) return x::errors::NIL;
    const auto code_str = std::to_string(static_cast<int>(code));
    switch (code) {
        case CURLE_FILESIZE_EXCEEDED:
            return x::errors::Error(
                http::errors::TOO_LARGE_ERROR,
                "response body is larger than the max_response_size of the device"
            );
        case CURLE_COULDNT_CONNECT:
        case CURLE_COULDNT_RESOLVE_HOST:
        case CURLE_COULDNT_RESOLVE_PROXY:
        case CURLE_OPERATION_TIMEDOUT:
            return x::errors::Error(
                http::errors::UNREACHABLE_ERROR.sub(code_str),
                curl_easy_strerror(code)
            );
        // The device was reached, so these are not unreachable: a later request to the
        // device must still go out. Over TLS, a refused client certificate also fails
        // the send or the receive, and curl gives no reliable way to tell it from a
        // reset, so TLS keeps these critical.
        case CURLE_SEND_ERROR:
        case CURLE_RECV_ERROR:
            if (tls)
                return x::errors::Error(
                    http::errors::CRITICAL_ERROR.sub(code_str),
                    curl_easy_strerror(code)
                );
            [[fallthrough]];
        case CURLE_GOT_NOTHING:
        case CURLE_PARTIAL_FILE:
            return x::errors::Error(
                http::errors::TEMPORARY_ERROR.sub(code_str),
                curl_easy_strerror(code)
            );
        default:
            return x::errors::Error(
                http::errors::CRITICAL_ERROR.sub(code_str),
                curl_easy_strerror(code)
            );
    }
}

/// @returns the excerpt of the algorithm of a Digest challenge, or MD5 when it names
/// none.
std::string digest_algorithm(const std::string &challenge) {
    constexpr std::string_view KEY = "algorithm=";
    const auto pos = absl::AsciiStrToLower(challenge).find(KEY);
    if (pos == std::string::npos) return "MD5";
    const auto value = challenge.substr(pos + KEY.size());
    if (value.starts_with('"')) return excerpt(value.substr(1, value.find('"', 1) - 1));
    return excerpt(value.substr(0, value.find_first_of(", ")));
}

/// @returns nil when curl can answer the 401 that the transfer of handle got with a
/// Digest login, or an error that says why it cannot.
x::errors::Error check_challenge(CURL *handle) {
    constexpr std::array ALGORITHMS{
        "MD5",
        "MD5-sess",
        "SHA-256",
        "SHA-256-sess",
        "SHA-512-256",
        "SHA-512-256-sess",
    };
    const auto refuse = [](const std::string &reason) {
        return x::errors::Error(http::errors::from_status(401), reason);
    };
    long schemes = 0;
    curl_easy_getinfo(handle, CURLINFO_HTTPAUTH_AVAIL, &schemes);
    const bool usable = (static_cast<unsigned long>(schemes) & CURLAUTH_DIGEST) != 0;
    curl_header *header = nullptr;
    for (std::size_t i = 0;
         curl_easy_header(handle, "WWW-Authenticate", i, CURLH_HEADER, -1, &header) ==
         CURLHE_OK;
         i++) {
        const std::string challenge = header->value;
        if (!absl::StrContainsIgnoreCase(challenge, "digest ")) continue;
        const auto algorithm = digest_algorithm(challenge);
        // curl skips a challenge whose hash OpenSSL does not give.
        if (!usable)
            return refuse(
                "the device asked for a Digest login with " + algorithm +
                ", which FIPS mode refuses"
            );
        const bool known = std::ranges::any_of(ALGORITHMS, [&](const auto *a) {
            return absl::EqualsIgnoreCase(a, algorithm);
        });
        if (!known)
            return refuse(
                "the device asked for a Digest login with " + algorithm +
                ", which the Driver does not support"
            );
        if (!absl::StrContainsIgnoreCase(challenge, "nonce="))
            return refuse("the device asked for a Digest login with no nonce");
        return x::errors::NIL;
    }
    return refuse(
        "the device refused the request with HTTP 401 and did not ask for a Digest "
        "login"
    );
}

}

bool Processor::keeps_origin(ActiveTransfer &t) {
    const auto target = origin(effective_url(t.handle));
    if (target == t.origin) return true;
    t.refused_origin = target.empty() ? "an unparsable URL" : target;
    return false;
}

int Processor::resolver_callback(void *, void *, void *data) {
    return keeps_origin(*static_cast<ActiveTransfer *>(data)) ? 0 : 1;
}

int Processor::sockopt_callback(void *data, curl_socket_t, curlsocktype) {
    auto *t = static_cast<ActiveTransfer *>(data);
    return keeps_origin(*t) ? CURL_SOCKOPT_OK : CURL_SOCKOPT_ERROR;
}

bool Processor::repeats_request(ActiveTransfer &t) {
    long request_size = 0;
    // Counts each request that follows a response, but not one that curl repeats.
    long follows = 0;
    curl_easy_getinfo(t.handle, CURLINFO_REQUEST_SIZE, &request_size);
    curl_easy_getinfo(t.handle, CURLINFO_REDIRECT_COUNT, &follows);
    const bool sent = request_size > std::exchange(t.request_size, request_size);
    const bool answered = follows > std::exchange(t.follows, follows);
    return sent && !answered;
}

int Processor::prereq_callback(void *data, char *, char *, int, int) {
    auto *t = static_cast<ActiveTransfer *>(data);
    t->sent_after = t->stopwatch.elapsed();
    if (!keeps_origin(*t)) return CURL_PREREQFUNC_ABORT;
    if (t->idempotent) return CURL_PREREQFUNC_OK;
    const bool repeats = repeats_request(*t);
    // Holds the status of the previous response, or 0 before the first request.
    long status_code = 0;
    curl_easy_getinfo(t->handle, CURLINFO_RESPONSE_CODE, &status_code);
    // curl sends a GET after a 302 or 303, and keeps it for every later hop.
    if (status_code == 302 || status_code == 303) t->sends_get = true;
    if (t->sends_get) return CURL_PREREQFUNC_OK;
    if (repeats) {
        t->refused_repeat = true;
        return CURL_PREREQFUNC_ABORT;
    }
    if (status_code != 301) return CURL_PREREQFUNC_OK;
    t->moved_to = path(effective_url(t->handle));
    return CURL_PREREQFUNC_ABORT;
}

std::size_t Processor::header_callback(
    char *line,
    const std::size_t size,
    const std::size_t nitems,
    void *data
) {
    const auto bytes = size * nitems;
    // Each response starts with a status line, a redirect or a 1xx included. curl
    // accepts its prefix in any letter case.
    if (absl::StartsWithIgnoreCase(std::string_view(line, bytes), "HTTP/")) {
        auto *t = static_cast<ActiveTransfer *>(data);
        t->answered_after = t->stopwatch.elapsed();
        curl_easy_getinfo(t->handle, CURLINFO_REDIRECT_COUNT, &t->answered_follows);
    }
    return bytes;
}

std::pair<Response, x::errors::Error>
Processor::build_result(CURL *handle, CURLcode result_code, ActiveTransfer &t) {
    long status_code = 0;
    curl_easy_getinfo(handle, CURLINFO_RESPONSE_CODE, &status_code);
    long follows = 0;
    curl_easy_getinfo(handle, CURLINFO_REDIRECT_COUNT, &follows);
    // curl keeps the status of the response before a request that gets no answer. A
    // refused redirect sends no such request.
    if (follows > t.answered_follows && t.refused_origin.empty() && t.moved_to.empty())
        status_code = 0;
    double total_secs = 0;
    curl_easy_getinfo(handle, CURLINFO_TOTAL_TIME, &total_secs);
    const auto elapsed = x::telem::TimeSpan(static_cast<int64_t>(total_secs * 1e9));
    const auto end = t.start + elapsed;
    long request_size = 0;
    curl_easy_getinfo(handle, CURLINFO_REQUEST_SIZE, &request_size);
    const char *scheme = nullptr;
    curl_easy_getinfo(handle, CURLINFO_SCHEME, &scheme);
    const bool tls = scheme != nullptr && absl::EqualsIgnoreCase(scheme, "https");
    if (!has_response_body(t.method)) t.response_body.clear();

    x::errors::Error err = x::errors::NIL;
    if (!t.refused_origin.empty())
        err = x::errors::Error(
            http::errors::CRITICAL_ERROR,
            "refused redirect to " + t.refused_origin +
                ", a different scheme, host, or port than " + t.origin
        );
    else if (!t.moved_to.empty())
        err = x::errors::Error(
            http::errors::CRITICAL_ERROR,
            "the device moved the endpoint to " + t.moved_to +
                " (301 Moved Permanently). Set the endpoint path to it."
        );
    else if (t.login_error)
        err = t.login_error;
    else if (t.refused_repeat)
        err = parse_curl_error(CURLE_GOT_NOTHING, tls);
    else if (result_code != CURLE_OK)
        // A server that sent a challenge has accepted the client certificate.
        err = parse_curl_error(result_code, tls && !t.logged_in);
    // A refusal stays a refusal when its response ends early.
    if (result_code == CURLE_PARTIAL_FILE && !t.login_error)
        if (const auto refusal = http::errors::from_status(
                static_cast<int>(status_code)
            ))
            err = x::errors::Error(
                refusal,
                "returned " + std::to_string(status_code) +
                    ", and the connection closed mid-response"
            );
    return {
        Response{
            .status_code = static_cast<int>(status_code),
            .body = std::move(t.response_body),
            .time_range = {t.start, end},
            // end is by the clock of curl, which starts just after ours.
            .sample_time = std::min(
                x::telem::Timestamp::midpoint(
                    t.start + t.sent_after,
                    // A request with no answer can still hold the time of a redirect.
                    t.start + std::max(t.sent_after, t.answered_after)
                ),
                end
            ),
            .sent = request_size > 0,
        },
        err,
    };
}

CURL *Processor::create_handle(const Request &req, ActiveTransfer &t) {
    CURL *handle = curl_easy_init();
    if (handle == nullptr) return nullptr;

    curl_easy_setopt(handle, CURLOPT_URL, req.url.c_str());
    curl_easy_setopt(handle, CURLOPT_NOSIGNAL, 1L);
    // A 303 becomes a GET with no body. An idempotent request keeps its method and
    // body on any other redirect. A request that is not idempotent keeps them only on
    // a 307 or 308, which say the device did not act on it. It becomes a GET on a
    // 302, as in browsers, and prereq_callback stops it on a 301.
    t.idempotent = req.idempotent || is_idempotent(req.method);
    curl_easy_setopt(handle, CURLOPT_FOLLOWLOCATION, CURLFOLLOW_OBEYCODE);
    curl_easy_setopt(
        handle,
        CURLOPT_POSTREDIR,
        t.idempotent ? CURL_REDIR_POST_301 | CURL_REDIR_POST_302 : CURL_REDIR_GET_ALL
    );
    curl_easy_setopt(
        handle,
        CURLOPT_MAXFILESIZE_LARGE,
        static_cast<curl_off_t>(req.max_response_size)
    );

    curl_easy_setopt(
        handle,
        CURLOPT_TIMEOUT_MS,
        static_cast<long>(req.timeout.milliseconds())
    );

    // The callback data is set after the transfer is in its final location (see
    // dispatch()) to avoid a dangling pointer from std::move.
    curl_easy_setopt(handle, CURLOPT_WRITEFUNCTION, write_callback);
    curl_easy_setopt(handle, CURLOPT_HEADERFUNCTION, header_callback);
    curl_easy_setopt(handle, CURLOPT_RESOLVER_START_FUNCTION, resolver_callback);
    curl_easy_setopt(handle, CURLOPT_SOCKOPTFUNCTION, sockopt_callback);
    curl_easy_setopt(handle, CURLOPT_PREREQFUNCTION, prereq_callback);
    t.handle = handle;
    t.origin = origin(req.url);

    curl::set_tls(handle, req.tls);

    // log_in turns the login on once the device asks for it. curl forgets the challenge
    // of the first try only when the handle has a user name.
    if (req.digest.has_value()) {
        curl_easy_setopt(handle, CURLOPT_HTTPAUTH, CURLAUTH_NONE);
        // A device can close the connection just after its challenge. A command sent on
        // it then gets no response, and nobody knows if it ran. log_in opens a new one.
        if (!t.idempotent) curl_easy_setopt(handle, CURLOPT_FORBID_REUSE, 1L);
        curl_easy_setopt(handle, CURLOPT_USERNAME, req.digest->username.c_str());
        curl_easy_setopt(handle, CURLOPT_PASSWORD, req.digest->password.c_str());
    }

    t.method = req.method;
    if (req.method == Method::HEAD)
        curl_easy_setopt(handle, CURLOPT_NOBODY, 1L);
    else if (req.method == Method::POST)
        curl_easy_setopt(handle, CURLOPT_POST, 1L);
    else if (req.method != Method::GET)
        curl_easy_setopt(handle, CURLOPT_CUSTOMREQUEST, to_string(req.method));

    curl_easy_setopt(handle, CURLOPT_USERAGENT, curl::user_agent().c_str());
    for (const auto &hdr: req.headers)
        t.headers = curl_slist_append(t.headers, hdr.c_str());

    if (t.headers != nullptr) curl_easy_setopt(handle, CURLOPT_HTTPHEADER, t.headers);

    if (has_request_body(req.method)) {
        if (!req.body.empty()) {
            curl_easy_setopt(handle, CURLOPT_POSTFIELDS, req.body.c_str());
            curl_easy_setopt(
                handle,
                CURLOPT_POSTFIELDSIZE,
                static_cast<long>(req.body.size())
            );
        } else {
            curl_easy_setopt(handle, CURLOPT_POSTFIELDS, nullptr);
            curl_easy_setopt(handle, CURLOPT_POSTFIELDSIZE, 0L);
        }
    }

    return handle;
}

Processor::Processor(const x::telem::TimeSpan active_poll_timeout):
    active_poll_timeout_ms(static_cast<int>(active_poll_timeout.milliseconds())) {
    curl::init();
    // NOLINTNEXTLINE(cppcoreguidelines-prefer-member-initializer): curl inits first.
    this->multi = curl_multi_init();
    curl_multi_setopt(this->multi, CURLMOPT_MAXCONNECTS, MAX_CONNECTIONS);
    this->io_thread = std::thread([this] { run(); });
}

Processor::~Processor() {
    this->running.store(false);
    curl_multi_wakeup(this->multi);
    if (this->io_thread.joinable()) this->io_thread.join();
    for (auto &[handle, transfer]: this->active)
        this->finish(handle, transfer);
    curl_multi_cleanup(this->multi);
}

bool Processor::dispatch(PendingRequest &&p, Gate &gate) {
    ActiveTransfer t;
    t.start = x::telem::Timestamp::now();
    t.promise = std::move(p.promise);
    t.base_url = p.request->base_url;
    t.request = p.request;
    CURL *handle = create_handle(*p.request, t);
    if (handle == nullptr) {
        t.promise.set_value({
            Response{},
            x::errors::Error(
                http::errors::CRITICAL_ERROR,
                "failed to create curl handle"
            ),
        });
        return false;
    }
    auto [it, _] = this->active.emplace(handle, std::move(t));
    // Set the callback data after emplace so it points to the transfer at its final
    // address in the map.
    curl_easy_setopt(handle, CURLOPT_WRITEDATA, &it->second.response_body);
    curl_easy_setopt(handle, CURLOPT_HEADERDATA, &it->second);
    curl_easy_setopt(handle, CURLOPT_RESOLVER_START_DATA, &it->second);
    curl_easy_setopt(handle, CURLOPT_SOCKOPTDATA, &it->second);
    curl_easy_setopt(handle, CURLOPT_PREREQDATA, &it->second);
    curl_multi_add_handle(this->multi, handle);
    gate.in_flight++;
    return true;
}

bool Processor::log_in(const CURLcode code, ActiveTransfer &t) {
    if (t.logged_in || !t.request->digest.has_value()) return false;
    long status_code = 0;
    curl_easy_getinfo(t.handle, CURLINFO_RESPONSE_CODE, &status_code);
    // The headers hold the challenge, so a 401 with a cut body is enough.
    const bool cut_challenge = code == CURLE_PARTIAL_FILE && status_code == 401;
    if (code != CURLE_OK && !cut_challenge) return false;
    const bool accepted = status_code >= 200 && status_code <= 299;
    if (!t.idempotent && accepted) {
        t.login_error = x::errors::Error(
            http::errors::CRITICAL_ERROR,
            "the device ran the request without a login, so the endpoint does not use "
            "Digest. Move the endpoint to a server whose authentication is None."
        );
        return false;
    }
    if (status_code != 401) return false;
    // The device may have run the request before its 302 or 303.
    if (t.sends_get) {
        t.login_error = x::errors::Error(
            http::errors::CRITICAL_ERROR,
            "the device redirected the request before it asked for a login, so it may "
            "have run the request"
        );
        return false;
    }
    t.login_error = check_challenge(t.handle);
    if (t.login_error) return false;

    curl_multi_remove_handle(this->multi, t.handle);
    const auto now = x::telem::Timestamp::now();
    if (t.request->timeout > x::telem::TimeSpan::ZERO()) {
        const auto left = t.request->timeout - (now - t.start);
        curl_easy_setopt(
            t.handle,
            CURLOPT_TIMEOUT_MS,
            std::max(static_cast<long>(left.milliseconds()), 1L)
        );
    }
    t.start = now;
    t.stopwatch.reset();
    t.sent_after = x::telem::TimeSpan::ZERO();
    t.answered_after = x::telem::TimeSpan::ZERO();
    t.answered_follows = 0;
    t.logged_in = true;
    t.response_body.clear();
    curl_easy_setopt(t.handle, CURLOPT_HTTPAUTH, CURLAUTH_DIGEST);
    if (!t.idempotent) {
        curl_easy_setopt(t.handle, CURLOPT_FRESH_CONNECT, 1L);
        curl_easy_setopt(t.handle, CURLOPT_FORBID_REUSE, 0L);
    }
    curl_multi_add_handle(this->multi, t.handle);
    return true;
}

void Processor::finish(CURL *handle, const ActiveTransfer &t) {
    curl_multi_remove_handle(this->multi, handle);
    if (t.headers != nullptr) curl_slist_free_all(t.headers);
    curl_easy_cleanup(handle);
}

void Processor::fail_all(const x::errors::Error &err) {
    for (auto &[handle, transfer]: this->active) {
        Response resp{};
        long request_size = 0;
        curl_easy_getinfo(handle, CURLINFO_REQUEST_SIZE, &request_size);
        resp.sent = request_size > 0;
        transfer.promise.set_value({std::move(resp), err});
        this->finish(handle, transfer);
    }
    this->active.clear();
    for (auto &[_, gate]: this->gates)
        for (auto &p: gate.waiting)
            p.promise.set_value({Response{}, err});
    this->gates.clear();
    this->touched.clear();
}

void Processor::run() {
    while (this->running.load()) {
        // Dequeue pending requests under the lock.
        {
            std::lock_guard lock(this->queue_mutex);
            while (!this->pending.empty()) {
                auto &p = this->pending.front();
                auto [gate_it, opened] = this->gates.try_emplace(p.request->base_url);
                auto &gate = gate_it->second;
                if (opened) gate.cap = p.request->max_concurrent_requests;
                if (gate.in_flight >= gate.cap)
                    gate.waiting.push_back(std::move(p));
                else if (
                    !this->dispatch(std::move(p), gate) && gate.in_flight == 0 &&
                    gate.waiting.empty()
                )
                    this->gates.erase(gate_it);
                this->pending.pop_front();
            }
        }

        if (this->active.empty()) {
            curl_multi_poll(this->multi, nullptr, 0, IDLE_POLL_TIMEOUT, nullptr);
            continue;
        }

        int still_running = 0;
        const auto mc = curl_multi_perform(this->multi, &still_running);
        if (mc != CURLM_OK) {
            LOG(ERROR) << "[http.processor] curl_multi_perform error: "
                       << curl_multi_strerror(mc);
            this->fail_all(
                x::errors::Error(http::errors::CRITICAL_ERROR, curl_multi_strerror(mc))
            );
            continue;
        }

        // Check for completed transfers.
        CURLMsg *msg = nullptr;
        int msgs_left = 0;
        while ((msg = curl_multi_info_read(this->multi, &msgs_left)) != nullptr) {
            if (msg->msg != CURLMSG_DONE) continue;
            CURL *handle = msg->easy_handle;
            auto it = this->active.find(handle);
            if (it == this->active.end()) continue;
            auto &transfer = it->second;
            const auto code = msg->data.result;
            if (this->log_in(code, transfer)) continue;
            auto result = build_result(handle, code, transfer);
            const bool unreachable = result.second.matches(
                http::errors::UNREACHABLE_ERROR
            );
            transfer.promise.set_value(std::move(result));
            const auto start = transfer.start;
            auto gate_it = this->gates.find(transfer.base_url);
            this->finish(handle, transfer);
            this->active.erase(it);
            if (gate_it == this->gates.end()) continue;

            auto &gate = gate_it->second;
            gate.in_flight--;
            if (unreachable)
                gate.unreachable_start = std::max(gate.unreachable_start, start);
            else
                gate.last_reached = x::telem::Timestamp::now();
            if (!gate.touched) this->touched.push_back(gate_it);
            gate.touched = true;
        }

        // Skips wait for the whole batch so a success read after a timeout counts.
        for (const auto gate_it: this->touched) {
            auto &gate = gate_it->second;
            gate.touched = false;
            // A dead device fails its queue now, not one timeout at a time.
            if (gate.last_reached < gate.unreachable_start) {
                for (auto &p: gate.waiting)
                    p.promise.set_value({Response{}, SKIPPED});
                gate.waiting.clear();
            }
            gate.unreachable_start = x::telem::Timestamp(0);
            while (gate.in_flight < gate.cap && !gate.waiting.empty()) {
                auto next = std::move(gate.waiting.front());
                gate.waiting.pop_front();
                this->dispatch(std::move(next), gate);
            }
            if (gate.in_flight == 0 && gate.waiting.empty()) this->gates.erase(gate_it);
        }
        this->touched.clear();

        if (!this->active.empty())
            curl_multi_poll(
                this->multi,
                nullptr,
                0,
                this->active_poll_timeout_ms,
                nullptr
            );
    }

    const auto err = x::errors::Error(
        http::errors::CRITICAL_ERROR,
        "processor shutting down"
    );
    this->fail_all(err);

    std::lock_guard lock(this->queue_mutex);
    while (!this->pending.empty()) {
        this->pending.front().promise.set_value({Response{}, err});
        this->pending.pop_front();
    }
}

std::vector<std::pair<Response, x::errors::Error>>
Processor::execute(const std::vector<Request> &requests) {
    std::vector<std::future<std::pair<Response, x::errors::Error>>> futures;
    futures.reserve(requests.size());

    {
        std::lock_guard lock(this->queue_mutex);
        for (const auto &req: requests) {
            PendingRequest p;
            p.request = &req;
            futures.push_back(p.promise.get_future());
            this->pending.push_back(std::move(p));
        }
    }
    curl_multi_wakeup(this->multi);

    std::vector<std::pair<Response, x::errors::Error>> results;
    results.reserve(requests.size());
    for (auto &f: futures)
        results.push_back(f.get());
    return results;
}

std::pair<Response, x::errors::Error> Processor::execute(const Request &request) {
    std::future<std::pair<Response, x::errors::Error>> fut;
    {
        std::lock_guard lock(this->queue_mutex);
        PendingRequest p;
        p.request = &request;
        fut = p.promise.get_future();
        this->pending.push_back(std::move(p));
    }
    curl_multi_wakeup(this->multi);
    return fut.get();
}

}
