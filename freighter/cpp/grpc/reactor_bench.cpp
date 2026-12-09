// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Compares three ways to send on a gRPC stream from a task thread: a sync Write on the
// task thread, a sync Write on a sender thread that the task thread hands off to, and a
// callback-API StartWrite on the task thread. Reports the round trip through an echo
// server, and how long the task thread spends in each send.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstring>
#include <deque>
#include <functional>
#include <iostream>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "grpcpp/create_channel.h"
#include "grpcpp/security/credentials.h"

#include "freighter/cpp/grpc/testutil/server.h"

namespace {
using Clock = std::chrono::steady_clock;
using Message = test::Message;
using Svc = test::StreamMessageService;
constexpr std::string_view PREFIX = "Read request: ";

int64_t now_ns() {
    return std::chrono::duration_cast<std::chrono::nanoseconds>(
               Clock::now().time_since_epoch()
    )
        .count();
}

Message make(const int64_t due, const size_t size) {
    Message m;
    auto p = std::to_string(due);
    p.resize(std::max(size, p.size() + 1), ' ');
    m.set_payload(std::move(p));
    return m;
}

int64_t due_of(const Message &m) {
    return std::stoll(m.payload().substr(PREFIX.size(), 24));
}

struct Results {
    std::mutex mu;
    std::vector<int64_t> rtt;
    void add(const int64_t v) {
        std::lock_guard l(mu);
        rtt.push_back(v);
    }
};

double pct(std::vector<int64_t> v, const double p) {
    if (v.empty()) return 0;
    std::sort(v.begin(), v.end());
    const auto i = static_cast<size_t>(p * static_cast<double>(v.size() - 1));
    return static_cast<double>(v[i]) / 1000.0;
}

class Reactor final : public ::grpc::ClientBidiReactor<Message, Message> {
    std::mutex mu;
    std::deque<Message> queue;
    bool in_flight = false;
    Message current;
    Message read;
    Results &results;
    std::mutex done_mu;
    std::condition_variable done_cv;
    bool done = false;

public:
    ::grpc::ClientContext ctx;

    explicit Reactor(Results &r): results(r) {}

    void start(Svc::Stub &stub) {
        stub.async()->Exec(&this->ctx, this);
        this->StartRead(&this->read);
        this->StartCall();
    }

    void write(Message m) {
        std::unique_lock l(this->mu);
        if (this->in_flight) {
            this->queue.push_back(std::move(m));
            return;
        }
        this->in_flight = true;
        this->current = std::move(m);
        l.unlock();
        this->StartWrite(&this->current);
    }

    void OnWriteDone(bool ok) override {
        if (!ok) return;
        std::unique_lock l(this->mu);
        if (this->queue.empty()) {
            this->in_flight = false;
            return;
        }
        this->current = std::move(this->queue.front());
        this->queue.pop_front();
        l.unlock();
        this->StartWrite(&this->current);
    }

    void OnReadDone(bool ok) override {
        if (!ok) return;
        this->results.add(now_ns() - due_of(this->read));
        this->StartRead(&this->read);
    }

    void OnDone(const ::grpc::Status &) override {
        std::lock_guard l(this->done_mu);
        this->done = true;
        this->done_cv.notify_all();
    }

    void close() {
        this->ctx.TryCancel();
        std::unique_lock l(this->done_mu);
        this->done_cv.wait(l, [this] { return this->done; });
    }
};

struct Case {
    std::string name;
    double rate;
    size_t size;
};

template<typename Send>
std::vector<int64_t> drive(const Case &c, Send send, const std::chrono::seconds d) {
    std::vector<int64_t> calls;
    const auto start = Clock::now();
    const auto end = start + d;
    auto next = start;
    const auto interval = std::chrono::nanoseconds(
        c.rate > 0 ? static_cast<int64_t>(1e9 / c.rate) : 0
    );
    while (Clock::now() < end) {
        auto due = now_ns();
        if (c.rate > 0) {
            std::this_thread::sleep_until(next);
            due = std::chrono::duration_cast<std::chrono::nanoseconds>(
                      next.time_since_epoch()
            )
                      .count();
            next += interval;
        }
        auto m = make(due, c.size);
        const auto before = now_ns();
        send(std::move(m));
        calls.push_back(now_ns() - before);
    }
    return calls;
}

void report(
    const Case &c,
    const std::string &mode,
    std::vector<int64_t> rtt,
    const std::vector<int64_t> &calls,
    const double secs
) {
    std::cout << "{\"case\":\"" << c.name << "\",\"mode\":\"" << mode
              << "\",\"n\":" << rtt.size()
              << ",\"fps\":" << static_cast<double>(rtt.size()) / secs
              << ",\"rtt_p50_us\":" << pct(rtt, 0.5)
              << ",\"rtt_p99_us\":" << pct(rtt, 0.99)
              << ",\"rtt_p100_us\":" << pct(rtt, 1.0)
              << ",\"call_p50_us\":" << pct(calls, 0.5)
              << ",\"call_p99_us\":" << pct(calls, 0.99)
              << ",\"call_p100_us\":" << pct(calls, 1.0) << "}" << std::endl;
}

void run_sync(Svc::Stub &stub, const Case &c, const bool handoff) {
    Results results;
    ::grpc::ClientContext ctx;
    auto stream = stub.Exec(&ctx);
    std::thread reader([&] {
        Message m;
        while (stream->Read(&m))
            results.add(now_ns() - due_of(m));
    });
    std::mutex mu;
    std::condition_variable cv;
    std::deque<Message> queue;
    bool closing = false;
    std::thread sender;
    if (handoff)
        sender = std::thread([&] {
            std::deque<Message> batch;
            while (true) {
                {
                    std::unique_lock l(mu);
                    cv.wait(l, [&] { return closing || !queue.empty(); });
                    if (queue.empty()) return;
                    batch.swap(queue);
                }
                for (auto &m: batch)
                    stream->Write(m);
                batch.clear();
            }
        });
    const auto d = std::chrono::seconds(3);
    std::vector<int64_t> calls;
    if (handoff)
        calls = drive(
            c,
            [&](Message m) {
                bool wake;
                {
                    std::lock_guard l(mu);
                    wake = queue.empty();
                    queue.push_back(std::move(m));
                }
                if (wake) cv.notify_one();
            },
            d
        );
    else
        calls = drive(c, [&](Message m) { stream->Write(m); }, d);
    if (handoff) {
        {
            std::lock_guard l(mu);
            closing = true;
        }
        cv.notify_one();
        sender.join();
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    stream->WritesDone();
    reader.join();
    static_cast<void>(stream->Finish());
    report(c, handoff ? "handoff" : "sync", results.rtt, calls, 3);
}

void run_reactor(Svc::Stub &stub, const Case &c) {
    Results results;
    auto reactor = std::make_unique<Reactor>(results);
    reactor->start(stub);
    const auto calls = drive(
        c,
        [&](Message m) { reactor->write(std::move(m)); },
        std::chrono::seconds(3)
    );
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    reactor->close();
    std::vector<int64_t> rtt;
    {
        std::lock_guard l(results.mu);
        rtt = results.rtt;
    }
    report(c, "reactor", rtt, calls, 3);
}
}

int main(int argc, char **argv) {
    const int rounds = argc > 1 ? std::stoi(argv[1]) : 1;
    freighter::grpc::testutil::Server server;
    auto channel = ::grpc::CreateChannel(
        server.target,
        ::grpc::InsecureChannelCredentials()
    );
    auto stub = Svc::NewStub(channel);
    const std::vector<Case> cases{
        {"64B@1kHz", 1000, 64},
        {"1.6KB@1kHz", 1000, 1600},
    };
    for (int r = 0; r < rounds; r++)
        for (const auto &c: cases) {
            run_sync(*stub, c, false);
            run_sync(*stub, c, true);
            run_reactor(*stub, c);
        }
    return 0;
}
