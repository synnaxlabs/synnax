// Plays the same random streams on two builds of the client and writes what each read gives.
#include <atomic>
#include <cstdint>
#include <cstdlib>
#include <fstream>
#include <memory>
#include <random>
#include <sstream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/connection/versions.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
using Response = grpc::framer::StreamerResponse;
using Script = freighter::testutil::Script<grpc::framer::StreamerRequest, Response>;
using IterResponse = grpc::framer::IteratorResponse;
using IterScript = freighter::testutil::Script<grpc::framer::IteratorRequest, IterResponse>;
using Rng = std::mt19937;

const channel::Channel A{.key = 1, .data_type = x::telem::FLOAT32_T};
const channel::Channel C{.key = 2, .data_type = x::telem::INT64_T};

int pick(Rng &rng, const int n) { return static_cast<int>(rng() % n); }

std::string dump(const x::telem::Frame &fr) {
    std::ostringstream o;
    o << "channels";
    const auto hash = [](const std::string &s) { return std::hash<std::string>{}(s); };
    if (fr.channels != nullptr)
        for (std::size_t i = 0; i < fr.channels->size(); i++) {
            const auto &s = fr.series->at(i);
            o << " " << fr.channels->at(i) << ":" << s.data_type().name() << ":" << s.size() << ":" << s.clock << ":"
              << s.alignment.uint64() << ":" << hash(s.to_proto().SerializeAsString());
        }
    if (fr.times != nullptr)
        for (const auto &t: *fr.times)
            o << " time " << t.group << ":" << t.series.clock << ":" << t.series.size() << ":"
              << t.series.alignment.uint64() << ":" << hash(t.series.to_proto().SerializeAsString());
    return o.str();
}

std::string dump(const x::errors::Error &err) {
    return err ? " | " + err.type() + " " + err.data() : " | ok";
}

x::telem::Frame frame(Rng &rng, const bool two, const std::uint32_t at) {
    x::telem::Frame fr(2);
    const int n = 1 + pick(rng, 4);
    if (pick(rng, 8) != 0) {
        x::telem::Series s(std::vector<float>(n, static_cast<float>(at)));
        s.clock = 9;
        s.alignment = x::telem::Alignment(1, at);
        fr.emplace(1, std::move(s));
    }
    if (two && pick(rng, 3) != 0) {
        x::telem::Series s(std::vector<std::int64_t>(n, at));
        s.clock = 9;
        s.alignment = x::telem::Alignment(1, at);
        fr.emplace(2, std::move(s));
    }
    if (pick(rng, 6) != 0) {
        x::telem::Series s(x::telem::TIMESTAMP_T, n);
        for (int i = 0; i < n; i++) s.write(x::telem::Timestamp(100 * at + i));
        s.clock = 9;
        s.alignment = x::telem::Alignment(1, at);
        fr.emplace_time(0, std::move(s));
    }
    return fr;
}

/// @returns the bytes of a frame, at times cut short or with a changed bit.
std::string bytes_of(Rng &rng, Codec &codec, const x::telem::Frame &fr, const int damage) {
    std::vector<std::uint8_t> b;
    EXPECT_NIL(codec.encode(fr, b, {9}));
    std::string s(b.begin(), b.end());
    if (pick(rng, 100) >= damage || s.empty()) return s;
    if (pick(rng, 2) == 0) s.resize(pick(rng, static_cast<int>(s.size())));
    else s[pick(rng, static_cast<int>(s.size()))] ^= static_cast<char>(1 << pick(rng, 8));
    return s;
}

std::shared_ptr<connection::Versions> skewed(const bool on) {
    if (!on) return nullptr;
    auto v = std::make_shared<connection::Versions>("0.63.0");
    v->set_core("0.61.2");
    return v;
}

const std::vector<x::errors::Error> ENDS{freighter::ERR_EOF, x::errors::VALIDATION, freighter::UNREACHABLE};

/// @brief one stream: frames of the first keys, a key change, then frames of the new
/// keys, with markers, acks and empty responses between them, as the Core sends them.
void stream_play(const std::uint32_t id, std::ostream &out) {
    Rng rng(id);
    const int damage = id % 3 == 0 ? 15 : 0;
    const bool none = pick(rng, 4) == 0, two = pick(rng, 2) == 0, two_after = pick(rng, 2) == 0;
    const bool heard = pick(rng, 4) != 0, change = none || pick(rng, 2) == 0;
    // The Core's side: a state for each request that names channels.
    Codec core(channel::Client(channel_retrieve({A, C}, 2), nullptr));
    std::deque<Response> responses(1);
    const auto fill = [&](const bool with, const bool plain, const int n, const std::uint32_t from) {
        for (int i = 0; i < n; i++) {
            Response res;
            const int kind = pick(rng, 10);
            if (kind == 0 && heard) res.set_missed(true);
            else if (kind == 1) res.set_ack(true);
            else if (!plain) res.set_buffer(bytes_of(rng, core, frame(rng, with, from + i), damage));
            // With no channels the Core sends its plain form, which is empty.
            if (plain) *res.mutable_frame() = x::telem::Frame().to_proto();
            responses.push_back(std::move(res));
        }
    };
    const int first = pick(rng, 6), second = 1 + pick(rng, 6);
    if (!none) EXPECT_NIL(core.update({1, 2}));
    fill(two, none, first, 1);
    if (change) {
        EXPECT_NIL(core.update({1, 2}));
        fill(two_after, false, second, 50);
    }
    auto script = std::make_shared<Script>(Script{.responses = std::move(responses), .status = ENDS[pick(rng, 3)]});
    const Client client{
        freighter::testutil::scripted_client(script), nullptr, nullptr,
        channel::Client(channel_retrieve({A, C}, 2), nullptr), skewed(pick(rng, 2) == 0)
    };
    int missed = 0;
    StreamerConfig cfg;
    if (!none) cfg.channels = {1, 2};
    if (heard) cfg.on_missed = [&missed] { ++missed; };
    auto [streamer, err] = client.open_streamer(cfg);
    out << "== stream " << id << dump(err) << "\n";
    const int set_at = change ? pick(rng, first + 1) : -1;
    for (int i = 0; i < first + second + 3; i++) {
        if (i == set_at) out << "set" << dump(streamer.set_channels({1, 2})) << "\n";
        try {
            const auto [fr, read_err] = streamer.read();
            out << i << " " << dump(fr) << dump(read_err) << " missed " << missed << "\n";
        } catch (const std::exception &e) { out << i << " THROWS " << e.what() << "\n"; }
    }
    for (const auto &rq: script->requests) out << "request " << rq.ShortDebugString().size() << " " << rq.keys_size() << "\n";
    out << "close" << dump(streamer.close()) << "\n";
}

void iterator_play(const std::uint32_t id, std::ostream &out) {
    Rng rng(id);
    const int damage = id % 3 == 0 ? 15 : 0;
    const bool two = pick(rng, 2) == 0;
    Codec core({1, 2}, {x::telem::FLOAT32_T, x::telem::INT64_T});
    auto script = std::make_shared<IterScript>();
    const auto ack = [&](const bool ok) {
        IterResponse res;
        res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Ack));
        res.set_ack(ok);
        script->responses.push_back(res);
    };
    ack(true);
    for (int step = 0; step < 4; step++) {
        for (int i = pick(rng, 4); i > 0; i--) {
            IterResponse res;
            res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Data));
            if (pick(rng, 8) != 0) res.set_buffer(bytes_of(rng, core, frame(rng, two, 10 * step + i), damage));
            script->responses.push_back(res);
        }
        ack(pick(rng, 5) != 0);
    }
    script->status = ENDS[pick(rng, 3)];
    const Client client{nullptr, nullptr, freighter::testutil::scripted_client(script), channel::Client(), skewed(pick(rng, 2) == 0)};
    auto [iter, err] = client.open_iterator(IteratorConfig{.channels = {1, 2}});
    out << "== iterator " << id << dump(err) << "\n";
    for (int i = 0; i < 6; i++) {
        try {
            const auto [ok, call_err] = i % 2 == 0 ? iter.next() : iter.prev();
            out << i << " " << ok << " " << dump(iter.value) << dump(call_err) << "\n";
        } catch (const std::exception &e) { out << i << " THROWS " << e.what() << "\n"; }
    }
    out << "close" << dump(iter.close()) << "\n";
}

/// @brief a stream with no end that gives the frames of the first state.
class Feed final : public freighter::Stream<grpc::framer::StreamerRequest, Response> {
    std::string first, later;
    std::atomic<int> &reads;

public:
    Feed(std::string first, std::string later, std::atomic<int> &reads):
        first(std::move(first)), later(std::move(later)), reads(reads) {}
    std::pair<Response, x::errors::Error> receive() override {
        Response res;
        const int n = this->reads++;
        if (n == 1) res.set_buffer(this->first);
        else if (n % 50 == 3) res.set_missed(true);
        else if (n > 1) res.set_buffer(this->later);
        return {std::move(res), x::errors::NIL};
    }
    bool read(Response &) override { return false; }
    x::errors::Error send(grpc::framer::StreamerRequest &) const override { return x::errors::NIL; }
    void close_send() override {}
    void cancel() override {}
};
}

TEST(ZZ, Plays) {
    const char *path = std::getenv("ZZ_OUT");
    if (path == nullptr) GTEST_SKIP();
    std::ofstream out(path);
    for (std::uint32_t id = 0; id < 20000; id++) stream_play(id, out);
    for (std::uint32_t id = 0; id < 20000; id++) iterator_play(id, out);
}

TEST(ZZ, SetChannelsWhileReading) {
    Codec core({1}, {x::telem::FLOAT32_T});
    Rng rng(1);
    x::telem::Frame fr(1);
    x::telem::Series s(std::vector<float>(3, 1.0f));
    fr.emplace(1, std::move(s));
    const auto first = bytes_of(rng, core, fr, 0), later = bytes_of(rng, core, fr, 0);
    std::atomic<int> reads = 0, missed = 0;
    const Client client{
        std::make_unique<freighter::testutil::StreamClient<grpc::framer::StreamerRequest, Response>>(
            std::make_unique<Feed>(first, later, reads)
        ),
        nullptr, nullptr, channel::Client(channel_retrieve({A, C}, 2000), nullptr)
    };
    StreamerConfig cfg;
    cfg.channels = {1};
    cfg.on_missed = [&missed] { ++missed; };
    auto streamer = ASSERT_NIL_P(client.open_streamer(cfg));
    std::atomic<bool> done = false;
    int frames = 0;
    std::thread reader([&] {
        while (!done) {
            const auto got = ASSERT_NIL_P(streamer.read());
            if (got.size() == 1) frames++;
        }
    });
    for (int i = 0; i < 2000; i++) EXPECT_NIL(streamer.set_channels({static_cast<channel::Key>(1 + i % 2)}));
    done = true;
    reader.join();
    std::cout << "race play: " << reads << " reads, " << frames << " frames, " << missed << " markers\n";
    EXPECT_GT(frames, 100);
}
}
