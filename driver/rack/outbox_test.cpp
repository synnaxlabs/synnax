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
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <future>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "absl/crc/crc32c.h"
#include "gtest/gtest.h"
#include <grpcpp/security/server_credentials.h>
#include <grpcpp/server.h>
#include <grpcpp/server_builder.h>
#include <grpcpp/server_context.h>

#include "client/cpp/connection/checker.h"
#include "client/cpp/connection/versions.h"
#include "client/cpp/status/status.h"
#include "client/cpp/synnax.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#ifndef _WIN32
#include <unistd.h>
#endif

#include "core/pkg/transport/grpc/connectivity/connectivity.grpc.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"
#include "driver/rack/rack.h"

namespace driver::rack {
/// @brief writes a segment file start at path with the format version and flags, which
/// a newer Driver writes.
void write_future_segment(
    const std::filesystem::path &path,
    const std::uint16_t version = 2,
    const std::uint16_t flags = 0
) {
    std::string header(outbox::SEGMENT_MAGIC.data(), outbox::SEGMENT_MAGIC.size());
    for (const auto v: {version, flags}) {
        header.push_back(static_cast<char>(v & 0xFF));
        header.push_back(static_cast<char>(v >> 8));
    }
    header += std::string(journal::HEADER_SIZE - 16, '\0');
    const auto crc = static_cast<std::uint32_t>(absl::ComputeCrc32c(header));
    for (int i = 0; i < 4; i++)
        header.push_back(static_cast<char>(crc >> (8 * i)));
    std::ofstream(path, std::ios::binary) << header;
}

/// @returns the text of err as a sentence, as outbox_failure gives it.
std::string sentence(const x::errors::Error &err) {
    return err.data().ends_with('.') ? err.data() : err.data() + ".";
}

class OutboxFailureTest : public ::testing::Test {
protected:
    std::filesystem::path root;
    std::filesystem::path dir;

    void SetUp() override {
        this->root = std::filesystem::temp_directory_path() /
                     ("rack_outbox_" + x::uuid::create().to_string());
        this->dir = this->root / OUTBOX_DIR;
        std::filesystem::create_directories(this->dir);
    }

    void TearDown() override {
        std::error_code ec;
        std::filesystem::permissions(this->root, std::filesystem::perms::owner_all, ec);
        std::filesystem::remove_all(this->root, ec);
    }

    /// @returns the error of opening the outbox in dir.
    [[nodiscard]] x::errors::Error open_err() const {
        return outbox::Outbox::open({.dir = this->dir}).second;
    }
};

/// @brief it should tell the user to update the Driver when a newer Driver wrote the
/// outbox, and leave its files in place.
TEST_F(OutboxFailureTest, UnknownVersion) {
    write_future_segment(this->dir / "0.calls");
    const auto err = this->open_err();
    ASSERT_OCCURRED_AS(err, journal::UNKNOWN_VERSION);
    const auto failure = outbox_failure(this->dir, err);
    ASSERT_OCCURRED_AS(failure, journal::UNKNOWN_VERSION);
    ASSERT_EQ(
        failure.data(),
        "The Driver cannot open its outbox in " + this->dir.string() + ": " +
            sentence(err) + " A newer Driver wrote it. Update the Driver, or move " +
            this->dir.string() +
            " aside to discard the changes it holds for the Core. Then restart the "
            "Driver."
    );
    ASSERT_EQ(std::filesystem::file_size(this->dir / "0.calls"), journal::HEADER_SIZE);
}

/// @brief it should tell the user to update the Driver when a newer Driver set a flag
/// that this one must know to read the outbox.
TEST_F(OutboxFailureTest, UnknownFlag) {
    write_future_segment(this->dir / "0.calls", journal::VERSION, 0x0100);
    const auto err = this->open_err();
    ASSERT_OCCURRED_AS(err, journal::UNKNOWN_FLAG);
    const auto text = outbox_failure(this->dir, err).data();
    EXPECT_NE(text.find("A newer Driver wrote it."), std::string::npos);
    EXPECT_EQ(text.find(".."), std::string::npos) << text;
}

/// @brief it should tell the user to move a damaged outbox aside.
TEST_F(OutboxFailureTest, Corrupt) {
    ASSERT_NIL_P(outbox::Outbox::open({.dir = this->dir}));
    ASSERT_NIL(ASSERT_NIL_P(
                   journal::OffsetFile::open(this->dir / "offset", outbox::OFFSET_MAGIC)
    )
                   ->commit({.segment = 0, .pos = 1 << 30}));
    const auto err = this->open_err();
    ASSERT_OCCURRED_AS(err, journal::CORRUPT);
    const auto failure = outbox_failure(this->dir, err);
    ASSERT_OCCURRED_AS(failure, journal::CORRUPT);
    ASSERT_EQ(
        failure.data(),
        "The Driver cannot open its outbox in " + this->dir.string() + ": " +
            sentence(err) + " Its files are damaged. Move " + this->dir.string() +
            " aside to discard the changes it holds for the Core. Then restart the "
            "Driver."
    );
}

/// @brief it should tell the user to stop the other Driver that uses the outbox.
TEST_F(OutboxFailureTest, Locked) {
    const auto held = ASSERT_NIL_P(outbox::Outbox::open({.dir = this->dir}));
    const auto err = this->open_err();
    ASSERT_OCCURRED_AS(err, x::fs::LOCKED);
    const auto failure = outbox_failure(this->dir, err);
    ASSERT_OCCURRED_AS(failure, x::fs::LOCKED);
    ASSERT_EQ(
        failure.data(),
        "The Driver cannot open its outbox in " + this->dir.string() + ": " +
            sentence(err) +
            " Another Driver uses it. Stop the other Driver, or give each Driver "
            "its own state directory. Then restart the Driver."
    );
}

/// @brief it should tell the user to let the Driver write the outbox directory.
TEST_F(OutboxFailureTest, UnwritableDirectory) {
#ifdef _WIN32
    GTEST_SKIP() << "POSIX modes do not apply on Windows";
#else
    if (geteuid() == 0) GTEST_SKIP() << "root writes any directory";
    std::filesystem::remove_all(this->dir);
    std::filesystem::permissions(
        this->root,
        std::filesystem::perms::owner_read | std::filesystem::perms::owner_exec
    );
    const auto err = this->open_err();
    ASSERT_OCCURRED_AS(err, outbox::BASE_ERROR);
    ASSERT_EQ(
        outbox_failure(this->dir, err).data(),
        "The Driver cannot open its outbox in " + this->dir.string() + ": " +
            sentence(err) + " Make sure that the Driver can write to " +
            this->dir.string() +
            " and that the disk has free space. On Linux, run 'sudo synnax-driver "
            "install' to update the service. Then restart the Driver."
    );
#endif
}

/// @brief it should add no second full stop after a cause that ends in one.
TEST(OutboxStuckTest, KeepsOneFullStop) {
    const auto health = outbox_stuck(
        "/data/outbox",
        x::telem::MINUTE,
        x::errors::Error(freighter::UNREACHABLE, "connection refused.")
    );
    EXPECT_FALSE(health.description.contains("..")) << health.description;
}

/// @brief it should warn that the outbox is stuck, with the error and the fix.
TEST(OutboxStuckTest, Warns) {
    const auto health = outbox_stuck(
        "/data/outbox",
        5 * x::telem::MINUTE,
        x::errors::Error(freighter::UNREACHABLE, "connection refused")
    );
    EXPECT_EQ(health.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.message, OUTBOX_STUCK_MSG);
    EXPECT_EQ(
        health.description,
        "The Core has not taken the first Arc status set or range change for " +
            (5 * x::telem::MINUTE).to_string() +
            ": connection refused. Check that the Driver can reach the Core and that "
            "the Core is running. The Driver keeps them in /data/outbox and sends them "
            "once the Core takes them."
    );
}

class OpenSpoolTest : public ::testing::Test {
protected:
    Config cfg;

    void SetUp() override {
        this->cfg.state_dir = std::filesystem::temp_directory_path() /
                              ("rack_spool_" + x::uuid::create().to_string());
    }

    void TearDown() override {
        std::error_code ec;
        std::filesystem::remove_all(this->cfg.state_dir, ec);
    }

    [[nodiscard]] std::filesystem::path dir() const {
        return this->cfg.state_dir / DATA_DIR / SPOOL_DIR;
    }
};

/// @brief it should open the spool in the data directory and raise no warning.
TEST_F(OpenSpoolTest, OpensInTheDataDirectory) {
    const auto spool = open_spool(this->cfg);
    ASSERT_NE(spool, nullptr);
    ASSERT_TRUE(std::filesystem::is_directory(this->dir()));
    ASSERT_FALSE(this->cfg.spool_alert->get().has_value());
}

/// @brief it should warn that it cut the damaged tail of a spool segment at the open.
TEST_F(OpenSpoolTest, WarnsOfACutSegmentTail) {
    {
        const auto spool = ASSERT_NIL_P(spool::Spool::open({.dir = this->dir()}));
        const auto writer = ASSERT_NIL_P(spool->open_writer({
            .cluster = x::uuid::create(),
            .channels = {1},
            .indexes = {0},
            .data_types = {x::telem::FLOAT32_T},
        }));
        x::telem::Frame fr(1, x::telem::Series(1.0f));
        ASSERT_NIL(writer->write(fr));
        ASSERT_NIL(writer->close());
    }
    for (const auto &entry: std::filesystem::directory_iterator(this->dir()))
        if (entry.path().extension() == ".seg") {
            std::ofstream out(entry.path(), std::ios::binary | std::ios::app);
            out.write("\x40\x00\x00", 3);
        }
    ASSERT_NE(open_spool(this->cfg), nullptr);
    const auto health = this->cfg.spool_alert->get();
    ASSERT_TRUE(health.has_value());
    EXPECT_EQ(health.value().message, "Lost damaged spool data");
    EXPECT_EQ(
        health.value().description,
        "A crash or a power loss damaged 3 bytes at the end of spool segments in " +
            this->dir().string() +
            ". The Driver cut them, so the frames in them do not reach the Core."
    );
}

/// @brief it should warn that another Driver uses the spool, and tell the user to stop
/// it.
TEST_F(OpenSpoolTest, WarnsWhenAnotherDriverHoldsIt) {
    std::filesystem::create_directories(this->dir());
    const auto held = ASSERT_NIL_P(spool::Spool::open({.dir = this->dir()}));
    const auto err = spool::Spool::open({.dir = this->dir()}).second;
    ASSERT_OCCURRED_AS(err, x::fs::LOCKED);
    ASSERT_EQ(open_spool(this->cfg), nullptr);
    const auto health = this->cfg.spool_alert->get();
    ASSERT_TRUE(health.has_value());
    EXPECT_EQ(health.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.value().message, SPOOL_FAILURE_MSG);
    EXPECT_EQ(
        health.value().description,
        "The Driver cannot open its spool in " + this->dir().string() + ": " +
            sentence(err) +
            " Until it opens, tasks drop the frames that the Core cannot take during "
            "an outage. Another Driver uses it. Stop the other Driver, or give each "
            "Driver its own state directory. Then restart the Driver."
    );
}

/// @brief it should tell the user to fix a spool setting that is out of its range.
TEST(SpoolFailureTest, InvalidConfig) {
    const auto err = x::errors::Error(spool::INVALID_CONFIG, "cap must be more than 0");
    EXPECT_EQ(
        spool_failure("/data/spool", err).description,
        "The Driver cannot open its spool in /data/spool: cap must be more than 0. "
        "Until it opens, tasks drop the frames that the Core cannot take during an "
        "outage. Fix the spool settings of the Driver. Then restart the Driver."
    );
}

/// @brief it should tell the user to let the Driver write the spool directory.
TEST(SpoolFailureTest, OtherErrors) {
    const auto err = x::errors::Error(spool::BASE_ERROR, "permission denied");
    EXPECT_EQ(
        spool_failure("/data/spool", err).description,
        "The Driver cannot open its spool in /data/spool: permission denied. Until it "
        "opens, tasks drop the frames that the Core cannot take during an outage. "
        "Make sure that the Driver can write to /data/spool and that the disk has free "
        "space. On Linux, run 'sudo synnax-driver install' to update the service. "
        "Then restart the Driver."
    );
}

/// @brief it should warn that a write failed, with the error and the fix.
TEST(OutboxWriteFailedTest, Warns) {
    const auto health = outbox_write_failed(
        "/data/outbox",
        x::errors::Error(journal::BASE_ERROR, "no space left on device")
    );
    EXPECT_EQ(health.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.message, OUTBOX_WRITE_MSG);
    EXPECT_EQ(
        health.description,
        "The Driver cannot write Arc status sets or range changes to its outbox in "
        "/data/outbox: no space left on device. It keeps them in memory and sends "
        "them once the Core takes them, but loses them if the Driver stops first. "
        "Check that the disk has free space and has no faults."
    );
}

/// @brief a connectivity transport of a Core of cluster.
class ClusterCheckClient final : public synnax::connection::CheckClient {
public:
    const std::string cluster;

    explicit ClusterCheckClient(std::string cluster): cluster(std::move(cluster)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::connectivity::CheckResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::connectivity::CheckRequest &,
        const freighter::SendOptions &
    ) override {
        grpc::connectivity::CheckResponse res;
        res.set_cluster_key(this->cluster);
        res.set_node_time(x::telem::Timestamp::now().nanoseconds());
        return {res, x::errors::NIL};
    }
};

using SetClient = freighter::testutil::UnaryClient<
    ::grpc::status::SetByKeyOrNameRequest,
    ::grpc::status::SetByKeyOrNameResponse>;

class OpenOutboxClusterTest : public ::testing::Test {
protected:
    Config cfg;

    void SetUp() override {
        this->cfg.connection.port = 1;
        this->cfg.state_dir = std::filesystem::temp_directory_path() /
                              ("rack_outbox_" + x::uuid::create().to_string());
        this->cfg.remote_info.cluster_key = x::uuid::create();
        this->cfg.outbox.retry.base_interval = x::telem::MILLISECOND;
        this->cfg.outbox.retry.max_interval = x::telem::MILLISECOND;
    }

    void TearDown() override {
        std::error_code ec;
        std::filesystem::remove_all(this->cfg.state_dir, ec);
    }

    /// @returns a client of a Core of cluster that takes status sets through sets.
    [[nodiscard]] std::shared_ptr<synnax::Synnax> client_of(
        const x::uuid::UUID &cluster,
        const std::shared_ptr<SetClient> &sets
    ) const {
        auto client = std::make_shared<synnax::Synnax>(this->cfg.connection);
        client->connectivity = std::make_shared<synnax::connection::Checker>(
            std::make_unique<ClusterCheckClient>(cluster.to_string()),
            x::telem::HOUR,
            std::make_shared<synnax::connection::Versions>("0.0.0")
        );
        client->statuses = synnax::status::Client(nullptr, nullptr, nullptr, sets);
        return client;
    }

    /// @returns a transport that answers each set with the error at its index.
    static std::shared_ptr<SetClient>
    sets_of(const std::vector<x::errors::Error> &errs) {
        return std::make_shared<SetClient>(
            std::vector<::grpc::status::SetByKeyOrNameResponse>(errs.size()),
            errs
        );
    }

    static ::grpc::status::SetByKeyOrNameRequest set_of(const std::string &message) {
        ::grpc::status::SetByKeyOrNameRequest req;
        req.set_key_or_name(message);
        req.set_message(message);
        req.set_variant("info");
        req.set_time(42);
        return req;
    }

    /// @brief fills the outbox with two sets for the cluster of cfg while its Core is
    /// down.
    void fill() {
        auto down = this->cfg;
        down.outbox.retry.base_interval = x::telem::HOUR;
        down.outbox.retry.max_interval = x::telem::HOUR;
        const auto client = this->client_of(
            down.remote_info.cluster_key,
            sets_of({freighter::UNREACHABLE})
        );
        const auto outbox = open_outbox(down, client);
        ASSERT_NE(outbox, nullptr);
        ASSERT_NIL(outbox->set_status(set_of("old 1"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("old 2"), nullptr));
    }
};

/// @brief it should send no call that the outbox holds for another cluster, and warn
/// with the number of calls it deleted.
TEST_F(OpenOutboxClusterTest, DropsCallsOfAnotherCluster) {
    this->fill();
    this->cfg.remote_info.cluster_key = x::uuid::create();
    const auto sets = sets_of({x::errors::NIL, x::errors::NIL, x::errors::NIL});
    const auto outbox = open_outbox(
        this->cfg,
        this->client_of(this->cfg.remote_info.cluster_key, sets)
    );
    ASSERT_NE(outbox, nullptr);
    ASSERT_NIL(outbox->set_status(set_of("new"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto sent = sets->sent();
    ASSERT_EQ(sent.size(), 1) << "first message sent: " << sent.front().message();
    EXPECT_EQ(sent.front().message(), "new");
    const auto health = this->cfg.outbox_lost_alert->get();
    ASSERT_TRUE(health.has_value());
    EXPECT_EQ(health.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.value().message, OUTBOX_LOST_MSG);
    EXPECT_EQ(
        health.value().description,
        "The Driver deleted 2 Arc status sets and range changes of another cluster."
    );
}

/// @brief it should send the calls that the outbox holds for the same cluster, and
/// raise no warning.
TEST_F(OpenOutboxClusterTest, SendsCallsOfTheSameCluster) {
    this->fill();
    const auto sets = sets_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = open_outbox(
        this->cfg,
        this->client_of(this->cfg.remote_info.cluster_key, sets)
    );
    ASSERT_NE(outbox, nullptr);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    EXPECT_EQ(sets->sent().size(), 2);
    EXPECT_FALSE(this->cfg.outbox_lost_alert->get().has_value());
}

/// @brief it should keep its calls when the Core becomes another cluster while the
/// Driver runs.
TEST_F(OpenOutboxClusterTest, HoldsCallsWhileTheCoreIsAnotherCluster) {
    this->cfg.outbox.stuck_after = x::telem::NANOSECOND;
    const auto other = x::uuid::create();
    const auto sets = sets_of({x::errors::NIL});
    const auto outbox = open_outbox(this->cfg, this->client_of(other, sets));
    ASSERT_NE(outbox, nullptr);
    ASSERT_NIL(outbox->set_status(set_of("held"), nullptr));
    ASSERT_EVENTUALLY_TRUE(this->cfg.outbox_alert->get().has_value());
    const auto health = this->cfg.outbox_alert->get().value_or(status::Health{});
    EXPECT_TRUE(health.description.contains(
        "the Core is now cluster " + other.to_string() + ", not " +
        this->cfg.remote_info.cluster_key.to_string()
    )) << health.description;
    EXPECT_TRUE(sets->sent().empty());
    EXPECT_EQ(outbox->size(), 1);
}

/// @brief a Core whose connectivity check answers until it goes silent, and then holds
/// each check until cut.
class SilentCore final : public ::grpc::connectivity::ConnectivityService::Service {
    const std::string cluster;
    std::unique_ptr<::grpc::Server> server;
    std::atomic<bool> ended = false;

public:
    int port = 0;
    std::atomic<bool> silent = false;
    std::atomic<int> held = 0;

    explicit SilentCore(const x::uuid::UUID &cluster): cluster(cluster.to_string()) {
        ::grpc::ServerBuilder builder;
        builder.AddListeningPort(
            "127.0.0.1:0",
            ::grpc::InsecureServerCredentials(),
            &this->port
        );
        builder.RegisterService(this);
        this->server = builder.BuildAndStart();
    }

    ~SilentCore() override { this->cut(); }

    /// @brief ends the checks that the Core holds.
    void cut() {
        this->ended = true;
        this->ended.notify_all();
        this->server->Shutdown(std::chrono::system_clock::now());
    }

    ::grpc::Status Exec(
        ::grpc::ServerContext *,
        const ::grpc::connectivity::CheckRequest *,
        ::grpc::connectivity::CheckResponse *res
    ) override {
        if (this->silent) {
            ++this->held;
            this->ended.wait(false);
        }
        res->set_cluster_key(this->cluster);
        res->set_node_time(x::telem::Timestamp::now().nanoseconds());
        return ::grpc::Status::OK;
    }
};

/// @brief it should close in time during a check that the Core does not answer, once
/// the canceler that also ends its sends cancels, and keep the call.
TEST_F(OpenOutboxClusterTest, ClosesDuringACheckOfASilentCore) {
    SilentCore core(this->cfg.remote_info.cluster_key);
    this->cfg.connection.host = "127.0.0.1";
    this->cfg.connection.port = static_cast<std::uint16_t>(core.port);
    this->cfg.connection.insecure = true;
    this->cfg.connection.canceler = std::make_shared<freighter::Canceler>();
    const auto client = this->cfg.new_client();
    core.silent = true;
    auto outbox = open_outbox(this->cfg, client);
    ASSERT_NE(outbox, nullptr);
    ASSERT_NIL(outbox->set_status(set_of("held"), nullptr));
    ASSERT_EVENTUALLY_GE(core.held.load(), 1);
    auto closing = std::async(std::launch::async, [&] { outbox.reset(); });
    this->cfg.connection.canceler->cancel();
    const auto status = closing.wait_for(std::chrono::seconds(5));
    // Ends a check that the canceler did not end.
    core.cut();
    closing.get();
    EXPECT_EQ(status, std::future_status::ready);
    const auto sets = sets_of({x::errors::NIL});
    const auto next = open_outbox(
        this->cfg,
        this->client_of(this->cfg.remote_info.cluster_key, sets)
    );
    ASSERT_NE(next, nullptr);
    ASSERT_EVENTUALLY_EQ(next->size(), 0);
    ASSERT_EQ(sets->sent().size(), 1);
    EXPECT_EQ(sets->sent().front().message(), "held");
}

class OpenClocksTest : public ::testing::Test {
protected:
    Config cfg;

    void SetUp() override {
        this->cfg.state_dir = std::filesystem::temp_directory_path() /
                              ("rack_clocks_" + x::uuid::create().to_string());
        this->cfg.remote_info.cluster_key = x::uuid::create();
        std::filesystem::create_directories(this->cfg.state_dir / DATA_DIR);
    }

    void TearDown() override {
        std::error_code ec;
        std::filesystem::remove_all(this->cfg.state_dir, ec);
    }

    [[nodiscard]] std::filesystem::path path() const {
        return this->cfg.state_dir / DATA_DIR / bypass::CLOCKS_FILE;
    }
};

/// @brief it should keep the clocks of the cluster in the data directory across opens.
TEST_F(OpenClocksTest, KeepsClocksAcrossOpens) {
    {
        const auto clocks = open_clocks(this->cfg);
        ASSERT_NE(clocks, nullptr);
        synnax::channel::Channel ch;
        ch.key = 2;
        ch.index = 1;
        clocks->set({ch});
        ASSERT_NIL(clocks->save());
    }
    const auto clocks = open_clocks(this->cfg);
    ASSERT_NE(clocks, nullptr);
    ASSERT_EQ(clocks->get({2}).at(2), 1);
}

/// @brief it should open empty clocks when the file is damaged.
TEST_F(OpenClocksTest, OpensEmptyWhenDamaged) {
    {
        std::ofstream out(this->path(), std::ios::binary);
        out << std::string(64, 'x');
    }
    const auto clocks = open_clocks(this->cfg);
    ASSERT_NE(clocks, nullptr);
    ASSERT_TRUE(clocks->get({2}).empty());
}

/// @brief it should return no clocks when the data directory does not exist.
TEST_F(OpenClocksTest, NoDataDirectory) {
    std::filesystem::remove_all(this->cfg.state_dir);
    ASSERT_EQ(open_clocks(this->cfg), nullptr);
}

/// @brief it should return no clocks when the file is not a regular file.
TEST_F(OpenClocksTest, NotARegularFile) {
    std::filesystem::create_directories(this->path());
    ASSERT_EQ(open_clocks(this->cfg), nullptr);
}
}
