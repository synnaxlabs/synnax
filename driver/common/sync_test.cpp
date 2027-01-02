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
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "freighter/cpp/freighter.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/sync.h"

namespace driver::common {
namespace {
struct Details {
    bool connected = false;
};

using Status = synnax::status::Status<Details>;

/// @brief a resource with an identity group (rack, serial, model) and a configuration
/// group (name, identifier).
struct Resource {
    std::string key;
    synnax::rack::Key rack = 0;
    std::string name;
    std::string serial;
    std::string model;
    std::string identifier;
    std::optional<Status> status;

    [[nodiscard]] x::json::json to_json() const {
        return {
            {"key", key},
            {"rack", rack},
            {"name", name},
            {"serial", serial},
            {"model", model},
            {"identifier", identifier},
        };
    }
};

/// @brief an in-memory store of resources that records each write.
struct FakeStore final : Store<Resource> {
    std::vector<Resource> stored;
    std::vector<Resource> identity_updates;
    std::vector<Resource> statuses;
    int creates = 0;
    x::errors::Error create_err;
    /// @brief the serial numbers that the Core refuses. A create that holds one fails
    /// whole.
    std::vector<std::string> refused;
    x::errors::Error retrieve_err;
    x::errors::Error find_err;
    x::errors::Error update_err;
    x::errors::Error statuses_err;
    /// @brief the error of a create that holds only the resource with the serial
    /// number.
    std::unordered_map<std::string, x::errors::Error> alone_errs;
    /// @brief runs inside update_identity, as a signal that arrives during a scan.
    std::function<void()> during_update;
    /// @brief runs inside retrieve, as a signal that arrives while a scan reads the
    /// rack.
    std::function<void()> during_retrieve;
    /// @brief runs inside find, as a second scan that starts during a scan.
    std::function<void()> during_find;
    /// @brief whether a resource with a key matches by its key, as an EtherCAT slave
    /// does.
    bool keyed = false;
    /// @brief a name that another resource holds, which create numbers as the Core
    /// does.
    std::string taken_name;

    [[nodiscard]] std::string match_key(const Resource &r) const override {
        if (this->keyed && !r.key.empty()) return r.key;
        return r.serial;
    }

    [[nodiscard]] Resource
    merge_identity(Resource stored, const Resource &found) const override {
        stored.rack = found.rack;
        stored.serial = found.serial;
        stored.model = found.model;
        return stored;
    }

    std::pair<std::vector<Resource>, x::errors::Error>
    retrieve(const synnax::rack::Key rack) override {
        if (const auto hook = std::exchange(this->during_retrieve, nullptr)) hook();
        if (this->retrieve_err) return {{}, this->retrieve_err};
        std::vector<Resource> res;
        for (const auto &r: this->stored)
            if (r.rack == rack) res.push_back(r);
        return {res, x::errors::NIL};
    }

    std::pair<std::optional<Resource>, x::errors::Error>
    find(const Resource &found) override {
        if (const auto hook = std::exchange(this->during_find, nullptr)) hook();
        if (this->find_err) return {std::nullopt, this->find_err};
        for (const auto &r: this->stored)
            if (r.serial == found.serial || (!found.key.empty() && r.key == found.key))
                return {r, x::errors::NIL};
        return {std::nullopt, x::errors::NIL};
    }

    x::errors::Error create(std::vector<Resource> &resources) override {
        this->creates++;
        if (this->create_err) return this->create_err;
        if (resources.size() == 1)
            if (const auto it = this->alone_errs.find(resources.front().serial);
                it != this->alone_errs.end())
                return it->second;
        for (const auto &r: resources)
            if (std::ranges::find(this->refused, r.serial) != this->refused.end())
                return x::errors::Error(x::errors::VALIDATION, "invalid model");
        for (auto &r: resources) {
            r.key = "key-" + r.serial;
            if (r.name == this->taken_name) r.name += " (1)";
            this->stored.push_back(r);
        }
        return x::errors::NIL;
    }

    x::errors::Error
    update_identity(const Resource &, const Resource &merged) override {
        if (this->during_update) this->during_update();
        if (this->update_err) return this->update_err;
        this->identity_updates.push_back(merged);
        return x::errors::NIL;
    }

    x::errors::Error set_statuses(const std::vector<Resource> &resources) override {
        this->statuses = resources;
        return this->statuses_err;
    }
};

const synnax::rack::Key RACK = 1;

Resource found(const std::string &serial, const std::string &model = "9205") {
    return Resource{
        .rack = RACK,
        .name = "NI " + model,
        .serial = serial,
        .model = model
    };
}

/// @brief returns a sync over a fake store, and the store.
std::pair<std::unique_ptr<Sync<Resource>>, FakeStore *> new_sync(
    std::vector<Resource> stored = {},
    const x::telem::TimeSpan takeover_threshold = TAKEOVER_THRESHOLD
) {
    auto store = std::make_unique<FakeStore>();
    store->stored = std::move(stored);
    auto *ptr = store.get();
    return {
        std::make_unique<Sync<Resource>>(
            std::move(store),
            RACK,
            "[test] ",
            takeover_threshold
        ),
        ptr,
    };
}
}

/// @brief it should create found hardware that no stored resource matches.
TEST(Sync, CreatesNewHardware) {
    auto [sync, store] = new_sync();
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_EQ(sync->get("01A").value().key, "key-01A");
    ASSERT_EQ(store->statuses.at(0).status.value().message, "Device present");
}

/// @brief it should name the status of new hardware after the name that the store gave
/// it when another resource holds the name of the hardware.
TEST(Sync, NamesStatusAfterStoredName) {
    auto [sync, store] = new_sync();
    store->taken_name = "NI 9205";
    ASSERT_NIL(sync->sync({found("01A")}));
    EXPECT_EQ(sync->get("01A").value().name, "NI 9205 (1)");
    EXPECT_EQ(store->statuses.at(0).status.value().name, "NI 9205 (1)");
}

/// @brief it should create hardware with the text of its status as valid UTF-8.
TEST(Sync, CreatesWithValidStatusText) {
    auto [sync, store] = new_sync();
    auto res = found("01A");
    res.name = "Slot \xFF";
    res.status = Status{.message = "Bad \xFF", .description = "caf\xE9 1"};
    ASSERT_NIL(sync->sync({res}));
    ASSERT_EQ(store->stored.size(), 1);
    const auto &status = store->stored[0].status.value();
    EXPECT_EQ(status.name, "Slot \xEF\xBF\xBD");
    EXPECT_EQ(status.message, "Bad \xEF\xBF\xBD");
    EXPECT_EQ(status.description, "caf\xEF\xBF\xBD 1");
    EXPECT_EQ(store->stored[0].name, "Slot \xFF");
}

/// @brief it should write only the identity group of tracked hardware that changed,
/// and keep the configuration group as stored.
TEST(Sync, UpdatesIdentityAndKeepsConfiguration) {
    auto stored = found("01A");
    stored.key = "key-01A";
    stored.name = "Thermocouples";
    stored.identifier = "tc";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({found("01A", "9211")}));
    ASSERT_EQ(store->creates, 0);
    ASSERT_EQ(store->identity_updates.size(), 1);
    const auto &update = store->identity_updates.at(0);
    ASSERT_EQ(update.model, "9211");
    ASSERT_EQ(update.name, "Thermocouples");
    ASSERT_EQ(update.identifier, "tc");
}

/// @brief it should not write a tracked resource whose identity did not change.
TEST(Sync, SkipsUnchangedIdentity) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_TRUE(store->identity_updates.empty());
}

/// @brief it should mark tracked hardware that a scan no longer finds as disconnected,
/// and never delete it.
TEST(Sync, MarksMissingHardwareDisconnected) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({}));
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_EQ(store->statuses.size(), 1);
    ASSERT_EQ(
        store->statuses.at(0).status.value().variant,
        synnax::status::VARIANT_WARNING
    );
    ASSERT_EQ(store->statuses.at(0).status.value().message, "Device disconnected");
    ASSERT_FALSE(store->statuses.at(0).status.value().details.connected);
}

/// @brief it should mark hardware connected while a scan finds it, and not connected
/// once a scan no longer finds it.
TEST(Sync, SetsConnectedFromLatestScan) {
    auto [sync, store] = new_sync();
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_TRUE(store->statuses.at(0).status.value().details.connected);
    ASSERT_NIL(sync->sync({}));
    ASSERT_FALSE(store->statuses.at(0).status.value().details.connected);
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_TRUE(store->statuses.at(0).status.value().details.connected);
}

/// @brief it should move hardware from another rack whose status stays unchanged for
/// the takeover threshold.
TEST(Sync, TakesOverStaleHardwareFromAnotherRack) {
    auto stored = found("01A");
    stored.key = "key-01A";
    stored.rack = 2;
    stored.status = Status{.time = x::telem::Timestamp::now()};
    auto [sync, store] = new_sync({stored}, x::telem::TimeSpan(0));
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_TRUE(store->identity_updates.empty());
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(store->identity_updates.at(0).rack, RACK);
}

/// @brief it should leave hardware on another rack that keeps reporting its status,
/// even when that rack's clock is behind.
TEST(Sync, KeepsHardwareOnAnActiveRack) {
    auto stored = found("01A");
    stored.key = "key-01A";
    stored.rack = 2;
    stored.status = Status{
        .time = x::telem::Timestamp::now() - TAKEOVER_THRESHOLD * 2,
    };
    auto [sync, store] = new_sync({stored}, x::telem::TimeSpan(0));
    ASSERT_NIL(sync->sync({found("01A")}));
    auto &report = store->stored.at(0).status.value();
    report.time = report.time + x::telem::SECOND;
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_TRUE(store->identity_updates.empty());
    ASSERT_FALSE(sync->get("01A").has_value());
    ASSERT_TRUE(store->statuses.empty());
}

/// @brief it should create hardware again on the next scan after a create fails for
/// now.
TEST(Sync, RetriesFailedCreate) {
    auto [sync, store] = new_sync();
    store->create_err = x::errors::Error(freighter::UNREACHABLE, "unreachable");
    ASSERT_OCCURRED_AS(sync->sync({found("01A")}), freighter::UNREACHABLE);
    ASSERT_FALSE(sync->get("01A").has_value());
    store->create_err = x::errors::NIL;
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(store->creates, 2);
    ASSERT_TRUE(sync->get("01A").has_value());
}

/// @brief it should create the other hardware of a batch when the Core refuses one as
/// invalid, and name the refused hardware in a REFUSED_ERROR.
TEST(Sync, CreatesHardwareBesideRefusedHardware) {
    auto [sync, store] = new_sync();
    store->refused = {"02B"};
    const auto err = sync->sync({found("01A"), found("02B"), found("03C")});
    ASSERT_OCCURRED_AS(err, REFUSED_ERROR);
    ASSERT_EQ(err.data(), "The Core refused to create NI 9205 (02B): invalid model.");
    ASSERT_EQ(store->stored.size(), 2);
    ASSERT_TRUE(sync->get("01A").has_value());
    ASSERT_FALSE(sync->get("02B").has_value());
    ASSERT_TRUE(sync->get("03C").has_value());
}

/// @brief it should name the status of hardware beside refused hardware after the name
/// that the store gave it when another resource holds the name of the hardware.
TEST(Sync, NamesStatusAfterStoredNameBesideRefusedHardware) {
    auto [sync, store] = new_sync();
    store->taken_name = "NI 9205";
    store->refused = {"02B"};
    ASSERT_OCCURRED_AS(sync->sync({found("01A"), found("02B")}), REFUSED_ERROR);
    EXPECT_EQ(sync->get("01A").value().name, "NI 9205 (1)");
    EXPECT_EQ(store->statuses.at(0).status.value().name, "NI 9205 (1)");
}

/// @brief it should send refused hardware again on the next scan, and store it once the
/// Core accepts it.
TEST(Sync, RetriesRefusedHardware) {
    auto [sync, store] = new_sync();
    store->refused = {"02B"};
    ASSERT_OCCURRED_AS(sync->sync({found("01A"), found("02B")}), REFUSED_ERROR);
    ASSERT_OCCURRED_AS(sync->sync({found("01A"), found("02B")}), REFUSED_ERROR);
    ASSERT_EQ(store->stored.size(), 1);
    store->refused.clear();
    ASSERT_NIL(sync->sync({found("01A"), found("02B")}));
    ASSERT_EQ(store->stored.size(), 2);
    ASSERT_TRUE(sync->get("02B").has_value());
}

/// @brief it should create no hardware one at a time when a batch fails for now.
TEST(Sync, KeepsBatchWhenCreateFailsForNow) {
    auto [sync, store] = new_sync();
    store->create_err = x::errors::Error(freighter::UNREACHABLE, "unreachable");
    ASSERT_OCCURRED_AS(
        sync->sync({found("01A"), found("02B")}),
        freighter::UNREACHABLE
    );
    ASSERT_EQ(store->creates, 1);
}

/// @brief it should send hardware again on the next scan when the Core refuses a batch
/// for a cause outside the hardware, such as a query error.
TEST(Sync, RetriesBatchRefusedForCoreState) {
    auto [sync, store] = new_sync();
    store->create_err = x::errors::Error(x::errors::QUERY, "query failed");
    ASSERT_OCCURRED_AS(sync->sync({found("01A"), found("02B")}), x::errors::QUERY);
    ASSERT_EQ(store->creates, 1);
    store->create_err = x::errors::NIL;
    ASSERT_NIL(sync->sync({found("01A"), found("02B")}));
    ASSERT_EQ(store->stored.size(), 2);
}

/// @brief it should name each refused hardware in its own sentence.
TEST(Sync, NamesEachRefusedHardware) {
    auto [sync, store] = new_sync();
    store->refused = {"01A", "02B"};
    const auto err = sync->sync({found("01A"), found("02B")});
    ASSERT_OCCURRED_AS(err, REFUSED_ERROR);
    ASSERT_EQ(
        err.data(),
        "The Core refused to create NI 9205 (01A): invalid model. The Core refused "
        "to create NI 9205 (02B): invalid model."
    );
}

/// @brief it should give the type of the error when the Core refuses hardware with no
/// text.
TEST(Sync, NamesTheErrorTypeOfARefusalWithNoText) {
    auto [sync, store] = new_sync();
    store->alone_errs["02B"] = x::errors::Error(x::errors::VALIDATION, "");
    const auto err = sync->sync({found("02B")});
    ASSERT_OCCURRED_AS(err, REFUSED_ERROR);
    ASSERT_EQ(
        err.data(),
        "The Core refused to create NI 9205 (02B): " + x::errors::VALIDATION.type() +
            "."
    );
}

/// @brief it should create hardware beside refused hardware with the text of its
/// status as valid UTF-8.
TEST(Sync, CreatesWithValidStatusTextBesideRefusedHardware) {
    auto [sync, store] = new_sync();
    store->refused = {"02B"};
    auto res = found("01A");
    res.status = Status{.message = "Bad \xFF"};
    ASSERT_OCCURRED_AS(sync->sync({res, found("02B")}), REFUSED_ERROR);
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_EQ(store->stored[0].status.value().message, "Bad \xEF\xBF\xBD");
}

/// @brief it should return the error of hardware whose own create fails for now after
/// the Core refuses the batch, and store that hardware on the next scan.
TEST(Sync, KeepsHardwareWhoseOwnCreateFailsForNow) {
    auto [sync, store] = new_sync();
    store->refused = {"02B"};
    store->alone_errs["03C"] = x::errors::Error(freighter::UNREACHABLE, "unreachable");
    ASSERT_OCCURRED_AS(
        sync->sync({found("01A"), found("02B"), found("03C")}),
        freighter::UNREACHABLE
    );
    ASSERT_TRUE(sync->get("01A").has_value());
    store->alone_errs.clear();
    ASSERT_OCCURRED_AS(
        sync->sync({found("01A"), found("02B"), found("03C")}),
        REFUSED_ERROR
    );
    ASSERT_TRUE(sync->get("03C").has_value());
}

/// @brief it should return the error of another step over a refusal.
TEST(Sync, ReturnsOtherErrorOverRefusal) {
    auto [sync, store] = new_sync();
    store->refused = {"02B"};
    store->statuses_err = x::errors::Error(freighter::UNREACHABLE, "unreachable");
    ASSERT_OCCURRED_AS(
        sync->sync({found("01A"), found("02B")}),
        freighter::UNREACHABLE
    );
}

/// @brief it should keep the configuration that a set signal reports while a scan
/// reads the rack.
TEST(Sync, KeepsConfigurationSetDuringRetrieve) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    auto renamed = stored;
    renamed.name = "Renamed";
    auto *s = sync.get();
    store->during_retrieve = [s, renamed] { s->on_set(renamed); };
    ASSERT_NIL(sync->sync({found("01A", "9211")}));
    ASSERT_EQ(store->identity_updates.at(0).name, "Renamed");
}

/// @brief it should stop tracking a resource that a delete signal reports.
TEST(Sync, ForgetsDeletedResource) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({}));
    sync->on_delete(std::string("key-01A"));
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should keep the time a missing resource was last seen.
TEST(Sync, KeepsLastSeenTimeOfMissingHardware) {
    auto stored = found("01A");
    stored.key = "key-01A";
    const auto last_seen = x::telem::Timestamp::now() - x::telem::SECOND * 60;
    stored.status = Status{.time = last_seen};
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({}));
    ASSERT_EQ(store->statuses.at(0).status.value().time, last_seen);
}

/// @brief it should keep the status that the scanner reports for found hardware.
TEST(Sync, KeepsScannerStatus) {
    auto [sync, store] = new_sync();
    auto res = found("01A");
    res.status = Status{
        .variant = synnax::status::VARIANT_WARNING,
        .message = "Failed to connect",
    };
    ASSERT_NIL(sync->sync({res}));
    ASSERT_EQ(
        store->statuses.at(0).status.value().variant,
        synnax::status::VARIANT_WARNING
    );
    ASSERT_EQ(store->statuses.at(0).status.value().message, "Failed to connect");
    ASSERT_TRUE(store->statuses.at(0).status.value().details.connected);
}

/// @brief it should keep the stored identity when the identity update fails, and
/// return the error.
TEST(Sync, KeepsStoredIdentityWhenUpdateFails) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    store->update_err = x::errors::Error(x::errors::INTERNAL, "timeout");
    ASSERT_OCCURRED_AS(sync->sync({found("01A", "9211")}), x::errors::INTERNAL);
    ASSERT_EQ(sync->get("01A").value().model, "9205");
    ASSERT_EQ(store->statuses.at(0).status.value().message, "Device present");
}

/// @brief it should leave hardware with the other rack when the takeover fails, so
/// that the next scan tries again.
TEST(Sync, RetriesFailedTakeover) {
    auto stored = found("01A");
    stored.key = "key-01A";
    stored.rack = 2;
    stored.status = Status{.time = x::telem::Timestamp::now()};
    auto [sync, store] = new_sync({stored}, x::telem::TimeSpan(0));
    ASSERT_NIL(sync->sync({found("01A")}));
    store->update_err = x::errors::Error(x::errors::INTERNAL, "timeout");
    ASSERT_OCCURRED_AS(sync->sync({found("01A")}), x::errors::INTERNAL);
    ASSERT_FALSE(sync->get("01A").has_value());
    ASSERT_TRUE(store->statuses.empty());
    store->update_err = x::errors::NIL;
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(sync->get("01A").value().rack, RACK);
}

/// @brief it should skip hardware that it cannot look up, and return the error.
TEST(Sync, SkipsHardwareItCannotFind) {
    auto [sync, store] = new_sync();
    store->find_err = x::errors::Error(x::errors::INTERNAL, "timeout");
    ASSERT_OCCURRED_AS(sync->sync({found("01A")}), x::errors::INTERNAL);
    ASSERT_EQ(store->creates, 0);
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should save hardware that a scan reports twice once, from the last report.
TEST(Sync, SavesLastDuplicateHardwareOnce) {
    auto [sync, store] = new_sync();
    ASSERT_NIL(sync->sync({found("01A"), found("01A", "9211")}));
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_EQ(store->stored.at(0).model, "9211");
}

/// @brief it should stop tracking a resource that a set signal moves to another rack.
TEST(Sync, DropsResourceSetOnAnotherRack) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({}));
    stored.rack = 2;
    sync->on_set(stored);
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should keep the tracked status when a set signal carries none.
TEST(Sync, KeepsTrackedStatusOnSet) {
    auto stored = found("01A");
    stored.key = "key-01A";
    stored.status = Status{.message = "Device present"};
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({found("01A")}));
    stored.status.reset();
    stored.name = "Renamed";
    sync->on_set(stored);
    ASSERT_EQ(sync->get("01A").value().status.value().message, "Device present");
    ASSERT_EQ(sync->get("01A").value().name, "Renamed");
}

/// @brief it should keep a configuration that a set signal writes while a scan calls
/// the store.
TEST(Sync, KeepsConfigurationSetDuringScan) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    auto renamed = stored;
    renamed.name = "Renamed";
    auto *s = sync.get();
    store->during_update = [s, renamed] { s->on_set(renamed); };
    ASSERT_NIL(sync->sync({found("01A", "9211")}));
    const auto got = sync->get("01A");
    ASSERT_EQ(got.value().name, "Renamed");
    ASSERT_EQ(got.value().model, "9211");
}

/// @brief it should not track again a resource that a delete signal drops while a
/// scan calls the store.
TEST(Sync, SkipsResourceDeletedDuringScan) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    auto *s = sync.get();
    store->during_update = [s] { s->on_delete(std::string("key-01A")); };
    ASSERT_NIL(sync->sync({found("01A", "9211")}));
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should not create a resource that a delete signal dropped after the scan
/// began.
TEST(Sync, SkipsResourceDeletedSinceTheScanBegan) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({found("01A")}));
    const auto since = sync->signals();
    sync->on_delete(std::string("key-01A"));
    store->stored.clear();
    ASSERT_NIL(sync->sync({found("01A")}, since));
    ASSERT_EQ(store->creates, 0);
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should not create again a resource that the last scan created, and that a
/// delete signal dropped after the scan began, when the scan finds it by its key.
TEST(Sync, SkipsCreatedResourceDeletedSinceTheScanBegan) {
    auto [sync, store] = new_sync();
    store->keyed = true;
    ASSERT_NIL(sync->sync({found("01A")}));
    const auto since = sync->signals();
    sync->on_delete(std::string("key-01A"));
    store->stored.clear();
    auto keyed = found("01A");
    keyed.key = "key-01A";
    ASSERT_NIL(sync->sync({keyed}, since));
    ASSERT_EQ(store->creates, 1);
    ASSERT_FALSE(sync->get("key-01A").has_value());
}

/// @brief it should skip the failed update of a resource that a delete signal drops
/// while a scan calls the store.
TEST(Sync, SkipsTheFailedUpdateOfADeletedResource) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    auto *s = sync.get();
    store->update_err = x::errors::Error(x::errors::INTERNAL, "deleted");
    store->during_update = [s] { s->on_delete(std::string("key-01A")); };
    ASSERT_NIL(sync->sync({found("01A", "9211")}));
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should not create hardware under the key of an untracked resource that a
/// delete signal dropped after the scan began.
TEST(Sync, SkipsUntrackedResourceDeletedSinceTheScanBegan) {
    auto [sync, store] = new_sync();
    store->keyed = true;
    const auto since = sync->signals();
    sync->on_delete(std::string("key-01A"));
    auto keyed = found("01A");
    keyed.key = "key-01A";
    ASSERT_NIL(sync->sync({keyed}, since));
    ASSERT_EQ(store->creates, 0);
    ASSERT_FALSE(sync->get("key-01A").has_value());
}

/// @brief it should not create hardware whose key a delete signal drops while the scan
/// finds it.
TEST(Sync, SkipsResourceDeletedDuringFind) {
    auto [sync, store] = new_sync();
    store->keyed = true;
    auto *s = sync.get();
    store->during_find = [s] { s->on_delete(std::string("key-01A")); };
    auto keyed = found("01A");
    keyed.key = "key-01A";
    ASSERT_NIL(sync->sync({keyed}));
    ASSERT_EQ(store->creates, 0);
    ASSERT_FALSE(sync->get("key-01A").has_value());
}

/// @brief it should not create hardware that a set signal moves to another rack while
/// the scan finds it.
TEST(Sync, SkipsResourceMovedDuringFind) {
    auto [sync, store] = new_sync();
    auto *s = sync.get();
    store->during_find = [s] {
        auto moved = found("01A");
        moved.key = "key-01A";
        moved.rack = 2;
        s->on_set(moved);
    };
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(store->creates, 0);
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should create new hardware once when a second scan starts during a scan.
TEST(Sync, CreatesOnceForConcurrentScans) {
    auto [sync, store] = new_sync();
    auto *s = sync.get();
    std::thread second;
    store->during_find = [&] {
        second = std::thread([s] { ASSERT_NIL(s->sync({found("01A")})); });
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
    };
    ASSERT_NIL(sync->sync({found("01A")}));
    second.join();
    ASSERT_EQ(store->creates, 1);
    ASSERT_EQ(store->stored.size(), 1);
}

/// @brief it should create again a tracked resource that the Core no longer holds,
/// when its identity is unchanged.
TEST(Sync, RecreatesResourceMissingFromCore) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({found("01A")}));
    store->stored.clear();
    ASSERT_NIL(sync->sync({found("01A")}));
    ASSERT_EQ(store->creates, 1);
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_TRUE(store->identity_updates.empty());
}

/// @brief it should keep one resource for hardware that the Core moves to another
/// resource during a scan, as a replace of a broken device does, and create no other.
TEST(Sync, KeepsOneResourceWhenReplacedDuringScan) {
    auto old = found("01A");
    old.key = "key-01A";
    old.name = "DAQ left";
    auto spare = found("01B");
    spare.key = "key-01B";
    auto [sync, store] = new_sync({old, spare});
    ASSERT_NIL(sync->sync({found("01B")}));
    auto *s = sync.get();
    auto *st = store;
    store->during_retrieve = [s, st, old] {
        auto replaced = old;
        replaced.serial = "01B";
        st->stored = {replaced};
        s->on_delete(std::string("key-01B"));
        s->on_set(replaced);
    };
    ASSERT_NIL(sync->sync({found("01B")}));
    ASSERT_NIL(sync->sync({found("01B")}));
    ASSERT_EQ(store->creates, 0);
    ASSERT_EQ(store->stored.size(), 1);
    ASSERT_EQ(sync->get("01B").value().key, "key-01A");
    ASSERT_EQ(sync->get("01B").value().name, "DAQ left");
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should not track again a resource that a delete signal drops while a
/// scan reads the rack.
TEST(Sync, SkipsResourceDeletedDuringRetrieve) {
    auto stored = found("01A");
    stored.key = "key-01A";
    auto [sync, store] = new_sync({stored});
    ASSERT_NIL(sync->sync({}));
    auto *s = sync.get();
    store->statuses.clear();
    store->during_retrieve = [s] { s->on_delete(std::string("key-01A")); };
    ASSERT_NIL(sync->sync({}));
    ASSERT_FALSE(sync->get("01A").has_value());
    ASSERT_TRUE(store->statuses.empty());
}

/// @brief it should keep tracking a resource that a set signal adds while a scan
/// reads the rack.
TEST(Sync, KeepsResourceSetDuringRetrieve) {
    auto [sync, store] = new_sync();
    auto added = found("01A");
    added.key = "key-01A";
    auto *s = sync.get();
    store->during_retrieve = [s, added] { s->on_set(added); };
    ASSERT_NIL(sync->sync({}));
    ASSERT_EQ(sync->get("01A").value().key, "key-01A");
}

/// @brief it should end a scan whose rack retrieve fails before it changes anything.
TEST(Sync, StopsWhenRetrieveFails) {
    auto [sync, store] = new_sync();
    store->retrieve_err = x::errors::VALIDATION;
    ASSERT_OCCURRED_AS(sync->sync({found("01A")}), x::errors::VALIDATION);
    ASSERT_EQ(store->creates, 0);
    ASSERT_TRUE(store->statuses.empty());
    ASSERT_FALSE(sync->get("01A").has_value());
}

/// @brief it should report a stored resource that a scan finds under a new match key
/// once, as present.
TEST(Sync, ReportsResourceUnderNewMatchKeyOnce) {
    auto stored = found("A");
    stored.key = "k1";
    auto [sync, store] = new_sync({stored});
    auto moved = found("B");
    moved.key = "k1";
    ASSERT_NIL(sync->sync({moved}));
    ASSERT_EQ(store->statuses.size(), 1);
    ASSERT_EQ(store->statuses[0].key, "k1");
    ASSERT_EQ(
        store->statuses[0].status.value().variant,
        synnax::status::VARIANT_SUCCESS
    );
    ASSERT_FALSE(sync->get("A").has_value());
}
}
