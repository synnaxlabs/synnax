// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <cstdint>
#include <cstring>
#include <mutex>
#include <optional>
#include <string>
#include <unordered_map>
#include <vector>

#include "absl/base/log_severity.h"
#include "absl/log/globals.h"
#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "gtest/gtest.h"

#include "client/cpp/ni/chassis/chassis.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/errors/errors.h"
#include "driver/ni/daqmx/api.h"
#include "driver/ni/daqmx/mock.h"
#include "driver/ni/ni.h"
#include "driver/ni/resources.h"
#include "driver/ni/scan_task.h"
#include "driver/ni/store.h"
#include "driver/ni/syscfg/api.h"
#include "driver/ni/testutil/testutil.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::ni {
/// @brief it should parse scan task configuration with defaults and custom values.
TEST(ScanTaskTest, testConfigParse) {
    x::json::json j = {{"disabled", false}};
    auto p = x::json::Parser(j);
    ScanTaskConfig cfg(p);

    EXPECT_FALSE(cfg.disabled);
    EXPECT_EQ(cfg.rate.hz(), common::DEFAULT_SCAN_RATE.hz());

    x::json::json j2 = {{"disabled", true}, {"rate", 10.0}};
    auto p2 = x::json::Parser(j2);
    ScanTaskConfig cfg2(p2);

    EXPECT_TRUE(cfg2.disabled);
    EXPECT_EQ(cfg2.rate.hz(), 10.0);
}

/// @brief an in-memory NI System Configuration API that enumerates physical devices.
class FakeAPI final : public syscfg::API {
public:
    struct Resource {
        std::string serial;
        std::string product;
        bool is_chassis = false;
        /// @brief the link the resource connects to. Empty for none.
        std::string connects_to;
        /// @brief the link the resource provides. Empty for none.
        std::string provides;
        /// @brief the NI MAX alias of the resource.
        std::string alias = "Dev1";
    };

private:
    std::size_t next = 0;
    std::size_t next_expert = 0;

    [[nodiscard]] const Resource &at(NISysCfgResourceHandle handle) const {
        return this->resources[reinterpret_cast<std::uintptr_t>(handle) - 1];
    }

public:
    /// @brief the hardware that the API finds.
    std::vector<Resource> resources;
    /// @brief the timeout of the last session opened, in milliseconds.
    unsigned int session_timeout_ms = 0;
    /// @brief when set, NextResource fails once it has returned this many resources.
    std::optional<std::size_t> fail_after;
    /// @brief the serial number of a resource whose IsSimulated read fails.
    std::optional<std::string> unreadable_serial;
    /// @brief the experts that each session lists.
    std::vector<std::string> experts = {"daqmx", "nisyscfg", "network"};
    /// @brief whether the last session opened forces a property refresh.
    std::optional<NISysCfgBool> refresh;
    /// @brief the expert names that the last search asked.
    std::string searched_experts;
    /// @brief each property read, as the serial number of its resource and the
    /// property.
    std::vector<std::pair<std::string, NISysCfgResourceProperty>> reads;

    /// @brief returns how many times the property of the resource with the serial
    /// number was read.
    [[nodiscard]] std::size_t
    reads_of(const std::string &serial, const NISysCfgResourceProperty property) const {
        return std::ranges::count(this->reads, std::pair{serial, property});
    }

    explicit FakeAPI(std::vector<Resource> resources):
        resources(std::move(resources)) {}

    NISYSCFGCFUNC InitializeSession(
        const char *,
        const char *,
        const char *,
        NISysCfgLocale,
        const NISysCfgBool refresh,
        const unsigned int timeout_ms,
        NISysCfgEnumExpertHandle *experts,
        NISysCfgSessionHandle *
    ) override {
        this->refresh = refresh;
        this->session_timeout_ms = timeout_ms;
        if (experts != nullptr) {
            this->next_expert = 0;
            *experts = reinterpret_cast<NISysCfgEnumExpertHandle>(1);
        }
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC NextExpertInfo(
        NISysCfgEnumExpertHandle,
        char name[],
        char display_name[],
        char version[]
    ) override {
        if (this->next_expert == this->experts.size()) return NISysCfg_EndOfEnum;
        std::strcpy(name, this->experts[this->next_expert++].c_str());
        display_name[0] = '\0';
        version[0] = '\0';
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC CreateFilter(NISysCfgSessionHandle, NISysCfgFilterHandle *) override {
        return NISysCfg_OK;
    }

    NISYSCFGCDECL
    SetFilterProperty(NISysCfgFilterHandle, NISysCfgFilterProperty, ...) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC CloseHandle(void *) override { return NISysCfg_OK; }

    NISYSCFGCFUNC FindHardware(
        NISysCfgSessionHandle,
        NISysCfgFilterMode,
        NISysCfgFilterHandle,
        const char *experts,
        NISysCfgEnumResourceHandle *
    ) override {
        this->searched_experts = experts == nullptr ? "" : experts;
        this->next = 0;
        // As NI System Configuration does, a search that finds nothing ends at once.
        if (this->resources.empty()) return NISysCfg_EndOfEnum;
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC NextResource(
        NISysCfgSessionHandle,
        NISysCfgEnumResourceHandle,
        NISysCfgResourceHandle *handle
    ) override {
        if (this->fail_after.has_value() && this->next == *this->fail_after)
            return NISysCfg_NotImplemented;
        if (this->next == this->resources.size()) return NISysCfg_EndOfEnum;
        *handle = reinterpret_cast<NISysCfgResourceHandle>(++this->next);
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC GetResourceProperty(
        NISysCfgResourceHandle handle,
        NISysCfgResourceProperty property,
        void *value
    ) override {
        const auto &res = this->at(handle);
        this->reads.emplace_back(res.serial, property);
        if (property == NISysCfgResourcePropertyIsSimulated &&
            this->unreadable_serial == res.serial)
            return NISysCfg_PropDoesNotExist;
        const auto link = [&](const std::string &name) {
            if (name.empty()) return NISysCfg_PropDoesNotExist;
            std::strcpy(static_cast<char *>(value), name.c_str());
            return NISysCfg_OK;
        };
        switch (property) {
            case NISysCfgResourcePropertyIsSimulated:
                *static_cast<NISysCfgBool *>(value) = NISysCfgBoolFalse;
                return NISysCfg_OK;
            case NISysCfgResourcePropertyIsChassis:
                *static_cast<NISysCfgBool *>(value) = res.is_chassis
                                                        ? NISysCfgBoolTrue
                                                        : NISysCfgBoolFalse;
                return NISysCfg_OK;
            case NISysCfgResourcePropertyConnectsToLinkName:
                return link(res.connects_to);
            case NISysCfgResourcePropertyProvidesLinkName:
                return link(res.provides);
            case NISysCfgResourcePropertySerialNumber:
                std::strcpy(static_cast<char *>(value), res.serial.c_str());
                return NISysCfg_OK;
            case NISysCfgResourcePropertyProductName:
                std::strcpy(static_cast<char *>(value), res.product.c_str());
                return NISysCfg_OK;
            default:
                return NISysCfg_PropDoesNotExist;
        }
    }

    NISYSCFGCFUNC GetResourceIndexedProperty(
        NISysCfgResourceHandle handle,
        const NISysCfgIndexedProperty property,
        unsigned int,
        void *value
    ) override {
        // As on a simulated device, the resource name is not the NI-DAQmx name.
        const std::string v = property == NISysCfgIndexedPropertyExpertUserAlias
                                ? this->at(handle).alias
                                : "\"3BA1A71A-1D33-4C5E-9F6A-0B7C8D9E0F12\"";
        std::strcpy(static_cast<char *>(value), v.c_str());
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC
    GetStatusDescriptionW(NISysCfgSessionHandle, NISysCfgStatus, wchar_t **) override {
        return NISysCfg_NotImplemented;
    }

    NISYSCFGCFUNC
    SetFilterPropertyV(NISysCfgFilterHandle, NISysCfgFilterProperty, va_list) override {
        return NISysCfg_OK;
    }

    NISYSCFGCFUNC FreeDetailedStringW(wchar_t[]) override { return NISysCfg_OK; }
};

/// @brief returns a System Configuration library that loads api on first use.
std::shared_ptr<x::lib::Lazy<syscfg::SugaredAPI>>
loaded(const std::shared_ptr<syscfg::API> &api) {
    return std::make_shared<x::lib::Lazy<syscfg::SugaredAPI>>([api] {
        return std::pair{std::make_shared<syscfg::SugaredAPI>(api), x::errors::NIL};
    });
}

/// @brief returns an NI-DAQmx library that loads api on first use.
std::shared_ptr<x::lib::Lazy<daqmx::SugaredAPI>>
loaded(const std::shared_ptr<daqmx::API> &api) {
    return std::make_shared<x::lib::Lazy<daqmx::SugaredAPI>>([api] {
        return std::pair{std::make_shared<daqmx::SugaredAPI>(api), x::errors::NIL};
    });
}

/// @brief enables VLOG(1) and captures the text of every VLOG(1) and warning line while
/// in scope.
class CaptureSink final : public absl::LogSink {
    int prev_vlog_level;
    std::mutex mu;
    std::vector<std::string> lines;
    std::vector<std::string> warning_lines;

    [[nodiscard]] static std::size_t
    count_in(const std::vector<std::string> &lines, const std::string &substr) {
        return std::ranges::count_if(lines, [&](const std::string &line) {
            return line.contains(substr);
        });
    }

public:
    CaptureSink(): prev_vlog_level(absl::SetGlobalVLogLevel(1)) {
        absl::AddLogSink(this);
    }

    ~CaptureSink() override {
        absl::RemoveLogSink(this);
        absl::SetGlobalVLogLevel(this->prev_vlog_level);
    }

    void Send(const absl::LogEntry &entry) override {
        std::lock_guard lock(this->mu);
        if (entry.verbosity() == 1)
            this->lines.emplace_back(entry.text_message());
        else if (entry.log_severity() == absl::LogSeverity::kWarning)
            this->warning_lines.emplace_back(entry.text_message());
    }

    /// @brief returns how many VLOG(1) lines contain substr.
    [[nodiscard]] std::size_t count(const std::string &substr) {
        std::lock_guard lock(this->mu);
        return count_in(this->lines, substr);
    }

    /// @brief returns how many warning lines contain substr.
    [[nodiscard]] std::size_t warnings(const std::string &substr) {
        std::lock_guard lock(this->mu);
        return count_in(this->warning_lines, substr);
    }
};

/// @brief returns a serial number that no other test uses, as a scan matches stored
/// NI devices by serial number on any rack.
std::string unique_serial() {
    return x::uuid::create().to_string().substr(0, 8);
}

synnax::rack::Rack create_rack(synnax::Synnax &client) {
    synnax::rack::Rack rack{.name = "ni_scan_rack"};
    EXPECT_NIL(client.racks.create(rack));
    return rack;
}

ScanTaskConfig scan_config(x::json::json j = {{"disabled", false}}) {
    auto p = x::json::Parser(std::move(j));
    return ScanTaskConfig(p);
}

/// @brief a scanner that saves the hardware it finds to a new rack of a Core.
struct CoreScanner {
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    synnax::rack::Rack rack = create_rack(*this->client);
    Scanner scanner;

    explicit CoreScanner(
        const std::shared_ptr<syscfg::API> &api,
        const std::shared_ptr<daqmx::API> &dmx = std::make_shared<daqmx::MockAPI>(),
        x::json::json cfg = {{"disabled", false}}
    ):
        scanner(
            loaded(api),
            loaded(dmx),
            scan_config(std::move(cfg)),
            synnax::task::Task{.rack = this->rack.key},
            std::make_unique<Resources>(
                std::make_unique<ChassisStore>(this->client),
                std::make_unique<DeviceStore>(this->client),
                this->rack.key
            )
        ) {}

    /// @brief returns the devices stored on the rack, with their statuses.
    [[nodiscard]] std::vector<synnax::ni::device::Device> devices() const {
        return ASSERT_NIL_P(this->client->ni.devices.retrieve(
            synnax::ni::device::Where{.rack = this->rack.key},
            {.include_status = true}
        ));
    }

    /// @brief returns the models of the devices stored on the rack, sorted.
    [[nodiscard]] std::vector<std::string> models() const {
        std::vector<std::string> models;
        for (const auto &dev: this->devices())
            models.push_back(dev.model);
        std::ranges::sort(models);
        return models;
    }
};

/// @brief the scanner should log each device skipped by the model filter once, at
/// VLOG(1).
TEST(ScannerTest, testLogsIgnoredDeviceOnce) {
    const auto crio_a = unique_serial();
    const auto crio_b = unique_serial();
    const auto serial = unique_serial();
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {crio_a, "NI cRIO-9040"},
            {crio_b, "NI cRIO-9045"},
            {serial, "NI 9485"},
        })
    );
    CaptureSink sink;
    for (std::size_t i = 0; i < 3; i++)
        ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = i}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].serial, serial);
    EXPECT_EQ(sink.count("skipping cRIO-9040 (" + crio_a + ")"), 1);
    EXPECT_EQ(sink.count("skipping cRIO-9045 (" + crio_b + ")"), 1);
}

/// @brief it should open the session without a forced property refresh, which reads
/// each property from the hardware again.
TEST(ScannerTest, testOpensSessionWithoutForcedRefresh) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI 9485"},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->refresh, NISysCfgBoolFalse);
}

/// @brief it should search only the NI-DAQmx expert.
TEST(ScannerTest, testSearchesOnlyDaqmxExpert) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI 9485"},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->searched_experts, "daqmx");
}

/// @brief it should also search the PXI Platform Services expert where it is
/// installed.
TEST(ScannerTest, testSearchesPxiExpertWhereInstalled) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI PXIe-4303"},
    });
    api->experts = {"ni-pxi", "nisyscfg", "daqmx", "network"};
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->searched_experts, "daqmx,ni-pxi");
}

/// @brief it should fail with the missing NI-DAQmx error, and store no devices, when
/// the NI-DAQmx expert is not installed.
TEST(ScannerTest, testFailsWithoutDaqmxExpert) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI 9485"},
    });
    api->experts = {"nisyscfg", "network"};
    CoreScanner s(api);
    const auto err = s.scanner.scan(common::ScannerContext{});
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_EQ(
        err.message(),
        driver::errors::missing_lib(daqmx::LIBRARY_INFO).message()
    );
    EXPECT_TRUE(api->searched_experts.empty());
    EXPECT_TRUE(s.devices().empty());
}

/// @brief it should store the devices on the first scan after NI-DAQmx installs its
/// expert, wherever the expert is in the list.
TEST(ScannerTest, testFindsDevicesOnceDaqmxExpertInstalls) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI 9485"},
    });
    api->experts = {"nisyscfg", "network"};
    CoreScanner s(api);
    ASSERT_OCCURRED_AS(s.scanner.scan(common::ScannerContext{}), x::lib::LOAD_ERROR);
    api->experts = {"nisyscfg", "network", "daqmx"};
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = 1}));
    EXPECT_EQ(api->searched_experts, "daqmx");
    EXPECT_EQ(s.devices().size(), 1);
}

/// @brief it should read the link a chassis provides and the link a module connects
/// to, and no other link, then put the module under its chassis.
TEST(ScannerTest, testReadsOneLinkPerResource) {
    const auto chassis = unique_serial();
    const auto module = unique_serial();
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {chassis, "NI cDAQ-9185", true, "", "link"},
        {module, "NI 9211", false, "link", ""},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->reads_of(chassis, NISysCfgResourcePropertyProvidesLinkName), 1);
    EXPECT_EQ(api->reads_of(chassis, NISysCfgResourcePropertyConnectsToLinkName), 0);
    EXPECT_EQ(api->reads_of(module, NISysCfgResourcePropertyConnectsToLinkName), 1);
    EXPECT_EQ(api->reads_of(module, NISysCfgResourcePropertyProvidesLinkName), 0);
    const auto stored = ASSERT_NIL_P(
        s.client->ni.chassis.retrieve(synnax::ni::chassis::Where{.rack = s.rack.key})
    );
    ASSERT_EQ(stored.size(), 1);
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].chassis, stored[0].key);
}

/// @brief it should read no chassis or link property of a resource that the model
/// filter ignores.
TEST(ScannerTest, testReadsNoLinksOfIgnoredModels) {
    const auto crio = unique_serial();
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {crio, "NI cRIO-9041", true, "", "link"},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->reads_of(crio, NISysCfgResourcePropertyIsChassis), 0);
    EXPECT_EQ(api->reads_of(crio, NISysCfgResourcePropertyProvidesLinkName), 0);
    EXPECT_EQ(api->reads_of(crio, NISysCfgResourcePropertyConnectsToLinkName), 0);
}

/// @brief it should open the session with a timeout of 1 second at a scan rate of
/// 10 Hz.
TEST(ScannerTest, testSessionTimeoutAtFastRate) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{});
    CoreScanner s(api, std::make_shared<daqmx::MockAPI>(), {{"rate", 10.0}});
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->session_timeout_ms, 1000);
}

/// @brief it should open the session with a timeout of 1 second at a scan rate of
/// 1 Hz.
TEST(ScannerTest, testSessionTimeoutAtOneHz) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{});
    CoreScanner s(api, std::make_shared<daqmx::MockAPI>(), {{"rate", 1.0}});
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(api->session_timeout_ms, 1000);
}

/// @brief it should return an error and store no devices when listing the hardware
/// fails.
TEST(ScannerTest, testReturnsErrorWhenEnumerationFails) {
    for (const std::size_t fail_after: {0, 1}) {
        auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {unique_serial(), "NI 9485"},
            {unique_serial(), "NI 9485"},
        });
        api->fail_after = fail_after;
        CoreScanner s(api);
        ASSERT_OCCURRED_AS(
            s.scanner.scan(common::ScannerContext{}),
            errors::CRITICAL_HARDWARE_ERROR
        );
        EXPECT_TRUE(s.devices().empty());
    }
}

/// @brief it should skip a device whose simulated property cannot be read and still
/// store the other devices.
TEST(ScannerTest, testSkipsDeviceWithUnreadableSimulatedProperty) {
    const auto unreadable = unique_serial();
    const auto serial = unique_serial();
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unreadable, "NI 9485"},
        {serial, "NI 9485"},
    });
    api->unreadable_serial = unreadable;
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].serial, serial);
}

/// @brief the scanner should name a device with no whitespace at the end.
TEST(ScannerTest, testTrimsDeviceName) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {unique_serial(), "NI 9485 "},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_TRUE(devices[0].name.starts_with("NI 9485"));
    EXPECT_FALSE(devices[0].name.ends_with(' '));
}

/// @brief the scanner should skip cRIO and unknown devices whether or not their product
/// name starts with the make.
TEST(ScannerTest, testSkipsIgnoredModels) {
    const auto crio = unique_serial();
    const auto serial = unique_serial();
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {crio, "NI cRIO-9040"},
            {crio, "cRIO-9040"},
            {unique_serial(), "NI cRIO-9068"},
            {unique_serial(), "Unknown"},
            {unique_serial(), "UnknownDevice"},
            {serial, "NI 9485"},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].serial, serial);
    EXPECT_EQ(devices[0].model, "9485");
    // The Core numbers the name when another device has it.
    EXPECT_TRUE(devices[0].name.starts_with("NI 9485"));
}

/// @brief the scanner should keep devices whose model does not match an ignored
/// pattern.
TEST(ScannerTest, testKeepsOtherModels) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {unique_serial(), "NI PXI-6255"},
            {unique_serial(), "NI cDAQ-9178"},
            {unique_serial(), "NI NI-DAQ"},
            {unique_serial(), "Regular-Device"},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(
        s.models(),
        std::vector<std::string>({"NI-DAQ", "PXI-6255", "Regular-Device", "cDAQ-9178"})
    );
}

/// @brief the scanner should ignore the ignored_models patterns of a saved config.
TEST(ScannerTest, testIgnoresSavedPatterns) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {unique_serial(), "NI TestDevice"},
            {unique_serial(), "NI MockDevice123"},
            {unique_serial(), "NI PXI-6255"},
            {unique_serial(), "Unknown"},
        }),
        std::make_shared<daqmx::MockAPI>(),
        {{"ignored_models", x::json::json::array({"^Test.*", "^Mock.*", "PXI-.*"})}}
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(
        s.models(),
        std::vector<std::string>({"MockDevice123", "PXI-6255", "TestDevice"})
    );
}

/// @brief it should store the NI MAX alias of each device, which NI-DAQmx calls take.
TEST(ScannerTest, testStoresAlias) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {unique_serial(), "NI 9485"},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].alias, "Dev1");
    EXPECT_EQ(devices[0].resource_name, "3BA1A71A-1D33-4C5E-9F6A-0B7C8D9E0F12");
    EXPECT_FALSE(devices[0].identifier.has_value());
}

/// @brief it should keep the stored alias of a device whose alias reads empty, mark the
/// device as disconnected until its alias reads again, and still store the other
/// devices.
TEST(ScannerTest, testKeepsStoredAliasWhenAliasReadsEmpty) {
    const auto serial = unique_serial();
    const auto other = unique_serial();
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {.serial = serial, .product = "NI 9474", .alias = "cDAQ1Mod1"},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    api->resources[0].alias = "";
    api->resources.push_back(
        {.serial = other, .product = "NI 9485", .alias = "cDAQ1Mod2"}
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    auto devices = s.devices();
    ASSERT_EQ(devices.size(), 2);
    std::ranges::sort(devices, {}, &synnax::ni::device::Device::model);
    EXPECT_EQ(devices[0].serial, serial);
    EXPECT_EQ(devices[0].alias, "cDAQ1Mod1");
    EXPECT_FALSE(devices[0].status.value().details.connected);
    EXPECT_EQ(devices[1].serial, other);
    EXPECT_EQ(devices[1].alias, "cDAQ1Mod2");
    EXPECT_TRUE(devices[1].status.value().details.connected);
    api->resources[0].alias = "cDAQ2Mod1";
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    devices = s.devices();
    ASSERT_EQ(devices.size(), 2);
    std::ranges::sort(devices, {}, &synnax::ni::device::Device::model);
    EXPECT_EQ(devices[0].alias, "cDAQ2Mod1");
    EXPECT_TRUE(devices[0].status.value().details.connected);
}

/// @brief it should warn once about a device whose alias keeps reading empty, and warn
/// again when the alias reads empty after it read.
TEST(ScannerTest, testWarnsOncePerEmptyAlias) {
    const auto serial = unique_serial();
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {.serial = serial, .product = "NI 9474", .alias = ""},
    });
    CoreScanner s(api);
    const std::string warning = "device has an empty user alias, skipping: 9474 (" +
                                serial + ")";
    CaptureSink sink;
    for (std::size_t i = 0; i < 3; i++)
        ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = i}));
    EXPECT_EQ(sink.warnings(warning), 1);
    EXPECT_EQ(sink.count(warning), 2);
    api->resources[0].alias = "cDAQ1Mod1";
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = 3}));
    api->resources[0].alias = "";
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = 4}));
    EXPECT_EQ(sink.warnings(warning), 2);
}

/// @brief it should not store a new device whose alias reads empty.
TEST(ScannerTest, testSkipsNewDeviceWithEmptyAlias) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {.serial = unique_serial(), .product = "NI 9474", .alias = ""},
            {.serial = unique_serial(), .product = "NI 9485"},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    EXPECT_EQ(s.models(), std::vector<std::string>({"9485"}));
}

/// @brief it should store a chassis whose alias reads empty, and its module under it.
TEST(ScannerTest, testStoresChassisWithEmptyAlias) {
    CoreScanner s(
        std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
            {.serial = unique_serial(),
             .product = "NI PXIe-1082",
             .is_chassis = true,
             .provides = "link",
             .alias = ""},
            {.serial = unique_serial(),
             .product = "NI PXIe-4303",
             .connects_to = "link"},
        })
    );
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto chassis = ASSERT_NIL_P(
        s.client->ni.chassis.retrieve(synnax::ni::chassis::Where{.rack = s.rack.key})
    );
    ASSERT_EQ(chassis.size(), 1);
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].chassis, chassis[0].key);
}

/// @brief it should mark a stored device as disconnected when a scan finds no hardware.
TEST(ScannerTest, testMarksMissingDeviceDisconnected) {
    auto api = std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
        {unique_serial(), "NI 9485"},
    });
    CoreScanner s(api);
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    ASSERT_TRUE(s.devices().at(0).status.value().details.connected);
    api->resources.clear();
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{}));
    const auto devices = s.devices();
    ASSERT_EQ(devices.size(), 1);
    EXPECT_EQ(devices[0].status.value().message, "Device disconnected");
    EXPECT_FALSE(devices[0].status.value().details.connected);
}

/// @brief an NI-DAQmx API whose device reads fail while failing is true.
class FlakyAPI final : public testutil::ErrorTextAPI {
public:
    FlakyAPI(): ErrorTextAPI("Device not found.") {}

    bool failing = false;
    /// @brief whether the device has the voltage port Dev1/ai0, which accepts RSE and
    /// Diff.
    bool has_analog_input = false;
    /// @brief whether reading back the default terminal configuration fails.
    bool readback_failing = false;

    int32 GetDeviceAttributeInt32(
        const char name[],
        const int32 attr,
        int32 *value
    ) override {
        MockAPI::GetDeviceAttributeInt32(name, attr, value);
        // NI-DAQmx knows a device only by its alias.
        if (this->failing || std::string(name) != "Dev1")
            return DAQmxErrorInvalidDeviceID;
        return 0;
    }

    int32 GetDeviceAttributeString(
        const char name[],
        const int32 attr,
        char value[],
        const uInt32 size
    ) override {
        if (!this->has_analog_input || attr != DAQmx_Dev_AI_PhysicalChans)
            return MockAPI::GetDeviceAttributeString(name, attr, value, size);
        const std::string port = "Dev1/ai0";
        if (size == 0) return static_cast<int32>(port.size() + 1);
        std::strncpy(value, port.c_str(), size);
        return 0;
    }

    int32 GetPhysicalChanAttributeInt32(
        const char channel[],
        const int32 attr,
        int32 *value
    ) override {
        MockAPI::GetPhysicalChanAttributeInt32(channel, attr, value);
        if (attr == DAQmx_PhysicalChan_AI_TermCfgs)
            *value = DAQmx_Val_Bit_TermCfg_RSE | DAQmx_Val_Bit_TermCfg_Diff;
        return 0;
    }

    int32 GetPhysicalChanAttributeInt32Array(
        const char channel[],
        const int32 attr,
        int32 value[],
        const uInt32 size
    ) override {
        MockAPI::GetPhysicalChanAttributeInt32Array(channel, attr, value, size);
        if (attr != DAQmx_PhysicalChan_AI_SupportedMeasTypes) return 0;
        if (size == 0) return 1;
        value[0] = DAQmx_Val_Voltage;
        return 0;
    }

    int32 CreateAIVoltageChan(
        TaskHandle task,
        const char physicalChannel[],
        const char nameToAssignToChannel[],
        const int32 terminalConfig,
        const float64 minVal,
        const float64 maxVal,
        const int32 units,
        const char customScaleName[]
    ) override {
        MockAPI::CreateAIVoltageChan(
            task,
            physicalChannel,
            nameToAssignToChannel,
            terminalConfig,
            minVal,
            maxVal,
            units,
            customScaleName
        );
        return this->readback_failing ? DAQmxErrorInvalidDeviceID : 0;
    }

    int32 GetChanAttributeInt32(
        TaskHandle task,
        const char channel[],
        const int32 attr,
        int32 *value
    ) override {
        MockAPI::GetChanAttributeInt32(task, channel, attr, value);
        *value = DAQmx_Val_Diff;
        return 0;
    }

    /// @brief returns how many times the scanner read the product category, which it
    /// reads once per hardware read.
    [[nodiscard]] std::size_t reads() const {
        return static_cast<std::size_t>(std::ranges::count_if(
            this->calls_to("GetDeviceAttributeInt32"),
            [](const nlohmann::json &call) {
                return call["args"]["attribute"] == DAQmx_Dev_ProductCategory;
            }
        ));
    }
};

/// @brief a scanner over one physical device and an NI-DAQmx API.
struct HardwareScanner {
    std::shared_ptr<FlakyAPI> dmx = std::make_shared<FlakyAPI>();
    std::string serial = unique_serial();
    CoreScanner core;

    HardwareScanner():
        core(
            std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{
                {this->serial, "NI PCIe-6363"},
            }),
            this->dmx
        ) {}

    /// @brief stores the device with the given hardware before the scanner starts, as
    /// the Core holds it when the Driver restarts.
    void store(const std::optional<::synnax::ni::device::Hardware> &hardware) {
        std::vector<synnax::ni::device::Device> devices{{
            .rack = this->core.rack.key,
            .name = make_unique_name("NI PCIe-6363"),
            .serial = this->serial,
            .resource_name = x::uuid::create().to_string(),
            .alias = "Dev1",
            .model = "PCIe-6363",
            .hardware = hardware,
        }};
        ASSERT_NIL(this->core.client->ni.devices.create(devices));
        ASSERT_NIL(this->core.scanner.start());
    }

    /// @brief scans once and returns the stored hardware of the device.
    std::optional<::synnax::ni::device::Hardware> scan() {
        EXPECT_NIL(this->core.scanner.scan(common::ScannerContext{}));
        const auto devices = this->core.devices();
        EXPECT_EQ(devices.size(), 1);
        if (devices.empty()) return std::nullopt;
        return devices[0].hardware;
    }
};

/// @brief returns hardware with one voltage port that accepts RSE and Diff.
::synnax::ni::device::Hardware
analog_input_hardware(const std::optional<std::string> &default_terminal_config) {
    return {
        .analog_inputs = {{
            .port = 0,
            .terminal_configs = {"RSE", "Diff"},
            .default_terminal_config = default_terminal_config,
            .types = {"ai_voltage"},
        }},
    };
}

/// @brief it should read the hardware of a new device once, then keep the stored value.
TEST(ScannerTest, testReadsHardwareOnce) {
    HardwareScanner s;
    EXPECT_TRUE(s.scan().has_value());
    EXPECT_TRUE(s.scan().has_value());
    EXPECT_EQ(s.dmx->reads(), 1);
}

/// @brief it should not read the hardware of a device whose stored record has it.
TEST(ScannerTest, testSkipsReadWhenStoredRecordHasHardware) {
    HardwareScanner s;
    s.store(::synnax::ni::device::Hardware{});
    EXPECT_TRUE(s.scan().has_value());
    EXPECT_EQ(s.dmx->reads(), 0);
}

/// @brief it should read the hardware of a device whose stored record lacks it.
TEST(ScannerTest, testReadsWhenStoredRecordLacksHardware) {
    HardwareScanner s;
    s.store(std::nullopt);
    EXPECT_TRUE(s.scan().has_value());
    EXPECT_EQ(s.dmx->reads(), 1);
}

/// @brief it should keep stored hardware when no port needs a default terminal
/// configuration read back.
TEST(ScannerTest, testKeepsCompleteEarlierHardware) {
    HardwareScanner s;
    s.store(analog_input_hardware("Diff"));
    EXPECT_EQ(s.scan().value().analog_inputs.at(0).default_terminal_config, "Diff");
    EXPECT_EQ(s.dmx->reads(), 0);
}

/// @brief it should read again when stored hardware lacks a default terminal
/// configuration that the port needs.
TEST(ScannerTest, testRereadsIncompleteEarlierHardware) {
    HardwareScanner s;
    s.store(analog_input_hardware(std::nullopt));
    s.scan();
    EXPECT_EQ(s.dmx->reads(), 1);
}

/// @brief it should keep a device whose hardware read fails, and read again on the next
/// scan.
TEST(ScannerTest, testRetriesFailedHardwareRead) {
    HardwareScanner s;
    s.dmx->failing = true;
    EXPECT_FALSE(s.scan().has_value());
    s.dmx->failing = false;
    EXPECT_TRUE(s.scan().has_value());
    EXPECT_EQ(s.dmx->reads(), 2);
}

const std::string READBACK_WARNING = "failed to read the default terminal "
                                     "configuration of some ports of Dev1";

/// @brief it should store the rest of the hardware when the default of a port fails to
/// read back, and warn about it.
TEST(ScannerTest, testStoresIncompleteHardware) {
    HardwareScanner s;
    s.dmx->has_analog_input = true;
    s.dmx->readback_failing = true;
    CaptureSink sink;
    const auto hw = s.scan().value();
    ASSERT_EQ(hw.analog_inputs.size(), 1);
    EXPECT_EQ(
        hw.analog_inputs[0].terminal_configs,
        std::vector<std::string>({"RSE", "Diff"})
    );
    EXPECT_FALSE(hw.analog_inputs[0].default_terminal_config.has_value());
    EXPECT_EQ(sink.warnings(READBACK_WARNING), 1);
}

/// @brief it should read incomplete hardware again on each scan, and warn only once.
TEST(ScannerTest, testRetriesIncompleteHardware) {
    HardwareScanner s;
    s.dmx->has_analog_input = true;
    s.dmx->readback_failing = true;
    CaptureSink sink;
    for (int i = 0; i < 3; i++)
        s.scan();
    EXPECT_EQ(s.dmx->reads(), 3);
    EXPECT_EQ(sink.warnings(READBACK_WARNING), 1);
    EXPECT_EQ(sink.count(READBACK_WARNING), 2);
}

/// @brief it should complete the stored hardware when a later read succeeds, then stop
/// reading it.
TEST(ScannerTest, testCompletesHardwareOnLaterRead) {
    HardwareScanner s;
    s.dmx->has_analog_input = true;
    s.dmx->readback_failing = true;
    s.scan();
    s.dmx->readback_failing = false;
    EXPECT_EQ(s.scan().value().analog_inputs.at(0).default_terminal_config, "Diff");
    s.scan();
    EXPECT_EQ(s.dmx->reads(), 2);
}

/// @brief a scanner whose NI-DAQmx library is too old until old is false.
struct OldLibraryScanner {
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    synnax::rack::Rack rack = create_rack(*this->client);
    bool old = true;
    Scanner scanner;

    explicit OldLibraryScanner(const std::vector<FakeAPI::Resource> &resources):
        scanner(
            loaded(std::make_shared<FakeAPI>(resources)),
            std::make_shared<x::lib::Lazy<daqmx::SugaredAPI>>(
                [this]()
                    -> std::pair<std::shared_ptr<daqmx::SugaredAPI>, x::errors::Error> {
                    if (this->old)
                        return {
                            nullptr,
                            driver::errors::old_lib(
                                daqmx::LIBRARY_INFO,
                                "DAQmxTaskControl"
                            )
                        };
                    return {
                        std::make_shared<daqmx::SugaredAPI>(
                            std::make_shared<daqmx::MockAPI>()
                        ),
                        x::errors::NIL
                    };
                }
            ),
            scan_config(),
            synnax::task::Task{.rack = this->rack.key},
            std::make_unique<Resources>(
                std::make_unique<ChassisStore>(this->client),
                std::make_unique<DeviceStore>(this->client),
                this->rack.key
            )
        ) {}
};

/// @brief it should report an NI-DAQmx library that is too old on a scan that finds no
/// devices.
TEST(ScannerTest, testReportsOldLibraryWithoutDevices) {
    OldLibraryScanner s({});
    const auto err = s.scanner.scan(common::ScannerContext{});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_TRUE(err.data().contains("too old"));
    s.old = false;
    ASSERT_NIL(s.scanner.scan(common::ScannerContext{.count = 1}));
}

/// @brief it should save the devices it finds when the NI-DAQmx library is too old.
TEST(ScannerTest, testStoresDevicesWithOldLibrary) {
    OldLibraryScanner s({{unique_serial(), "NI 9485"}});
    ASSERT_OCCURRED_AS(
        s.scanner.scan(common::ScannerContext{}),
        common::PARTIAL_SCAN_ERROR
    );
    const auto devices = ASSERT_NIL_P(
        s.client->ni.devices.retrieve(synnax::ni::device::Where{.rack = s.rack.key})
    );
    EXPECT_EQ(devices.size(), 1);
}

/// @brief it should start the scanner without the System Configuration library, warn
/// while the library does not load, and clear the warning on the first scan after it
/// loads.
TEST(ScannerTest, testWarnsUntilLibraryLoads) {
    x::breaker::Breaker cancel;
    std::atomic<int> loads = 0;
    Factory factory(
        []() -> std::pair<std::shared_ptr<daqmx::SugaredAPI>, x::errors::Error> {
            return {
                std::make_shared<daqmx::SugaredAPI>(std::make_shared<daqmx::MockAPI>()),
                x::errors::NIL
            };
        },
        [&loads]() -> std::pair<std::shared_ptr<syscfg::SugaredAPI>, x::errors::Error> {
            if (loads++ == 0)
                return {nullptr, driver::errors::missing_lib(syscfg::LIBRARY_INFO)};
            return {
                std::make_shared<syscfg::SugaredAPI>(
                    std::make_shared<FakeAPI>(std::vector<FakeAPI::Resource>{})
                ),
                x::errors::NIL
            };
        },
        nullptr
    );
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = create_rack(*client);
    const auto ctx = std::make_shared<task::MockContext>(
        client,
        ::driver::outbox::testutil::open({})
    );
    cancel.start();
    auto [scan_task, handled] = factory.configure_task(
        ctx,
        synnax::task::Task{
            .rack = rack.key,
            .name = "NI Scanner",
            .type = SCAN_TASK_TYPE,
            .config = {{"rate", 1}},
        },
        task::NO_COMMAND,
        cancel
    );
    cancel.stop();
    ASSERT_TRUE(handled);
    ASSERT_NE(scan_task, nullptr);
    x::defer::defer stop([&] { scan_task->stop(false); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        4,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    scan_task->stop(false);
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(statuses[0].message, "Starting task");
    EXPECT_EQ(statuses[1].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(statuses[1].message, "Started scan task");
    EXPECT_EQ(statuses[2].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(statuses[2].message, "Failed to scan for devices");
    EXPECT_EQ(
        statuses[2].description,
        "National Instruments System Configuration library is not installed. Download "
        "here: https://www.ni.com/en/support/downloads/drivers/"
        "download.system-configuration.html."
    );
    EXPECT_EQ(statuses[3].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(statuses[3].message, "Scan task running");
}
}
