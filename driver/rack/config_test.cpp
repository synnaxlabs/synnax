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
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/env/env.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/kv/kv.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/testutil.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/rack/rack.h"
#include "driver/rack/status/status.h"
#include "driver/version/version.h"

namespace driver::rack {
const std::string DIR = (std::filesystem::temp_directory_path() /
                         ("rack-config-test-" + x::uuid::create().to_string()))
                            .string();
const std::string STATE_PATH = DIR + "/state.json";

synnax::Config key_conn(const std::string &key) {
    auto conn = test_client_config();
    conn.api_key = key;
    return conn;
}

/// @brief returns arguments with the state file and the address and login of the test
/// Core, followed by extra.
x::args::Parser core_args(const std::vector<std::string> &extra = {}) {
    const auto conn = test_client_config();
    std::vector<std::string> argv{
        "program",
        "--state-file",
        STATE_PATH,
        "--host",
        conn.host,
        "--port",
        std::to_string(conn.port),
        "--username",
        conn.username,
        "--password",
        conn.password,
        "--insecure",
        "true",
    };
    argv.insert(argv.end(), extra.begin(), extra.end());
    return x::args::Parser(argv);
}

class RackConfigTest : public ::testing::Test {
protected:
    /// @brief points the Driver at the test Core.
    x::args::Parser args = core_args();
    /// @brief sets only the state file, so lower sources set the Core address.
    x::args::Parser state_args{std::vector<std::string>{
        "program",
        "--state-file",
        STATE_PATH,
    }};
    x::breaker::Breaker brk;

    void SetUp() override {
        std::filesystem::create_directories(DIR);
        ASSERT_NIL(Config::clear_persisted_state(args));
    }

    void TearDown() override { std::filesystem::remove_all(DIR); }

    /// @brief writes contents to the config file name in DIR.
    /// @returns the path of the file.
    static std::string
    write_config(const std::string &name, const std::string &contents) {
        const auto path = DIR + "/" + name;
        std::ofstream(path) << contents;
        return path;
    }

    /// @returns args that set only the state file and the config file at path.
    static x::args::Parser file_args(const std::string &path) {
        return x::args::Parser(
            std::vector<std::string>{
                "program",
                "--state-file",
                STATE_PATH,
                "--config",
                path,
            }
        );
    }

    /// @brief saves remote info with the key of a rack that needs enrollment.
    static void save_unenrolled_remote_info(
        const synnax::rack::Key key,
        const std::string &cluster
    ) {
        const auto kv = ASSERT_NIL_P(
            x::kv::JSONFile::open_file({
                .path = STATE_PATH,
                .dir_mode = std::filesystem::perms::owner_all,
                .file_mode = std::filesystem::perms::owner_read |
                             std::filesystem::perms::owner_write,
            })
        );
        ASSERT_NIL(kv->set(
            "remote_info",
            x::json::json{{"rack_key", key}, {"cluster_key", cluster}}.dump()
        ));
    }

    /// @brief saves conn as the connection in the persisted state, as is.
    static void save_raw_conn_params(const std::string &conn) {
        const auto kv = ASSERT_NIL_P(
            x::kv::JSONFile::open_file({
                .path = STATE_PATH,
                .dir_mode = std::filesystem::perms::owner_all,
                .file_mode = std::filesystem::perms::owner_read |
                             std::filesystem::perms::owner_write,
            })
        );
        ASSERT_NIL(kv->set("conn_params", conn));
    }

    /// @brief returns the persisted state with each saved value parsed.
    static x::json::json read_state() {
        std::ifstream file(STATE_PATH);
        auto state = x::json::json::parse(file);
        for (auto &v: state)
            v = x::json::json::parse(v.get<std::string>());
        return state;
    }
};

/// @brief it should enroll a new rack with the default credentials.
TEST_F(RackConfigTest, Default) {
    const auto resolved = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(resolved.connection.port, 9090);
    ASSERT_EQ(resolved.connection.host, "localhost");
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_FALSE(cfg.connection.api_key.empty());
    ASSERT_TRUE(cfg.connection.username.empty());
    ASSERT_TRUE(cfg.connection.password.empty());
    ASSERT_NE(cfg.rack.key, 0);
    ASSERT_NE(cfg.rack.name, "");
}

/// @brief it should log in as its rack only as a standalone Driver with an API key.
TEST_F(RackConfigTest, LogsInAsRackOnlyStandaloneWithAKey) {
    auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_TRUE(cfg.logs_in_as_rack());
    cfg.rack.embedded = true;
    ASSERT_FALSE(cfg.logs_in_as_rack());
    cfg.rack.embedded = false;
    cfg.connection.api_key.clear();
    ASSERT_FALSE(cfg.logs_in_as_rack());
}

/// @brief it should download releases from its Core with the certificates of the
/// connection.
TEST_F(RackConfigTest, UpdateSourceFollowsTheConnection) {
    Config cfg;
    cfg.connection.host = "::1";
    cfg.connection.port = 9091;
    cfg.connection.insecure = true;
    ASSERT_EQ(ASSERT_NIL_P(cfg.update_source()).url, "http://[::1]:9091");
    cfg.connection.insecure = false;
    const auto path = std::filesystem::temp_directory_path() /
                      (x::uuid::create().to_string() + ".pem");
    std::ofstream(path) << "a certificate";
    cfg.connection.ca_cert = path.string();
    const auto source = ASSERT_NIL_P(cfg.update_source());
    ASSERT_EQ(source.url, "https://[::1]:9091");
    ASSERT_EQ(source.tls.certificate_authority, "a certificate");
    std::filesystem::remove(path);
    ASSERT_OCCURRED_AS_P(cfg.update_source(), x::fs::NOT_FOUND);
}

/// @brief it should renew the key that it enrolled, since it saved the key itself.
TEST_F(RackConfigTest, RenewsEnrolledKey) {
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_TRUE(cfg.api_key_persisted);
    const auto reloaded = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_EQ(reloaded.connection.api_key, cfg.connection.api_key);
    ASSERT_TRUE(reloaded.api_key_persisted);
}

/// @brief it should write the version of this Driver to its rack and find a Core of the
/// same train compatible.
TEST_F(RackConfigTest, WritesDriverVersionToRack) {
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    EXPECT_FALSE(cfg.incompatible_core_version.has_value());
    const auto rack = ASSERT_NIL_P(new_test_client().racks.retrieve(cfg.rack.key));
    EXPECT_EQ(rack.version, driver::version::get());
}

/// @brief returns a config of a Driver that started against the test Core.
Config started_config() {
    Config cfg;
    cfg.connection = test_client_config();
    cfg.remote_info.cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(new_test_client().connectivity->check().cluster_key)
    );
    return cfg;
}

/// @brief returns a check of the Core version that always gives the result.
Compatible compatible(const bool result) {
    return [result](const std::string &) { return result; };
}

/// @brief it should find no change when the Driver reaches the Core it started with.
TEST_F(RackConfigTest, CheckCoreFindsTheSameCore) {
    ASSERT_NIL(started_config().check_core(new_test_client(), compatible(true)));
}

/// @brief it should stop the Driver when the Core is now another cluster.
TEST_F(RackConfigTest, CheckCoreFindsAnotherCluster) {
    auto cfg = started_config();
    const auto core_key = cfg.remote_info.cluster_key;
    cfg.remote_info.cluster_key = x::uuid::create();
    const auto err = cfg.check_core(new_test_client(), compatible(true));
    ASSERT_OCCURRED_AS(err, CORE_CHANGED);
    EXPECT_EQ(
        err.data(),
        "the Core is now cluster " + core_key.to_string() + ", not " +
            cfg.remote_info.cluster_key.to_string() +
            ". The Driver stops so that it can start again on the new cluster"
    );
}

/// @brief it should stop the Driver when the Core became compatible after the Driver
/// started against an incompatible one.
TEST_F(RackConfigTest, CheckCoreFindsAnotherVersion) {
    auto cfg = started_config();
    cfg.incompatible_core_version = "99.1.0";
    const auto version = new_test_client().connectivity->check().node_version;
    const auto err = cfg.check_core(new_test_client(), compatible(true));
    ASSERT_OCCURRED_AS(err, CORE_CHANGED);
    EXPECT_EQ(
        err.data(),
        "the Core now runs version " + version +
            ". The Driver stops so that it can start again for this version"
    );
}

/// @brief it should find that the Driver needs an update when the Core moved to
/// another minor after the Driver started against a compatible one.
TEST_F(RackConfigTest, CheckCoreFindsANewMinor) {
    const auto version = new_test_client().connectivity->check().node_version;
    const auto err = started_config().check_core(new_test_client(), compatible(false));
    ASSERT_OCCURRED_AS(err, NEEDS_UPDATE);
    EXPECT_EQ(
        err.data(),
        "Core " + version + " runs another minor than Driver " +
            std::string(driver::version::get()) + "."
    );
}

/// @brief it should find no change when the Driver started against an incompatible
/// Core and the Core is still incompatible.
TEST_F(RackConfigTest, CheckCoreKeepsAnIncompatibleCore) {
    auto cfg = started_config();
    cfg.incompatible_core_version = "99.1.0";
    ASSERT_NIL(cfg.check_core(new_test_client(), compatible(false)));
}

/// @brief it should start only the rack status when the Core runs another minor, and
/// report the mismatch in its heartbeat.
TEST_F(RackConfigTest, IncompatibleCoreRunsOnlyRackStatus) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("mismatch_rack"));
    Config cfg;
    cfg.incompatible_core_version = "99.1.0";
    const auto factory = cfg.new_factory(
        client,
        std::make_shared<x::thread::rt::Manager>()
    );
    x::breaker::Breaker cancel;
    cancel.start();
    auto tasks = factory->configure_initial_tasks(
        std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        ),
        rack,
        cancel
    );
    cancel.stop();
    x::defer::defer stop([&tasks]() {
        for (const auto &[_, tsk]: tasks)
            tsk->stop(false);
    });
    ASSERT_EQ(tasks.size(), 1);
    EXPECT_EQ(tasks[0].first.type, status::TASK_TYPE);
    const auto owner = synnax::rack::resource_id(rack.key);
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        client->statuses.retrieve_by_owner(owner).first.message,
        "Driver " + std::string(driver::version::get()) +
            " cannot work with Core 99.1.0",
        std::chrono::seconds(5),
        std::chrono::milliseconds(50)
    );
    const auto stat = ASSERT_NIL_P(client->statuses.retrieve_by_owner(owner));
    EXPECT_EQ(stat.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        stat.description,
        "Install the Driver release that matches the Core, then restart the Driver."
    );
}

/// @brief it should name the way in the Console only when the Driver can update itself,
/// and why an update failed.
TEST(UpdateAdviceTest, NamesNextStep) {
    const std::string install = "Install the Driver release that matches the Core, "
                                "then restart the Driver.";
    const std::string console = "Right-click the Driver in the Devices toolbar of the "
                                "Console, and select Update or restart.";
    const update::Failure failure{
        .message = "Could not get version 0.64.0 ready",
        .description = "No route to the Core. No task was stopped.",
    };
    const std::string cause = "Could not get version 0.64.0 ready: No route to the "
                              "Core. No task was stopped. ";
    EXPECT_EQ(update_advice(false), install);
    EXPECT_EQ(update_advice(true), console);
    EXPECT_EQ(update_advice(false, failure), cause + install);
    EXPECT_EQ(update_advice(true, failure), cause + console);
}

/// @brief it should add a File Browser to the rack only when the file integration is
/// on.
TEST_F(RackConfigTest, FileBrowserFollowsIntegration) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    for (const bool on: {false, true}) {
        const auto rack = ASSERT_NIL_P(client->racks.create("file_rack"));
        Config cfg;
        if (on) cfg.integrations = {file::INTEGRATION_NAME};
        const auto factory = cfg.new_factory(
            client,
            std::make_shared<x::thread::rt::Manager>()
        );
        x::breaker::Breaker cancel;
        cancel.start();
        auto tasks = factory->configure_initial_tasks(
            std::make_shared<task::MockContext>(
                client,
                ::driver::outbox::testutil::open(client->statuses)
            ),
            rack,
            cancel
        );
        cancel.stop();
        for (const auto &[_, tsk]: tasks)
            tsk->stop(false);
        if (!on) {
            ASSERT_OCCURRED_AS_P(
                rack.tasks.retrieve(file::TASK_NAME),
                x::errors::NOT_FOUND
            );
            continue;
        }
        const auto browser = ASSERT_NIL_P(rack.tasks.retrieve(file::TASK_NAME));
        EXPECT_EQ(browser.type, file::TASK_TYPE);
        EXPECT_TRUE(browser.internal);
    }
}

/// @brief it should load rack key from persisted state file.
TEST_F(RackConfigTest, LoadRackFromPersistedState) {
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    const auto rack_key = cfg.rack.key;
    const auto cfg2 = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_NE(cfg2.rack.key, 0);
    ASSERT_EQ(cfg2.rack.key, rack_key);
}

/// @brief it should create a new rack after clearing persisted state.
TEST_F(RackConfigTest, ClearRackFromPersistedState) {
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_NE(cfg.rack.key, 0);
    ASSERT_NIL(Config::clear_persisted_state(args));
    const auto cfg2 = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_NE(cfg2.rack.key, cfg.rack.key);
}

/// @brief it should save and load connection parameters from persisted state.
TEST_F(RackConfigTest, SaveConnParamsToPersistedState) {
    ASSERT_NIL(
        Config::save_conn_params(
            state_args,
            {
                .host = "dog",
                .port = 450,
                .username = "cat",
                .password = "nip",
            }
        )
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.host, "dog");
    ASSERT_EQ(cfg.connection.port, 450);
    ASSERT_EQ(cfg.connection.username, "cat");
    ASSERT_EQ(cfg.connection.password, "nip");
}

/// @brief it should enroll the saved rack that needs enrollment.
TEST_F(RackConfigTest, EnrollSavedRack) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("abc rack"));
    const auto cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(client.connectivity->check().cluster_key)
    );
    save_unenrolled_remote_info(rack.key, cluster_key.to_string());
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_EQ(cfg.rack.key, rack.key);
    ASSERT_EQ(cfg.rack.name, "abc rack");
    ASSERT_EQ(cfg.remote_info.cluster_key, cluster_key);
    const auto state = read_state();
    ASSERT_FALSE(state["remote_info"].contains("rack_key"));
    ASSERT_FALSE(state["conn_params"].contains("username"));
    ASSERT_FALSE(state["conn_params"].contains("password"));
    ASSERT_EQ(state["conn_params"]["api_key"], cfg.connection.api_key);
}

/// @brief it should enroll a new rack when the saved one was deleted.
TEST_F(RackConfigTest, EnrollReplacesADeletedRack) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("deleted rack"));
    const auto cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(client.connectivity->check().cluster_key)
    );
    ASSERT_NIL(client.racks.del(rack.key));
    save_unenrolled_remote_info(rack.key, cluster_key.to_string());
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_NE(cfg.rack.key, 0);
    ASSERT_NE(cfg.rack.key, rack.key);
    ASSERT_NIL_P(client.racks.retrieve(cfg.rack.key));
}

/// @brief it should log in as the saved rack that needs enrollment, so the Driver keeps
/// the rack after an upgrade.
TEST_F(RackConfigTest, LoginKeepsSavedRack) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("upgraded rack"));
    const auto cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(client.connectivity->check().cluster_key)
    );
    save_unenrolled_remote_info(rack.key, cluster_key.to_string());
    const auto cfg = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_EQ(cfg.rack.key, rack.key);
    const auto loaded = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_EQ(loaded.rack.key, rack.key);
    const auto state = read_state();
    ASSERT_EQ(state["remote_info"]["cluster_key"], cluster_key.to_string());
    ASSERT_FALSE(state["conn_params"].contains("password"));
}

/// @brief it should log in as the rack that the saved API key logs in as, so a second
/// login keeps the rack.
TEST_F(RackConfigTest, LoginKeepsEnrolledRack) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_EQ(second.rack.key, first.rack.key);
    ASSERT_NE(second.connection.api_key, first.connection.api_key);
    const auto loaded = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_EQ(loaded.rack.key, first.rack.key);
}

/// @brief it should log in as the rack of the saved API key when the saved state has no
/// cluster key.
TEST_F(RackConfigTest, LoginKeepsEnrolledRackWithoutClusterKey) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_NIL(Config::save_remote_info(args, RemoteInfo{}));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_EQ(second.rack.key, first.rack.key);
}

/// @brief it should not send the saved API key to a Core at another address.
TEST_F(RackConfigTest, LoginSkipsSavedKeyAtOtherAddress) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    auto other = key_conn(first.connection.api_key);
    other.port = 1;
    ASSERT_NIL(Config::save_api_key(args, other));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_NE(second.rack.key, first.rack.key);
}

/// @brief it should not send the saved API key without TLS when it was saved with TLS.
TEST_F(RackConfigTest, LoginSkipsSavedKeyWithoutTLS) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    auto tls = key_conn(first.connection.api_key);
    tls.insecure = false;
    ASSERT_NIL(Config::save_api_key(args, tls));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_NE(second.rack.key, first.rack.key);
}

/// @brief it should not send the saved API key without TLS when it was saved with a CA
/// certificate.
TEST_F(RackConfigTest, LoginSkipsSavedKeyWithCACert) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    auto saved = key_conn(first.connection.api_key);
    saved.insecure.reset();
    saved.ca_cert = "/etc/synnax/ca.pem";
    ASSERT_NIL(Config::save_api_key(args, saved));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_NE(second.rack.key, first.rack.key);
}

/// @brief it should keep the saved rack when SYNNAX_CLIENT_CA_CERT is set and both the
/// saved and the new connection set insecure.
TEST_F(RackConfigTest, LoginIgnoresClientCACertWhenInsecureIsSet) {
    const auto conn = test_client_config();
    const auto first = ASSERT_NIL_P(Config::log_in(args, conn));
    x::env::set("SYNNAX_CLIENT_CA_CERT", "/etc/synnax/ca.pem");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_CLIENT_CA_CERT"); });
    const auto second = ASSERT_NIL_P(Config::log_in(args, conn));
    ASSERT_EQ(second.rack.key, first.rack.key);
}

/// @brief it should create a new rack when the Core rejects the saved API key.
TEST_F(RackConfigTest, LoginCreatesRackWhenSavedKeyRevoked) {
    const auto first = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    const auto client = new_test_client();
    const auto keys = ASSERT_NIL_P(
        client.api_keys.retrieve({{"rack", std::to_string(first.rack.key)}})
    );
    std::vector<synnax::auth::apikey::Key> key_ids;
    for (const auto &k: keys)
        key_ids.push_back(k.key);
    ASSERT_NIL(client.api_keys.del(key_ids));
    const auto second = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_NE(second.rack.key, 0);
    ASSERT_NE(second.rack.key, first.rack.key);
}

/// @brief it should enroll the saved rack when the saved API key logs in as a user.
TEST_F(RackConfigTest, LoginKeepsSavedRackWithUserKey) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("user key rack"));
    const auto user_key = ASSERT_NIL_P(client.api_keys.create("user key"));
    const auto cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(client.connectivity->check().cluster_key)
    );
    save_unenrolled_remote_info(rack.key, cluster_key.to_string());
    ASSERT_NIL(Config::save_api_key(args, key_conn(user_key.token)));
    const auto cfg = ASSERT_NIL_P(Config::log_in(args, test_client_config()));
    ASSERT_EQ(cfg.rack.key, rack.key);
}

/// @brief it should keep the saved rack and the password when the caller cannot create
/// an API key for the rack.
TEST_F(RackConfigTest, EnrollKeepsSavedRackWhenKeyDenied) {
    const auto client = new_test_client();
    const auto caller = ASSERT_NIL_P(client.racks.create("caller rack"));
    const auto caller_key = ASSERT_NIL_P(
        client.api_keys.create("test", {"rack", std::to_string(caller.key)})
    );
    const auto saved = ASSERT_NIL_P(client.racks.create("saved rack"));
    const auto cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(client.connectivity->check().cluster_key)
    );
    auto conn = test_client_config();
    conn.api_key = caller_key.token;
    Config cfg{
        .remote_info = {.rack_key = saved.key, .cluster_key = cluster_key},
        .connection = conn,
    };
    ASSERT_OCCURRED_AS(cfg.enroll(), synnax::auth::ERR_ACCESS_DENIED);
    ASSERT_EQ(cfg.rack.key, saved.key);
    ASSERT_EQ(cfg.connection.password, conn.password);
    ASSERT_NIL_P(client.racks.retrieve(saved.key));
}

/// @brief it should create the rack of an enrollment with the canceler that a stop
/// cancels last, so the cancel of the other calls does not cut it.
TEST_F(RackConfigTest, EnrollCreatesWithTheClosingCanceler) {
    Config cfg;
    cfg.cancelers = {
        .calls = std::make_shared<freighter::Canceler>(),
        .closing = std::make_shared<freighter::Canceler>(),
    };
    cfg.connection = test_client_config();
    cfg.connection.canceler = cfg.cancelers.calls;
    cfg.cancelers.closing->cancel();
    ASSERT_OCCURRED_AS(cfg.enroll(), x::errors::CANCELLED);
    ASSERT_EQ(cfg.rack.key, 0);
}

/// @brief it should keep a saved rack key until the rack is enrolled.
TEST_F(RackConfigTest, RemoteInfoKeepsUnenrolledRackKey) {
    const RemoteInfo info{.rack_key = 12};
    ASSERT_EQ(info.to_json()["rack_key"], 12);
    ASSERT_FALSE(RemoteInfo{}.to_json().contains("rack_key"));
}

/// @brief it should enroll a new rack when the saved cluster key does not match.
TEST_F(RackConfigTest, RecreateOnClusterKeyMismatch) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("abc rack"));
    save_unenrolled_remote_info(rack.key, "00000000-0000-0000-0000-000000000001");
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_NE(cfg.rack.key, rack.key);
    ASSERT_NE(
        cfg.remote_info.cluster_key,
        ASSERT_NIL_P(x::uuid::UUID::parse("00000000-0000-0000-0000-000000000001"))
    );
}

/// @brief it should save the address used for enrollment with its API key.
TEST_F(RackConfigTest, APIKeyKeepsEnrollmentAddress) {
    ASSERT_NIL(
        Config::save_conn_params(
            state_args,
            {.host = "dog", .port = 450, .username = "cat", .password = "nip"}
        )
    );
    auto conn = key_conn("syk_saved");
    conn.host = "fish";
    conn.port = 451;
    ASSERT_NIL(Config::save_api_key(state_args, conn));
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.host, "fish");
    ASSERT_EQ(cfg.connection.port, 451);
    ASSERT_EQ(cfg.connection.api_key, "syk_saved");
}

/// @brief it should renew only a key that came from the persisted state.
TEST_F(RackConfigTest, RenewsOnlyPersistedKey) {
    ASSERT_NIL(Config::save_api_key(args, key_conn("syk_saved")));
    const auto saved = ASSERT_NIL_P(Config::resolve(args, brk));
    EXPECT_EQ(saved.connection.api_key, "syk_saved");
    EXPECT_TRUE(saved.api_key_persisted);
    auto flagged = x::args::Parser(
        std::vector<
            std::string>{"program", "--state-file", STATE_PATH, "--api-key", "syk_flag"}
    );
    const auto from_flag = ASSERT_NIL_P(Config::resolve(flagged, brk));
    EXPECT_EQ(from_flag.connection.api_key, "syk_flag");
    EXPECT_FALSE(from_flag.api_key_persisted);
}

/// @brief it should run as the rack its API key logs in as.
TEST_F(RackConfigTest, LoadRackFromAPIKey) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("key rack"));
    const auto key = ASSERT_NIL_P(
        client.api_keys.create("test", {"rack", std::to_string(rack.key)})
    );
    ASSERT_NIL(Config::save_api_key(args, key_conn(key.token)));
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    ASSERT_EQ(cfg.rack.key, rack.key);
    ASSERT_EQ(cfg.connection.api_key, key.token);
}

/// @brief it should replace the integrations and version of the rack it loads, and keep
/// the other fields of the rack.
TEST_F(RackConfigTest, LoadSetsRackIntegrationsAndVersion) {
    const auto client = new_test_client();
    auto rack = synnax::rack::Rack{.name = "stale rack", .integrations = {"stale"}};
    ASSERT_NIL(client.racks.create(rack));
    const auto key = ASSERT_NIL_P(
        client.api_keys.create("test", {"rack", std::to_string(rack.key)})
    );
    ASSERT_NIL(Config::save_api_key(args, key_conn(key.token)));
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    const auto got = ASSERT_NIL_P(client.racks.retrieve(rack.key));
    EXPECT_EQ(got.name, "stale rack");
    EXPECT_EQ(got.version, driver::version::get());
    EXPECT_EQ(got.integrations, cfg.rack.integrations);
    EXPECT_EQ(std::ranges::find(got.integrations, "stale"), got.integrations.end());
}

/// @brief it should refuse an API key that logs in as a user.
TEST_F(RackConfigTest, RejectUserAPIKey) {
    const auto client = new_test_client();
    const auto key = ASSERT_NIL_P(client.api_keys.create("test"));
    ASSERT_NIL(Config::save_api_key(args, key_conn(key.token)));
    ASSERT_OCCURRED_AS_P(Config::load(args, brk), x::errors::VALIDATION);
}

/// @brief it should default a missing username when only a password is set.
TEST_F(RackConfigTest, PasswordOnly) {
    x::env::set("SYNNAX_DRIVER_PASSWORD", "envpass");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_PASSWORD"); });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.username, "synnax");
    ASSERT_EQ(cfg.connection.password, "envpass");
}

/// @brief it should fail to load without an API key or a password, and name each way to
/// set the password.
TEST_F(RackConfigTest, LoadWithoutCredentials) {
    x::env::set("SYNNAX_DRIVER_USERNAME", "envuser");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_USERNAME"); });
    const auto [cfg, err] = Config::load(state_args, brk);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    for (const auto *way:
         {"--password", "SYNNAX_DRIVER_PASSWORD", "connection.password", "login"})
        EXPECT_NE(err.data().find(way), std::string::npos) << way;
    EXPECT_EQ(cfg.connection.username, "envuser");
}

/// @brief it should prefer a saved API key over a username and password.
TEST_F(RackConfigTest, APIKeyWinsOverPassword) {
    ASSERT_NIL(Config::save_api_key(args, key_conn("syk_saved")));
    x::args::Parser password_args(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--username",
            "arguser",
            "--password",
            "argpass"
        }
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(password_args, brk));
    ASSERT_EQ(cfg.connection.api_key, "syk_saved");
    ASSERT_TRUE(cfg.connection.username.empty());
    ASSERT_TRUE(cfg.connection.password.empty());
}

/// @brief it should refuse a state file that is a symbolic link.
TEST_F(RackConfigTest, RefuseSymlinkStateFile) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows has no O_NOFOLLOW";
#endif
    const std::string target = DIR + "/target.json";
    std::ofstream(target) << "{}";
    std::filesystem::remove(STATE_PATH);
    std::filesystem::create_symlink(target, STATE_PATH);
    x::defer::defer cleanup([&] {
        std::filesystem::remove(STATE_PATH);
        std::filesystem::remove(target);
    });
    ASSERT_OCCURRED_AS(Config::save_api_key(args, key_conn("syk_saved")), STATE_ERROR);
    ASSERT_OCCURRED_AS(Config::save_conn_params(args, {}), STATE_ERROR);
    ASSERT_OCCURRED_AS(Config::save_remote_info(args, {}), STATE_ERROR);
    ASSERT_OCCURRED_AS(Config::secure_persisted_state(args), STATE_ERROR);
}

/// @brief it should secure the persisted state without creating a missing state file.
TEST_F(RackConfigTest, SecureMissingStateFile) {
    std::filesystem::remove(STATE_PATH);
    ASSERT_NIL(Config::secure_persisted_state(args));
    ASSERT_FALSE(std::filesystem::exists(STATE_PATH));
}

/// @brief it should keep the persisted state file readable only by its owner.
TEST_F(RackConfigTest, StateFileOwnerOnly) {
#ifdef _WIN32
    GTEST_SKIP() << "Windows files have no POSIX mode";
#endif
    ASSERT_NIL(Config::save_api_key(args, key_conn("syk_saved")));
    ASSERT_EQ(
        std::filesystem::status(STATE_PATH).permissions() & std::filesystem::perms::all,
        std::filesystem::perms::owner_read | std::filesystem::perms::owner_write
    );
}

/// @brief it should load default timing configuration.
TEST_F(RackConfigTest, DefaultTimingConfig) {
    const auto cfg = ASSERT_NIL_P(Config::load(args, brk));
    // Assert default timing values
    ASSERT_TRUE(cfg.timing.correct_skew); // Assuming the default is true
}

/// @brief it should load timing configuration from config file.
TEST_F(RackConfigTest, LoadTimingConfigFromFile) {
    // Create a temporary config file with timing settings
    const auto config_path = write_config("config.json", R"({
        "timing": {
            "correct_skew": false
        }
    })");

    // Set up args with config file
    auto config_args = core_args({"--config", config_path});

    // Load config and verify timing settings
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, brk));
    ASSERT_FALSE(cfg.timing.correct_skew); // Verify the loaded value

    // Clean up
    std::remove(config_path.c_str());
}

/// @brief it should load the Arc calculation reload delay from the config file.
TEST_F(RackConfigTest, LoadArcConfigFromFile) {
    const auto config_path = write_config(
        "arc-config.json",
        R"({"arc": {"calculation_reload_delay": 0.5}})"
    );
    auto config_args = core_args({"--config", config_path});
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, brk));
    ASSERT_EQ(cfg.arc.calculation_reload_delay, 500 * x::telem::MILLISECOND);
}

/// @brief it should fail on a value in the config file that is no integration.
TEST_F(RackConfigTest, RejectUnknownIntegrationInConfigFile) {
    const auto config_path = write_config(
        "integrations-config.json",
        R"({"integrations": ["http", "nope"]})"
    );
    auto config_args = core_args({"--config", config_path});
    const auto err = Config::load(config_args, brk).second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("nope"), std::string::npos);
    EXPECT_NE(err.data().find("is not an integration"), std::string::npos);
}

/// @brief it should ignore an integration in the config file that this build does not
/// run.
TEST_F(RackConfigTest, IgnoreUnbuiltIntegrationInConfigFile) {
    const auto config_path = write_config(
        "unbuilt-config.json",
        R"({"integrations": ["http", "kafka"]})"
    );
    auto config_args = core_args({"--config", config_path});
    driver::common::WarningSink warnings;
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, brk));
    EXPECT_EQ(cfg.integrations, std::vector<std::string>{"http"});
    EXPECT_EQ(warnings.count("ignoring the kafka integration"), 1);
}

/// @brief it should not warn again about an ignored integration when it reloads the
/// config file on a startup retry.
TEST_F(RackConfigTest, IgnoreUnbuiltIntegrationWarnsOnce) {
    const auto config_path = write_config(
        "unbuilt-retry-config.json",
        R"({"integrations": ["http", "kafka"]})"
    );
    auto config_args = core_args({"--config", config_path});
    x::breaker::Breaker retried(
        x::breaker::Config{.base_interval = x::telem::TimeSpan(0)}
    );
    retried.start();
    x::defer::defer stop([&] { retried.stop(); });
    ASSERT_TRUE(retried.wait());
    driver::common::WarningSink warnings;
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, retried));
    EXPECT_EQ(cfg.integrations, std::vector<std::string>{"http"});
    EXPECT_EQ(warnings.count("ignoring the kafka integration"), 0);
}

/// @brief it should load task manager configuration from config file.
TEST_F(RackConfigTest, LoadManagerConfigFromFile) {
    const auto config_path = write_config(
        "manager-config.json",
        R"({"manager": {"worker_count": 8, "op_timeout": 15}})"
    );
    auto config_args = core_args({"--config", config_path});
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, brk));
    ASSERT_EQ(cfg.manager.worker_count, 8);
    ASSERT_EQ(cfg.manager.op_timeout, 15 * x::telem::SECOND);
}

/// @brief it should read manager durations as text or as numbers of seconds.
TEST_F(RackConfigTest, LoadManagerDurationsAsTextOrSeconds) {
    const auto config_path = write_config(
        "duration-config.json",
        R"({"manager": {"op_timeout": "1m 30s", "poll_interval": 0.5}})"
    );
    x::env::set("SYNNAX_DRIVER_SHUTDOWN_TIMEOUT", "2m");
    x::defer::defer cleanup([&] {
        std::remove(config_path.c_str());
        x::env::unset("SYNNAX_DRIVER_SHUTDOWN_TIMEOUT");
    });
    auto config_args = core_args({"--config", config_path});
    auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.manager.op_timeout, 90 * x::telem::SECOND);
    ASSERT_EQ(cfg.manager.poll_interval, 500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.manager.shutdown_timeout, 2 * x::telem::MINUTE);
    auto override_args = core_args(
        {"--config", config_path, "--op-timeout", "45", "--poll-interval", "250ms"}
    );
    cfg = ASSERT_NIL_P(Config::resolve(override_args, brk));
    ASSERT_EQ(cfg.manager.op_timeout, 45 * x::telem::SECOND);
    ASSERT_EQ(cfg.manager.poll_interval, 250 * x::telem::MILLISECOND);
}

/// @brief it should reject a manager duration that is neither text nor a number.
TEST_F(RackConfigTest, RejectInvalidManagerDuration) {
    x::env::set("SYNNAX_DRIVER_OP_TIMEOUT", "soon");
    x::defer::defer cleanup([] { x::env::unset("SYNNAX_DRIVER_OP_TIMEOUT"); });
    ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
}

/// @brief it should use the outbox defaults when no source sets them.
TEST_F(RackConfigTest, OutboxConfigDefaults) {
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    const outbox::Config def;
    ASSERT_EQ(cfg.outbox.max_bytes, std::uint64_t{64} * 1024 * 1024);
    ASSERT_EQ(cfg.outbox.max_calls, def.max_calls);
    ASSERT_EQ(cfg.outbox.max_open_ranges, def.max_open_ranges);
    ASSERT_EQ(cfg.outbox.max_ends_when_full, def.max_ends_when_full);
    ASSERT_EQ(cfg.outbox.max_payload, def.max_payload);
    ASSERT_EQ(cfg.outbox.compact_share, def.compact_share);
    ASSERT_EQ(cfg.outbox.segment_calls, def.segment_calls);
    ASSERT_EQ(cfg.outbox.send_timeout, def.send_timeout);
    ASSERT_EQ(cfg.outbox.retry.base_interval, def.retry.base_interval);
    ASSERT_EQ(cfg.outbox.retry.max_interval, def.retry.max_interval);
    ASSERT_EQ(cfg.outbox.sync_interval, def.sync_interval);
    ASSERT_EQ(cfg.outbox.stuck_after, def.stuck_after);
}

/// @brief it should load the spool settings from the outage section of the config
/// file.
TEST_F(RackConfigTest, LoadSpoolConfigFromFile) {
    const auto config_path = write_config("spool-config.json", R"({"outage": {
        "spool_size": "2GB",
        "spool_min_free": "500MB",
        "spool_segment_size": "100MB",
        "spool_sync_size": "8MB",
        "spool_sync_interval": "500ms",
        "spool_commit_size": "1MB"
    }})");
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.spool.cap, 2ULL * 1000 * 1000 * 1000);
    ASSERT_EQ(cfg.spool.min_free, 500ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.segment_bytes, 100ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.sync_bytes, 8ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.sync_interval, 500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.spool_commit_size, 1000ULL * 1000);
}

/// @brief it should load the spool settings from environment variables.
TEST_F(RackConfigTest, LoadSpoolConfigFromEnvironmentVariables) {
    const std::vector<std::pair<std::string, std::string>> vars{
        {"SYNNAX_DRIVER_SPOOL_SIZE", "2GB"},
        {"SYNNAX_DRIVER_SPOOL_MIN_FREE", "500MB"},
        {"SYNNAX_DRIVER_SPOOL_SEGMENT_SIZE", "100MB"},
        {"SYNNAX_DRIVER_SPOOL_SYNC_SIZE", "8MB"},
        {"SYNNAX_DRIVER_SPOOL_SYNC_INTERVAL", "500ms"},
        {"SYNNAX_DRIVER_SPOOL_COMMIT_SIZE", "1MB"},
    };
    for (const auto &[name, value]: vars)
        x::env::set(name, value);
    x::defer::defer unset_env([&] {
        for (const auto &[name, _]: vars)
            x::env::unset(name);
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.spool.cap, 2ULL * 1000 * 1000 * 1000);
    ASSERT_EQ(cfg.spool.min_free, 500ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.segment_bytes, 100ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.sync_bytes, 8ULL * 1000 * 1000);
    ASSERT_EQ(cfg.spool.sync_interval, 500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.spool_commit_size, 1000ULL * 1000);
}

/// @brief it should report the frames the drainer lost and the segments the spool set
/// aside.
TEST(SpoolLostTest, DescribesLossesAndSetAsideSegments) {
    const auto health = spool_lost(
        "/data/spool",
        {.frames = 3, .segments = 1, .deleted_samples = 5},
        {{.path = "/data/spool/4.seg.bad",
          .cause = x::errors::Error(spool::CORRUPT, "frame is not valid")}},
        0
    );
    EXPECT_EQ(health.message, "Set aside 1 spool segments");
    EXPECT_EQ(
        health.description,
        "The Core refused 3 spooled frames, most often because it had stored data at "
        "their times. The Driver deleted 1 spool segments of another cluster. The "
        "Driver dropped 5 spooled samples of channels that were deleted from the Core. "
        "The Driver kept the segments that failed their checks in /data/spool: "
        "4.seg.bad: frame is not valid."
    );
}

/// @brief it should keep the bytes that the spool cut from damaged segments in the
/// warning of a later loss, which replaces the warning of the cut.
TEST(SpoolLostTest, KeepsTheCutBytes) {
    const auto health = spool_lost("/data/spool", {.frames = 2}, {}, 40);
    EXPECT_EQ(health.message, "Dropped spooled frames");
    EXPECT_EQ(
        health.description,
        "The Core refused 2 spooled frames, most often because it had stored data at "
        "their times. " +
            spool_cut("/data/spool", 40).description
    );
}

/// @brief it should load the outbox settings from the outage section of the config
/// file.
TEST_F(RackConfigTest, LoadOutboxConfigFromFile) {
    const auto config_path = write_config("outbox-config.json", R"({"outage": {
        "outbox_size": "1MiB",
        "outbox_max_calls": 500,
        "outbox_max_payload": 1024,
        "outbox_compact_share": 0.5,
        "outbox_segment_calls": 50,
        "outbox_send_timeout": 3,
        "outbox_retry_interval": 0.5,
        "outbox_max_retry_interval": 30,
        "outbox_sync_interval": 2,
        "outbox_stuck_after": "1m"
    }})");
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.outbox.max_bytes, 1048576);
    ASSERT_EQ(cfg.outbox.max_calls, 500);
    ASSERT_EQ(cfg.outbox.max_payload, 1024);
    ASSERT_EQ(cfg.outbox.compact_share, 0.5);
    ASSERT_EQ(cfg.outbox.segment_calls, 50);
    ASSERT_EQ(cfg.outbox.send_timeout, 3 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.retry.base_interval, 500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.outbox.retry.max_interval, 30 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.sync_interval, 2 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.stuck_after, x::telem::MINUTE);
}

/// @brief it should load the outbox settings from environment variables.
TEST_F(RackConfigTest, LoadOutboxConfigFromEnvironmentVariables) {
    const std::vector<std::pair<std::string, std::string>> vars = {
        {"SYNNAX_DRIVER_OUTBOX_SIZE", "2097152"},
        {"SYNNAX_DRIVER_OUTBOX_MAX_CALLS", "300"},
        {"SYNNAX_DRIVER_OUTBOX_MAX_OPEN_RANGES", "40"},
        {"SYNNAX_DRIVER_OUTBOX_MAX_ENDS_WHEN_FULL", "50"},
        {"SYNNAX_DRIVER_OUTBOX_MAX_PAYLOAD", "2KiB"},
        {"SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "0.1"},
        {"SYNNAX_DRIVER_OUTBOX_SEGMENT_CALLS", "20"},
        {"SYNNAX_DRIVER_OUTBOX_SEND_TIMEOUT", "4"},
        {"SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL", "2"},
        {"SYNNAX_DRIVER_OUTBOX_MAX_RETRY_INTERVAL", "120"},
        {"SYNNAX_DRIVER_OUTBOX_SYNC_INTERVAL", "3"},
        {"SYNNAX_DRIVER_OUTBOX_STUCK_AFTER", "1m 30s"},
    };
    for (const auto &[k, v]: vars)
        x::env::set(k, v);
    x::defer::defer unset_env([&] {
        for (const auto &[k, _]: vars)
            x::env::unset(k);
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.outbox.max_bytes, 2097152);
    ASSERT_EQ(cfg.outbox.max_calls, 300);
    ASSERT_EQ(cfg.outbox.max_open_ranges, 40);
    ASSERT_EQ(cfg.outbox.max_ends_when_full, 50);
    ASSERT_EQ(cfg.outbox.max_payload, 2048);
    ASSERT_EQ(cfg.outbox.compact_share, 0.1);
    ASSERT_EQ(cfg.outbox.segment_calls, 20);
    ASSERT_EQ(cfg.outbox.send_timeout, 4 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.retry.base_interval, 2 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.retry.max_interval, 2 * x::telem::MINUTE);
    ASSERT_EQ(cfg.outbox.sync_interval, 3 * x::telem::SECOND);
    ASSERT_EQ(cfg.outbox.stuck_after, 90 * x::telem::SECOND);
}

/// @brief it should take a compact share between 0 and 1.
TEST_F(RackConfigTest, TakesCompactShareInRange) {
    x::env::set("SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "0.25");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE");
    });
    ASSERT_EQ(ASSERT_NIL_P(Config::resolve(args, brk)).outbox.compact_share, 0.25);
}

/// @brief it should refuse a compact share of 0, 1, or outside them, a payload past the
/// journal limit, and a size that is not a size or not greater than 0.
TEST_F(RackConfigTest, RefuseOutOfRangeOutboxSettings) {
    for (const auto &[name, value]: std::vector<std::pair<std::string, std::string>>{
             {"SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "0"},
             {"SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "1"},
             {"SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "-0.5"},
             {"SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "1.5"},
             {"SYNNAX_DRIVER_OUTBOX_MAX_PAYLOAD", "67108865"},
             {"SYNNAX_DRIVER_OUTBOX_MAX_PAYLOAD", "65MiB"},
             {"SYNNAX_DRIVER_OUTBOX_SIZE", "64XB"},
             {"SYNNAX_DRIVER_OUTBOX_SIZE", "0"},
         }) {
        x::env::set(name, value);
        ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
        x::env::unset(name);
    }
}

/// @brief it should refuse a duration too large for a TimeSpan, or not a number, and
/// keep the default.
TEST_F(RackConfigTest, RefuseOutOfRangeOutboxDurations) {
    for (const auto *value: {"1e12", "nan", "inf", "5 parsecs"}) {
        x::env::set("SYNNAX_DRIVER_OUTBOX_SEND_TIMEOUT", value);
        ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
        x::env::unset("SYNNAX_DRIVER_OUTBOX_SEND_TIMEOUT");
    }
    x::env::set("SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE", "nan");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_OUTBOX_COMPACT_SHARE");
    });
    ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
}

/// @brief it should refuse a retry interval above the largest one, and a payload above
/// the outbox size.
TEST_F(RackConfigTest, RefuseConflictingOutboxSettings) {
    for (const auto &vars:
         std::vector<std::vector<std::pair<std::string, std::string>>>{
             {{"SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL", "10"},
              {"SYNNAX_DRIVER_OUTBOX_MAX_RETRY_INTERVAL", "5"}},
             {{"SYNNAX_DRIVER_OUTBOX_SIZE", "1024"},
              {"SYNNAX_DRIVER_OUTBOX_MAX_PAYLOAD", "2048"}},
         }) {
        for (const auto &[k, v]: vars)
            x::env::set(k, v);
        ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
        for (const auto &[k, _]: vars)
            x::env::unset(k);
    }
}

/// @brief it should check the outbox settings against each other only after the
/// environment overrides the config file.
TEST_F(RackConfigTest, ChecksOutboxSettingsAfterEnvironment) {
    const auto config_path = write_config(
        "outbox-retry-config.json",
        R"({"outage": {"outbox_max_retry_interval": 0.5}})"
    );
    x::env::set("SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL", "0.25");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL");
    });
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.outbox.retry.base_interval, 250 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.outbox.retry.max_interval, 500 * x::telem::MILLISECOND);
}

/// @brief it should load the most status keys from the environment, and default to
/// DEFAULT_MAX_KEYS.
TEST_F(RackConfigTest, LoadStatusKeysFromEnvironmentVariables) {
    ASSERT_EQ(
        ASSERT_NIL_P(Config::resolve(args, brk)).status_keys,
        arc::status::DEFAULT_MAX_KEYS
    );
    x::env::set("SYNNAX_DRIVER_OUTBOX_STATUS_KEYS", "7");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_OUTBOX_STATUS_KEYS");
    });
    ASSERT_EQ(ASSERT_NIL_P(Config::resolve(args, brk)).status_keys, 7);
}

/// @brief it should refuse an outbox setting that is not greater than 0.
TEST_F(RackConfigTest, RefuseNonPositiveOutboxSetting) {
    x::env::set("SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL", "0");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_OUTBOX_RETRY_INTERVAL");
    });
    ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
}

/// @brief it should load the API key renewal settings from the config file.
TEST_F(RackConfigTest, LoadKeyRenewalFromFile) {
    const auto config_path = write_config("renewal-config.json", R"({"api_key": {
        "renew_lead": 0.5,
        "renew_retry_base_interval": "3s",
        "renew_retry_max_interval": "30s"
    }})");
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.key_renewal.renew_lead, 0.5);
    ASSERT_EQ(cfg.key_renewal.retry_base_interval, 3 * x::telem::SECOND);
    ASSERT_EQ(cfg.key_renewal.retry_max_interval, 30 * x::telem::SECOND);
}

/// @brief it should load the API key renewal settings from environment variables.
TEST_F(RackConfigTest, LoadKeyRenewalFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_RENEW_LEAD", "0.5");
    x::env::set("SYNNAX_DRIVER_RENEW_RETRY_BASE_INTERVAL", "3s");
    x::env::set("SYNNAX_DRIVER_RENEW_RETRY_MAX_INTERVAL", "30s");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_RENEW_LEAD");
        x::env::unset("SYNNAX_DRIVER_RENEW_RETRY_BASE_INTERVAL");
        x::env::unset("SYNNAX_DRIVER_RENEW_RETRY_MAX_INTERVAL");
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.key_renewal.renew_lead, 0.5);
    ASSERT_EQ(cfg.key_renewal.retry_base_interval, 3 * x::telem::SECOND);
    ASSERT_EQ(cfg.key_renewal.retry_max_interval, 30 * x::telem::SECOND);
}

/// @brief it should reject a renewal lead that is not a fraction from the environment.
TEST_F(RackConfigTest, RejectsNaNKeyRenewalLeadFromEnvironment) {
    x::env::set("SYNNAX_DRIVER_RENEW_LEAD", "nan");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_RENEW_LEAD"); });
    const auto [cfg, err] = Config::resolve(args, brk);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("renew_lead"), std::string::npos);
}

/// @brief it should use the default outage config when no source sets it.
TEST_F(RackConfigTest, OutageConfigDefaults) {
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.outage.queue_size, size_t{256} * 1024 * 1024);
    ASSERT_EQ(cfg.outage.drain_timeout, 5 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.drop_report_interval, 5 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.reopen_interval, x::telem::SECOND);
    ASSERT_EQ(cfg.outage.max_reopen_interval, x::telem::MINUTE);
    ASSERT_EQ(cfg.outage.spill_size, size_t{64} * 1024 * 1024);
}

/// @brief it should load the outage config from the config file.
TEST_F(RackConfigTest, LoadOutageConfigFromFile) {
    const auto config_path = write_config("outage-config.json", R"({"outage": {
        "queue_size": 1048576,
        "drain_timeout": 2.5,
        "drop_report_interval": 3,
        "reopen_interval": 0.5,
        "max_reopen_interval": 30,
        "spill_size": 1048576
    }})");
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.outage.queue_size, 1048576);
    ASSERT_EQ(cfg.outage.drain_timeout, 2500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.outage.drop_report_interval, 3 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.reopen_interval, 500 * x::telem::MILLISECOND);
    ASSERT_EQ(cfg.outage.max_reopen_interval, 30 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.spill_size, 1048576);
}

/// @brief it should reject an outage interval of 0, which would spin the forwarders.
TEST_F(RackConfigTest, RejectsAZeroOutageInterval) {
    const auto config_path = write_config(
        "outage-zero.json",
        R"({"outage": {"reopen_interval": 0}})"
    );
    auto config_args = file_args(config_path);
    const auto [cfg, err] = Config::resolve(config_args, brk);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("reopen_interval"), std::string::npos);
    EXPECT_EQ(cfg.outage.reopen_interval, x::telem::SECOND);
}

/// @brief it should load the outage config from environment variables.
TEST_F(RackConfigTest, LoadOutageConfigFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_QUEUE_SIZE", "2097152");
    x::env::set("SYNNAX_DRIVER_DRAIN_TIMEOUT", "10");
    x::env::set("SYNNAX_DRIVER_DROP_REPORT_INTERVAL", "2");
    x::env::set("SYNNAX_DRIVER_REOPEN_INTERVAL", "4");
    x::env::set("SYNNAX_DRIVER_MAX_REOPEN_INTERVAL", "120");
    x::env::set("SYNNAX_DRIVER_SPILL_SIZE", "8192");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_QUEUE_SIZE");
        x::env::unset("SYNNAX_DRIVER_DRAIN_TIMEOUT");
        x::env::unset("SYNNAX_DRIVER_DROP_REPORT_INTERVAL");
        x::env::unset("SYNNAX_DRIVER_REOPEN_INTERVAL");
        x::env::unset("SYNNAX_DRIVER_MAX_REOPEN_INTERVAL");
        x::env::unset("SYNNAX_DRIVER_SPILL_SIZE");
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.outage.queue_size, 2097152);
    ASSERT_EQ(cfg.outage.drain_timeout, 10 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.drop_report_interval, 2 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.reopen_interval, 4 * x::telem::SECOND);
    ASSERT_EQ(cfg.outage.max_reopen_interval, 2 * x::telem::MINUTE);
    ASSERT_EQ(cfg.outage.spill_size, 8192);
}

/// @brief it should read an outage interval as text and reject one out of range.
TEST_F(RackConfigTest, OutageIntervalsAsTextOrOutOfRange) {
    x::env::set("SYNNAX_DRIVER_REOPEN_INTERVAL", "500ms");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_REOPEN_INTERVAL");
        x::env::unset("SYNNAX_DRIVER_DRAIN_TIMEOUT");
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.outage.reopen_interval, 500 * x::telem::MILLISECOND);
    x::env::set("SYNNAX_DRIVER_DRAIN_TIMEOUT", "inf");
    ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
}

/// @brief it should keep the keepalive of the client by default.
TEST_F(RackConfigTest, DefaultKeepalive) {
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    const freighter::grpc::Keepalive def;
    ASSERT_EQ(cfg.connection.keepalive.time, def.time);
    ASSERT_EQ(cfg.connection.keepalive.timeout, def.timeout);
}

/// @brief it should load the keepalive from the outage section of the config file.
TEST_F(RackConfigTest, LoadKeepaliveFromFile) {
    const auto config_path = write_config(
        "keepalive-config.json",
        R"({"outage": {"keepalive_time": 5, "keepalive_timeout": "2500ms"}})"
    );
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.connection.keepalive.time, std::chrono::seconds(5));
    ASSERT_EQ(cfg.connection.keepalive.timeout, std::chrono::milliseconds(2500));
}

/// @brief it should load the keepalive from environment variables.
TEST_F(RackConfigTest, LoadKeepaliveFromEnvironmentVariables) {
    const std::vector<std::pair<std::string, std::string>> vars = {
        {"SYNNAX_DRIVER_KEEPALIVE_TIME", "1m"},
        {"SYNNAX_DRIVER_KEEPALIVE_TIMEOUT", "7"},
    };
    for (const auto &[k, v]: vars)
        x::env::set(k, v);
    x::defer::defer unset_env([&] {
        for (const auto &[k, _]: vars)
            x::env::unset(k);
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.connection.keepalive.time, std::chrono::minutes(1));
    ASSERT_EQ(cfg.connection.keepalive.timeout, std::chrono::seconds(7));
}

/// @brief it should refuse a keepalive time that the Core would refuse, a keepalive
/// timeout under a millisecond, and either one over 24 days.
TEST_F(RackConfigTest, RefuseOutOfRangeKeepalive) {
    for (const auto &[name, value]: std::vector<std::pair<std::string, std::string>>{
             {"SYNNAX_DRIVER_KEEPALIVE_TIME", "4.999"},
             {"SYNNAX_DRIVER_KEEPALIVE_TIME", "0"},
             {"SYNNAX_DRIVER_KEEPALIVE_TIMEOUT", "0"},
             {"SYNNAX_DRIVER_KEEPALIVE_TIMEOUT", "500us"},
             {"SYNNAX_DRIVER_KEEPALIVE_TIME", "30d"},
             {"SYNNAX_DRIVER_KEEPALIVE_TIMEOUT", "25d"},
         }) {
        x::env::set(name, value);
        ASSERT_OCCURRED_AS_P(Config::resolve(args, brk), x::errors::VALIDATION);
        x::env::unset(name);
    }
}

/// @brief it should load the secrets folder from the config file as an absolute path.
TEST_F(RackConfigTest, LoadSecretsDirFromFile) {
    const auto config_path = write_config(
        "secrets-config.json",
        R"({"secrets_dir": "secrets"})"
    );
    auto config_args = core_args({"--config", config_path});
    const auto cfg = ASSERT_NIL_P(Config::load(config_args, brk));
    ASSERT_EQ(cfg.secrets_dir, std::filesystem::current_path() / "secrets");
}

/// @brief it should load connection parameters from command line arguments.
TEST_F(RackConfigTest, LoadFromCommandLineArgs) {
    x::args::Parser args_with_config(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--host",
            "localhost",
            "--port",
            "9090",
            "--username",
            "arguser",
            "--password",
            "argpass"
        }
    );

    const auto cfg = ASSERT_NIL_P(Config::resolve(args_with_config, brk));
    ASSERT_EQ(cfg.connection.host, "localhost");
    ASSERT_EQ(cfg.connection.port, 9090);
    ASSERT_EQ(cfg.connection.username, "arguser");
    ASSERT_EQ(cfg.connection.password, "argpass");
}

/// @brief it should load connection parameters from environment variables.
TEST_F(RackConfigTest, LoadFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_HOST", "localhost");
    x::env::set("SYNNAX_DRIVER_PORT", "9090");
    x::env::set("SYNNAX_DRIVER_USERNAME", "envuser");
    x::env::set("SYNNAX_DRIVER_PASSWORD", "envpass");
    x::defer::defer unset_env([] {
        x::env::unset("SYNNAX_DRIVER_HOST");
        x::env::unset("SYNNAX_DRIVER_PORT");
        x::env::unset("SYNNAX_DRIVER_USERNAME");
        x::env::unset("SYNNAX_DRIVER_PASSWORD");
    });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.host, "localhost");
    ASSERT_EQ(cfg.connection.port, 9090);
    ASSERT_EQ(cfg.connection.username, "envuser");
    ASSERT_EQ(cfg.connection.password, "envpass");
}

/// @brief it should load the insecure flag from environment variables.
TEST_F(RackConfigTest, LoadInsecureFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_INSECURE", "true");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_INSECURE"); });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should read the deprecated SYNNAX_DRIVER_SECURE as the inverse of
/// SYNNAX_DRIVER_INSECURE.
TEST_F(RackConfigTest, LoadDeprecatedSecureFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_SECURE", "false");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_SECURE"); });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should leave insecure unset, and so use TLS, when no source sets it.
TEST_F(RackConfigTest, TLSByDefault) {
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, std::nullopt);
    const auto tls = ASSERT_NIL_P(cfg.connection.tls());
    ASSERT_TRUE(tls.enabled);
}

/// @brief it should run every built integration, the bus integrations included, when
/// no source names any.
TEST_F(RackConfigTest, RunEveryBuiltIntegrationByDefault) {
    const auto cfg = ASSERT_NIL_P(Config::resolve(args, brk));
    ASSERT_EQ(cfg.integrations, built_integrations());
    for (const auto &bus:
         {serial::INTEGRATION_NAME,
          tcp::INTEGRATION_NAME,
          udp::INTEGRATION_NAME,
          websocket::INTEGRATION_NAME})
        EXPECT_NE(std::ranges::find(cfg.integrations, bus), cfg.integrations.end());
}

/// @brief it should load the CA certificate from environment variables.
TEST_F(RackConfigTest, LoadCACertFromEnvironmentVariables) {
    x::env::set("SYNNAX_DRIVER_CA_CERT", "/etc/synnax/ca.pem");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_CA_CERT"); });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should load the CA certificate from command line arguments.
TEST_F(RackConfigTest, LoadCACertFromCommandLineArgs) {
    x::args::Parser ca_args(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--ca-cert",
            "/etc/synnax/ca.pem"
        }
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(ca_args, brk));
    ASSERT_EQ(cfg.connection.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should load the CA certificate from the config file.
TEST_F(RackConfigTest, LoadCACertFromConfigFile) {
    const auto config_path = write_config(
        "ca-config.json",
        R"({"connection": {"ca_cert": "/etc/synnax/ca.pem"}})"
    );
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.connection.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should turn TLS on when a higher source sets only a CA certificate over a
/// saved insecure true.
TEST_F(RackConfigTest, CACertOverridesSavedInsecure) {
    ASSERT_NIL(Config::save_conn_params(args, {.insecure = true}));
    x::args::Parser ca_args(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--ca-cert",
            "/etc/synnax/ca.pem"
        }
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(ca_args, brk));
    ASSERT_EQ(cfg.connection.insecure, std::nullopt);
    const auto tls = ASSERT_NIL_P(cfg.connection.tls());
    ASSERT_TRUE(tls.enabled);
    ASSERT_EQ(tls.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should drop a saved CA certificate when a higher source sets insecure.
TEST_F(RackConfigTest, InsecureOverridesSavedCACert) {
    ASSERT_NIL(Config::save_conn_params(args, {.ca_cert = "/etc/synnax/ca.pem"}));
    x::env::set("SYNNAX_DRIVER_INSECURE", "false");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_INSECURE"); });
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, false);
    ASSERT_EQ(cfg.connection.ca_cert, "");
}

/// @brief it should keep the saved CA certificate when no higher source sets insecure
/// or a CA certificate.
TEST_F(RackConfigTest, SavedCACertApplies) {
    ASSERT_NIL(Config::save_conn_params(args, {.ca_cert = "/etc/synnax/ca.pem"}));
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should read SYNNAX_DRIVER_INSECURE on its own, in any case, so it
/// replaces a saved CA certificate.
TEST_F(RackConfigTest, EnvironmentInsecureIgnoresSavedValue) {
    ASSERT_NIL(Config::save_conn_params(args, {.ca_cert = "/etc/synnax/ca.pem"}));
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_INSECURE"); });
    x::env::set("SYNNAX_DRIVER_INSECURE", "False");
    auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, false);
    ASSERT_EQ(cfg.connection.ca_cert, "");
    x::env::set("SYNNAX_DRIVER_INSECURE", "1");
    cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
    ASSERT_EQ(cfg.connection.ca_cert, "");
}

/// @brief it should fail on a SYNNAX_DRIVER_INSECURE value that is not true, false,
/// yes, no, 1, or 0.
TEST_F(RackConfigTest, EnvironmentInsecureRejectsInvalidValue) {
    ASSERT_NIL(Config::save_conn_params(args, {.insecure = true}));
    x::env::set("SYNNAX_DRIVER_INSECURE", "on");
    x::defer::defer unset_env([] { x::env::unset("SYNNAX_DRIVER_INSECURE"); });
    ASSERT_OCCURRED_AS_P(Config::resolve(state_args, brk), x::errors::VALIDATION);
}

/// @brief it should load the insecure flag from the config file.
TEST_F(RackConfigTest, LoadInsecureFromConfigFile) {
    const auto config_path = write_config(
        "insecure-config.json",
        R"({"connection": {"insecure": true}})"
    );
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should read the deprecated secure of a config file as the inverse of
/// insecure.
TEST_F(RackConfigTest, LoadDeprecatedSecureFromConfigFile) {
    const auto config_path = write_config(
        "secure-config.json",
        R"({"connection": {"secure": false}})"
    );
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should fail when a config file gives insecure and secure that disagree.
TEST_F(RackConfigTest, DisagreeingInsecureAndSecureInConfigFileIsError) {
    const auto config_path = write_config(
        "both-config.json",
        R"({"connection": {"insecure": true, "secure": true}})"
    );
    auto config_args = file_args(config_path);
    ASSERT_OCCURRED_AS_P(Config::resolve(config_args, brk), x::errors::VALIDATION);
}

/// @brief it should load the insecure flag from command line arguments.
TEST_F(RackConfigTest, LoadInsecureFromCommandLineArgs) {
    x::args::Parser insecure_args(
        std::vector<
            std::string>{"program", "--state-file", STATE_PATH, "--insecure", "true"}
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(insecure_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should load the insecure flag saved by the login command.
TEST_F(RackConfigTest, LoadInsecureFromPersistedState) {
    ASSERT_NIL(Config::save_conn_params(args, {.insecure = true}));
    const auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should keep the meaning of the secure flag that a Driver before 0.63
/// saved, and use TLS when that Driver saved neither flag.
TEST_F(RackConfigTest, UpgradeSavedSecure) {
    save_raw_conn_params(R"({"host":"localhost","port":9090,"secure":false})");
    auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
    save_raw_conn_params(R"({"host":"localhost","port":9090,"secure":true})");
    cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, false);
    save_raw_conn_params(R"({"host":"localhost","port":9090})");
    cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.insecure, std::nullopt);
    ASSERT_TRUE(ASSERT_NIL_P(cfg.connection.tls()).enabled);
}

/// @brief it should use the default max_retries in place of the 5 that each Driver
/// before 0.63 saved, with or without the secure flag.
TEST_F(RackConfigTest, UpgradeSavedMaxRetries) {
    save_raw_conn_params(R"({"secure":true,"max_retries":5})");
    auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.max_retries, 3);
    save_raw_conn_params(R"({"ca_cert":"/etc/synnax/ca.pem","max_retries":5})");
    cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.max_retries, 3);
    ASSERT_EQ(cfg.connection.ca_cert, "/etc/synnax/ca.pem");
}

/// @brief it should keep a saved max_retries that a person chose: any value but 5, and
/// a 5 beside insecure, which only a Driver from 0.63 on saves.
TEST_F(RackConfigTest, KeepSavedMaxRetries) {
    save_raw_conn_params(R"({"secure":true,"max_retries":7})");
    auto cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.max_retries, 7);
    ASSERT_NIL(Config::save_conn_params(args, {.insecure = false, .max_retries = 5}));
    cfg = ASSERT_NIL_P(Config::resolve(state_args, brk));
    ASSERT_EQ(cfg.connection.max_retries, 5);
}

/// @brief it should use a max_retries of 5 from the config file over a saved 5.
TEST_F(RackConfigTest, ConfigFileMaxRetriesOverridesSaved) {
    save_raw_conn_params(R"({"secure":true,"max_retries":5})");
    const auto config_path = write_config(
        "max-retries-config.json",
        R"({"connection": {"max_retries": 5}})"
    );
    auto config_args = file_args(config_path);
    const auto cfg = ASSERT_NIL_P(Config::resolve(config_args, brk));
    ASSERT_EQ(cfg.connection.max_retries, 5);
}

/// @brief it should let command line arguments turn TLS off over a config file.
TEST_F(RackConfigTest, ArgsOverrideInsecureFromFile) {
    const auto config_path = write_config(
        "insecure-config.json",
        R"({"connection": {"insecure": false}})"
    );
    x::args::Parser insecure_args(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--config",
            config_path,
            "--insecure",
            "true"
        }
    );
    const auto cfg = ASSERT_NIL_P(Config::resolve(insecure_args, brk));
    ASSERT_EQ(cfg.connection.insecure, true);
}

/// @brief it should respect configuration precedence: args > env > file.
TEST_F(RackConfigTest, ConfigurationPrecedence) {
    // Create config file
    const auto config_path = write_config("config.json", R"({
        "connection": {
            "host": "localhost",
            "port": 6060,
            "username": "fileuser",
            "password": "filepass"
        }
    })");

    // Set environment variables (should override file)
    x::env::set("SYNNAX_DRIVER_PORT", "9090");
    x::env::set("SYNNAX_DRIVER_USERNAME", "envuser");
    x::env::set("SYNNAX_DRIVER_PASSWORD", "envpass");
    x::defer::defer unset_env([&] {
        x::env::unset("SYNNAX_DRIVER_PORT");
        x::env::unset("SYNNAX_DRIVER_USERNAME");
        x::env::unset("SYNNAX_DRIVER_PASSWORD");
        std::remove(config_path.c_str());
    });

    // Set command line args (should override environment)
    x::args::Parser args_with_config(
        std::vector<std::string>{
            "program",
            "--state-file",
            STATE_PATH,
            "--config",
            config_path,
            "--username",
            "arguser",
            "--password",
            "argpass"
        }
    );

    const auto cfg = ASSERT_NIL_P(Config::resolve(args_with_config, brk));

    // Command line args should take precedence
    ASSERT_EQ(cfg.connection.host, "localhost");
    ASSERT_EQ(cfg.connection.port, 9090);
    ASSERT_EQ(cfg.connection.username, "arguser");
    ASSERT_EQ(cfg.connection.password, "argpass");
}

}
