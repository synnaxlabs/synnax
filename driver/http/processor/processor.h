// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <chrono>
#include <cstddef>
#include <deque>
#include <functional>
#include <future>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include <curl/curl.h>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/stopwatch.h"
#include "x/cpp/telem/telem.h"

#include "driver/http/types/types.h"

namespace driver::http {
/// @brief longest the event loop waits between checks while transfers are in flight.
inline const auto DEFAULT_ACTIVE_POLL_TIMEOUT = 100 * x::telem::MILLISECOND;

/// @brief the clocks that time how long a server gets no requests.
struct Clock {
    /// @brief times the wait.
    std::function<std::chrono::steady_clock::time_point()>
        steady = std::chrono::steady_clock::now;
    /// @brief gives the length of a wait until an HTTP date, when the response has no
    /// Date header.
    std::function<x::telem::Timestamp()> wall = x::telem::Timestamp::now;
};

/// @brief background event loop that drives all HTTP I/O through a single persistent
/// curl multi handle. Task threads submit Request objects and block on futures; the
/// event loop thread owns all curl handles internally. After a 429 or a 503 with a
/// Retry-After header, no request goes to the same base URL until the wait ends.
class Processor {
public:
    /// @param active_poll_timeout longest wait between checks while transfers are in
    /// flight. Socket activity, new submissions, and libcurl timers end it early.
    /// @param clock times the waits that servers ask for.
    explicit Processor(
        x::telem::TimeSpan active_poll_timeout = DEFAULT_ACTIVE_POLL_TIMEOUT,
        Clock clock = {}
    );
    ~Processor();

    Processor(const Processor &) = delete;
    Processor &operator=(const Processor &) = delete;

    /// @brief executes requests in parallel and blocks until all complete.
    /// @param requests the requests to execute concurrently.
    /// @returns per-request response/error pairs. A request queued behind an
    /// unreachable device fails with SKIPPED_ERROR without being sent. A request to a
    /// server that asked for a wait fails at once with HELD_ERROR without being sent.
    [[nodiscard]] std::vector<std::pair<Response, x::errors::Error>>
    execute(const std::vector<Request> &requests);

    /// @brief executes a single request and blocks until complete. Zero-allocation fast
    /// path — does not create a vector or delegate to the batch overload.
    /// @param request the request to execute.
    /// @returns the response paired with an error.
    [[nodiscard]] std::pair<Response, x::errors::Error> execute(const Request &request);

private:
    /// @brief internal state for a single in-flight curl transfer.
    struct ActiveTransfer {
        std::promise<std::pair<Response, x::errors::Error>> promise;
        std::string response_body;
        struct curl_slist *headers = nullptr;
        Method method;
        std::string base_url;
        x::telem::Timestamp start;
        /// @brief runs from start.
        x::telem::Stopwatch stopwatch;
        /// @brief time from start until the last request was sent. A redirect sends
        /// another request.
        x::telem::TimeSpan sent_after;
        /// @brief time from start until the last response began.
        x::telem::TimeSpan answered_after;
        CURL *handle = nullptr;
        /// @brief scheme, host, and port of the request URL.
        std::string origin;
        /// @brief origin of a redirect target the transfer refused to send to.
        std::string refused_origin;
        /// @brief true when sending the request twice has the same effect as once.
        bool idempotent = false;
        /// @brief path of a 301 target that the transfer refused to send a request
        /// that is not idempotent to.
        std::string moved_to;
        /// @brief true when a 302 or 303 turned a request that is not idempotent into
        /// a GET, which a later 301 may follow.
        bool sends_get = false;
        /// @brief bytes of requests sent before the latest request.
        long request_size = 0;
        /// @brief responses that led to another request before the latest request.
        long follows = 0;
        /// @brief true when the transfer refused to send a request that is not
        /// idempotent again.
        bool refused_repeat = false;
    };

    /// @brief a pending request waiting to be picked up by the event loop.
    struct PendingRequest {
        const Request *request;
        std::promise<std::pair<Response, x::errors::Error>> promise;
    };

    /// @brief in-flight count and requests waiting for a slot on one base URL.
    struct Gate {
        /// @brief cap taken from the first request that opened the gate.
        std::size_t cap = 0;
        std::size_t in_flight = 0;
        std::deque<PendingRequest> waiting;
        x::telem::Timestamp last_reached{0};
        /// @brief latest dispatch time among this batch's unreachable results.
        x::telem::Timestamp unreachable_start{0};
        bool touched = false;
    };

    /// @brief a base URL that gets no requests until a time.
    struct Held {
        std::chrono::steady_clock::time_point until;
        std::string description;
    };

    using GateIter = std::unordered_map<std::string, Gate>::iterator;

    /// @brief event loop that processes pending requests and drives curl transfers.
    void run();

    /// @brief builds a Response + Error pair from a completed curl handle.
    static std::pair<Response, x::errors::Error>
    build_result(CURL *handle, CURLcode result_code, ActiveTransfer &t);

    /// @brief notes in t the origin that its transfer goes to next, when a redirect
    /// leads to another origin than that of the request.
    /// @returns whether the transfer stays on the origin of the request.
    static bool keeps_origin(ActiveTransfer &t);

    /// @brief curl callback before a host name is looked up. Ends the transfer on a
    /// redirect to another origin before the lookup.
    static int resolver_callback(void *, void *, void *data);

    /// @brief curl callback between the creation of a socket and its connection. Ends
    /// the transfer on a redirect to another origin that needs no lookup, such as an IP
    /// address or a name that curl has in its cache.
    static int sockopt_callback(void *data, curl_socket_t, curlsocktype);

    /// @brief notes in t what it sent and received so far. Call it once before each
    /// request.
    /// @returns whether curl is about to send the last request again, as it does when a
    /// connection that it reuses ends with no response.
    static bool repeats_request(ActiveTransfer &t);

    /// @brief curl callback before each request is sent. Ends the transfer on a
    /// redirect to another origin that has an open connection, as curl sends custom
    /// headers, such as an API key, to any redirect target. Also ends a request that is
    /// not idempotent on a 301, or when curl is about to send it again, unless an
    /// earlier 302 or 303 turned it into a GET. Notes in the transfer when the request
    /// goes out.
    static int prereq_callback(void *data, char *, char *, int, int);

    /// @brief curl callback for each line of the response headers. Notes in the
    /// transfer when a response begins.
    static std::size_t
    header_callback(char *line, std::size_t size, std::size_t nitems, void *data);

    /// @brief creates a curl easy handle from a Request and ActiveTransfer.
    static CURL *create_handle(const Request &req, ActiveTransfer &t);

    /// @brief starts the transfer for p on gate, false if no curl handle could be made.
    bool dispatch(PendingRequest &&p, Gate &gate);

    /// @brief starts a hold on base_url when resp, the response of handle, asks for
    /// one, and notes it in resp. An earlier hold that ends later stays.
    void start_hold(CURL *handle, const std::string &base_url, Response &resp);

    /// @returns the hold on base_url, or nullopt when it has none or it ended.
    std::optional<Hold> find_hold(const std::string &base_url);

    /// @brief detaches and destroys a transfer's curl handle.
    void finish(CURL *handle, const ActiveTransfer &t);

    /// @brief fails every active and waiting request with err.
    void fail_all(const x::errors::Error &err);

    CURLM *multi = nullptr;
    Clock clock;
    int active_poll_timeout_ms;
    std::thread io_thread;
    std::atomic<bool> running{true};
    std::mutex queue_mutex;
    std::deque<PendingRequest> pending;
    std::unordered_map<CURL *, ActiveTransfer> active;
    /// @brief per base URL gates, touched only by the event loop thread.
    std::unordered_map<std::string, Gate> gates;
    /// @brief holds by base URL, touched only by the event loop thread.
    std::unordered_map<std::string, Held> holds;
    /// @brief gates with completions in the current batch.
    std::vector<GateIter> touched;
};
}
