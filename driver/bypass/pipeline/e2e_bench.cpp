// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Measures frames from a bypass writer to a running Core: the latency from the write to
// the arrival of the frame on a streamer, the frames per second that arrive, the time
// that each write holds the task thread, and the growth of resident memory. Set
// SYNNAX_TEST_HOST and SYNNAX_TEST_PORT to name the Core. Prints one JSON line per
// case.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdint>
#include <iostream>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#ifdef __APPLE__
#include <mach/mach.h>
#elif defined(__linux__)
#include <fstream>

#include <unistd.h>
#endif

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/telem.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/writer.h"
#include "driver/control/state.h"
#include "driver/pipeline/acquisition.h"

namespace {
using Clock = std::chrono::steady_clock;

int64_t now_ns() {
    return std::chrono::duration_cast<std::chrono::nanoseconds>(
               Clock::now().time_since_epoch()
    )
        .count();
}

size_t resident_bytes() {
#ifdef __APPLE__
    mach_task_basic_info info{};
    mach_msg_type_number_t count = MACH_TASK_BASIC_INFO_COUNT;
    if (task_info(
            mach_task_self(),
            MACH_TASK_BASIC_INFO,
            reinterpret_cast<task_info_t>(&info),
            &count
        ) != KERN_SUCCESS)
        return 0;
    return info.resident_size;
#elif defined(__linux__)
    std::ifstream statm("/proc/self/statm");
    size_t pages = 0;
    size_t resident = 0;
    statm >> pages >> resident;
    return resident * static_cast<size_t>(sysconf(_SC_PAGESIZE));
#else
    return 0;
#endif
}

/// @brief a Core writer that blocks for stall every period, as a Core that falls
/// behind does.
class SlowWriter final : public driver::pipeline::Writer {
    std::unique_ptr<driver::pipeline::Writer> inner;
    std::chrono::milliseconds stall;
    std::chrono::milliseconds period;
    Clock::time_point next;

public:
    SlowWriter(
        std::unique_ptr<driver::pipeline::Writer> inner,
        const std::chrono::milliseconds stall,
        const std::chrono::milliseconds period
    ):
        inner(std::move(inner)),
        stall(stall),
        period(period),
        next(Clock::now() + period) {}

    x::errors::Error write(const x::telem::Frame &fr) override {
        if (Clock::now() >= this->next) {
            std::this_thread::sleep_for(this->stall);
            this->next = Clock::now() + this->period;
        }
        return this->inner->write(fr);
    }

    x::errors::Error
    set_authority(const driver::pipeline::Authorities &authorities) override {
        return this->inner->set_authority(authorities);
    }

    x::errors::Error close() override { return this->inner->close(); }
};

class SlowFactory final : public driver::pipeline::WriterFactory {
    std::shared_ptr<driver::pipeline::WriterFactory> inner;

public:
    explicit SlowFactory(std::shared_ptr<driver::pipeline::WriterFactory> inner):
        inner(std::move(inner)) {}

    std::pair<std::unique_ptr<driver::pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto [writer, err] = this->inner->open_writer(config, canceler);
        if (err) return {nullptr, err};
        return {
            std::make_unique<SlowWriter>(
                std::move(writer),
                std::chrono::milliseconds(200),
                std::chrono::milliseconds(1000)
            ),
            x::errors::NIL,
        };
    }
};

struct Case {
    std::string name;
    size_t channels;
    size_t samples;
    /// @brief frames per second, or 0 to write as fast as possible.
    double rate;
    std::chrono::milliseconds duration;
    bool slow = false;
};

double percentile(std::vector<int64_t> &values, const double p) {
    if (values.empty()) return 0;
    const auto i = static_cast<size_t>(p * static_cast<double>(values.size() - 1));
    std::nth_element(values.begin(), values.begin() + i, values.end());
    return static_cast<double>(values[i]) / 1e3;
}

void run(
    const std::shared_ptr<synnax::Synnax> &client,
    const Case &c,
    const int run_index
) {
    const auto prefix = "e2e_" + std::to_string(now_ns()) + "_";
    synnax::channel::Channel stamp{
        .name = prefix + "stamp",
        .data_type = x::telem::INT64_T,
        .is_virtual = true,
    };
    if (auto err = client->channels.create(stamp))
        throw std::runtime_error(err.message());
    std::vector<synnax::channel::Channel> data;
    for (size_t i = 1; i < c.channels; i++)
        data.push_back({
            .name = prefix + std::to_string(i),
            .data_type = x::telem::FLOAT32_T,
            .is_virtual = true,
        });
    if (!data.empty())
        if (auto err = client->channels.create(data))
            throw std::runtime_error(err.message());
    std::vector<synnax::channel::Key> keys{stamp.key};
    for (const auto &ch: data)
        keys.push_back(ch.key);

    auto [streamer, s_err] = client->telem.open_streamer({.channels = {stamp.key}});
    if (s_err) throw std::runtime_error(s_err.message());
    std::vector<int64_t> latencies;
    std::atomic<size_t> received = 0;
    std::atomic<int64_t> last_arrival = 0;
    std::thread receiver([&] {
        while (true) {
            auto [fr, err] = streamer.read();
            if (err) return;
            const auto arrival = now_ns();
            for (size_t i = 0; i < fr.size(); i++) {
                if (fr.channels->at(i) != stamp.key) continue;
                latencies.push_back(arrival - fr.series->at(i).at<int64_t>(0));
                received++;
            }
            last_arrival = arrival;
        }
    });

    std::shared_ptr<driver::pipeline::WriterFactory>
        server = std::make_shared<driver::pipeline::SynnaxWriterFactory>(client);
    if (c.slow) server = std::make_shared<SlowFactory>(server);
    driver::bypass::pipeline::WriterFactory factory(
        server,
        std::make_shared<driver::bypass::Bus>(),
        std::make_shared<driver::control::States>(),
        0,
        [client](
            const std::vector<synnax::channel::Key> &k,
            const std::shared_ptr<freighter::Canceler> &canceler
        ) { return client->channels.retrieve(k, canceler); }
    );
    auto [writer, w_err] = factory.open_writer(
        {
            .channels = keys,
            .start = x::telem::TimeStamp::now(),
            .subject = {.key = prefix, .name = prefix},
        },
        nullptr
    );
    if (w_err) throw std::runtime_error(w_err.message());

    const auto rss_before = resident_bytes();
    size_t rss_peak = rss_before;
    std::vector<int64_t> write_times;
    size_t sent = 0;
    const auto first_send = now_ns();
    const auto start = Clock::now();
    const auto end = start + c.duration;
    auto next = start;
    const auto interval = c.rate > 0 ? std::chrono::nanoseconds(
                                           static_cast<int64_t>(1e9 / c.rate)
                                       )
                                     : std::chrono::nanoseconds(0);
    std::vector<float> values(c.samples, 1.0f);
    while (Clock::now() < end) {
        if (c.rate > 0) {
            std::this_thread::sleep_until(next);
            next += interval;
        }
        x::telem::Frame fr(keys.size());
        fr.emplace(
            stamp.key,
            x::telem::Series(std::vector<int64_t>(c.samples, now_ns()))
        );
        for (size_t i = 1; i < keys.size(); i++)
            fr.emplace(keys[i], x::telem::Series(values));
        const auto before = now_ns();
        if (auto err = writer->write_and_clear(fr))
            throw std::runtime_error(err.message());
        write_times.push_back(now_ns() - before);
        sent++;
        if (sent % 64 == 0) rss_peak = std::max(rss_peak, resident_bytes());
    }
    const auto drain_deadline = Clock::now() + std::chrono::seconds(10);
    while (received < sent && Clock::now() < drain_deadline)
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
    static_cast<void>(writer->close());
    streamer.close_send();
    receiver.join();
    static_cast<void>(streamer.close());

    const auto span_s = static_cast<double>(last_arrival - first_send) / 1e9;
    const auto fps = span_s > 0 ? static_cast<double>(received) / span_s : 0;
    std::cout << R"({"case":")" << c.name << R"(","run":)" << run_index
              << ",\"sent\":" << sent << ",\"received\":" << received
              << ",\"p50_us\":" << percentile(latencies, 0.5)
              << ",\"p99_us\":" << percentile(latencies, 0.99)
              << ",\"max_us\":" << percentile(latencies, 1.0) << ",\"fps\":" << fps
              << ",\"sps\":" << fps * static_cast<double>(c.channels * c.samples)
              << ",\"write_p99_us\":" << percentile(write_times, 0.99)
              << ",\"write_max_us\":" << percentile(write_times, 1.0)
              << ",\"rss_growth_mb\":"
              << static_cast<double>(rss_peak - rss_before) / (1024.0 * 1024.0) << "}"
              << std::endl;
}
}

int main(int argc, char **argv) {
    try {
        const int runs = argc > 1 ? std::stoi(argv[1]) : 1;
        const auto client = std::make_shared<synnax::Synnax>(test_client_config());
        const std::vector<Case> cases{
            {"10x1@1kHz", 10, 1, 1000, std::chrono::seconds(3)},
            {"100x4@1kHz", 100, 4, 1000, std::chrono::seconds(3)},
            {"100x1000@100Hz", 100, 1000, 100, std::chrono::seconds(3)},
            {"10x1@max", 10, 1, 0, std::chrono::seconds(2)},
            {"100x4@max", 100, 4, 0, std::chrono::seconds(2)},
            {"100x1000@max", 100, 1000, 0, std::chrono::seconds(2)},
            {"100x4@1kHz slow Core", 100, 4, 1000, std::chrono::seconds(3), true},
        };
        for (int r = 0; r < runs; r++)
            for (const auto &c: cases)
                run(client, c, r);
    } catch (const std::exception &e) {
        std::cerr << e.what() << std::endl;
        return 1;
    }
    return 0;
}
