// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words dacs libfake libold ljmapi

#include <array>
#include <functional>
#include <map>
#include <memory>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/labjack/device/device.h"
#include "driver/labjack/device/fake_ljm.h"

namespace driver::labjack::device {
const auto FAKE_FAILURE = ljm::CRITICAL_ERROR.sub("FAKE_FAILURE");
const int WORKING_HANDLE = 0;

/// @brief keeps the library loaded until the process ends. On macOS, AddressSanitizer
/// can keep the redzones of a library that unloaded, and then reports a false overflow
/// in a different library that loads at its address.
/// @returns the path of the library.
const std::string &keep_loaded(const std::string &path) {
    static std::map<std::string, x::lib::Shared> libs;
    const auto lib = libs.try_emplace(path, path).first;
    lib->second.load();
    return lib->first;
}

/// @brief returns the LJM API over the fake library.
std::shared_ptr<ljm::API> open_fake_api() {
    return ASSERT_NIL_P(
        ljm::API::load(keep_loaded("./driver/labjack/device/libfake_ljm.so"))
    );
}

/// @brief it should refuse a library that lacks a function, and name the function.
TEST(LJMAPITest, testRefusesOldLibrary) {
    const auto [api, err] = ljm::API::load(
        keep_loaded("./driver/labjack/device/libold_ljm.so")
    );
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_THAT(err.data(), ::testing::HasSubstr("LJM_TCVoltsToTemp"));
    EXPECT_EQ(api, nullptr);
}

/// @brief returns the values of DAC0 and DAC1.
std::vector<double> read_dacs(const LJMDevice &dev) {
    std::array<const char *, 2> names = {"DAC0", "DAC1"};
    std::vector<double> values(names.size());
    int error_index = 0;
    EXPECT_NIL(
        dev.e_read_names(names.size(), names.data(), values.data(), &error_index)
    );
    return values;
}

/// @brief starts a stream on the device.
x::errors::Error start_stream(
    const LJMDevice &dev,
    const std::function<x::errors::Error()> &configure = [] { return x::errors::NIL; }
) {
    double scan_rate = 1000;
    return dev.e_stream_start(1, 0, nullptr, &scan_rate, configure);
}

/// @brief it should write registers by name and by address.
TEST(LJMDeviceTest, testWritesRegisters) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    std::array<const char *, 2> names = {"DAC0", "DAC1"};
    std::array<int, 2> addresses = {};
    std::array<int, 2> types = {};
    int error_index = 0;
    ASSERT_NIL(dev.names_to_addrs(2, names.data(), addresses.data(), types.data()));
    EXPECT_EQ(addresses, (std::array<int, 2>{DAC0_ADDRESS, DAC1_ADDRESS}));

    std::array<double, 2> values = {1, 2};
    ASSERT_NIL(dev.e_write_names(2, names.data(), values.data(), &error_index));
    EXPECT_EQ(read_dacs(dev), std::vector<double>({1, 2}));
    ASSERT_NIL(dev.e_write_name("DAC1", WRITE_VALUE));
    EXPECT_EQ(read_dacs(dev), std::vector<double>({1, WRITE_VALUE}));

    values = {4, 5};
    ASSERT_NIL(dev.e_write_addrs(
        2,
        addresses.data(),
        types.data(),
        values.data(),
        &error_index
    ));
    EXPECT_EQ(read_dacs(dev), std::vector<double>({4, 5}));
    ASSERT_NIL(dev.e_write_addr(DAC0_ADDRESS, LJM_FLOAT32, 6));
    EXPECT_EQ(read_dacs(dev), std::vector<double>({6, 5}));
}

/// @brief it should convert a thermocouple voltage with the cold junction temperature.
TEST(LJMDeviceTest, testConvertsThermocoupleVoltage) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    double temp_k = 0;
    ASSERT_NIL(dev.tc_volts_to_temp(LJM_ttK, 0.5, 300, &temp_k));
    EXPECT_EQ(temp_k, 300.5);
}

/// @brief it should read the version of the library.
TEST(LJMDeviceTest, testReadsLibraryVersion) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    double version = 0;
    ASSERT_NIL(dev.ljm_version(&version));
    EXPECT_EQ(version, READ_VALUE);
}

/// @brief it should refuse a second stream, tell the user what to do, and allow a new
/// stream after a stop.
TEST(LJMDeviceTest, testSecondStreamStartIsRefused) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    ASSERT_NIL(start_stream(dev));
    const auto err = start_stream(dev);
    ASSERT_OCCURRED_AS(err, ljm::STREAM_IS_ACTIVE);
    EXPECT_THAT(
        err.data(),
        ::testing::HasSubstr("Add these channels to the running task.")
    );
    ASSERT_NIL(dev.e_stream_stop());
    ASSERT_NIL(start_stream(dev));
}

/// @brief it should leave the device untouched when it refuses a stream.
TEST(LJMDeviceTest, testRefusedStartDoesNotConfigure) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    ASSERT_NIL(start_stream(dev));
    bool configured = false;
    ASSERT_OCCURRED_AS(
        start_stream(
            dev,
            [&configured] {
                configured = true;
                return x::errors::NIL;
            }
        ),
        ljm::STREAM_IS_ACTIVE
    );
    EXPECT_FALSE(configured);
}

/// @brief it should allow a new stream after a configure that failed.
TEST(LJMDeviceTest, testFailedConfigureAllowsNextStart) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    ASSERT_OCCURRED_AS(start_stream(dev, [] { return FAKE_FAILURE; }), FAKE_FAILURE);
    ASSERT_NIL(start_stream(dev));
}

/// @brief it should attempt a new stream after a start that failed.
TEST(LJMDeviceTest, testFailedStartAllowsNextStart) {
    const LJMDevice dev(open_fake_api(), FAILING_START_HANDLE);
    ASSERT_OCCURRED_AS(start_stream(dev), FAKE_FAILURE);
    ASSERT_OCCURRED_AS(start_stream(dev), FAKE_FAILURE);
}

/// @brief it should allow a new stream after a stop that failed.
TEST(LJMDeviceTest, testFailedStopAllowsNextStart) {
    const LJMDevice dev(open_fake_api(), FAILING_STOP_HANDLE);
    ASSERT_NIL(start_stream(dev));
    ASSERT_OCCURRED_AS(dev.e_stream_stop(), FAKE_FAILURE);
    ASSERT_NIL(start_stream(dev));
}

/// @brief it should wait one poll interval after each read that finds no scans, and
/// return the scans once they arrive.
TEST(LJMDeviceTest, testStreamReadWaitsForScans) {
    const LJMDevice dev(open_fake_api(), LATE_SCANS_HANDLE);
    ASSERT_NIL(start_stream(dev));
    double value = 0;
    int dev_backlog = 0;
    int ljm_backlog = 0;
    x::breaker::Breaker breaker;
    breaker.start();
    x::defer::defer stop_breaker([&] { breaker.stop(); });
    const auto start = x::telem::Timestamp::now();
    ASSERT_NIL(dev.e_stream_read(&value, &dev_backlog, &ljm_backlog, breaker));
    EXPECT_GE(
        x::telem::Timestamp::now() - start,
        STREAM_POLL_INTERVAL * LATE_SCANS_EMPTY_READS
    );
    EXPECT_EQ(value, READ_VALUE);
}

/// @brief it should report a lost stream.
TEST(LJMDeviceTest, testStreamReadReportsLostStream) {
    const LJMDevice dev(open_fake_api(), LOST_STREAM_HANDLE);
    ASSERT_NIL(start_stream(dev));
    double value = 0;
    int dev_backlog = 0;
    int ljm_backlog = 0;
    x::breaker::Breaker breaker;
    breaker.start();
    x::defer::defer stop_breaker([&] { breaker.stop(); });
    ASSERT_OCCURRED_AS(
        dev.e_stream_read(&value, &dev_backlog, &ljm_backlog, breaker),
        ljm::UNREACHABLE
    );
}

/// @brief it should stop waiting for scans when the breaker stops.
TEST(LJMDeviceTest, testStreamReadStopsWithBreaker) {
    const LJMDevice dev(open_fake_api(), STALLED_STREAM_HANDLE);
    ASSERT_NIL(start_stream(dev));
    x::lib::Shared lib("./driver/labjack/device/libfake_ljm.so");
    ASSERT_TRUE(lib.load());
    const auto wait_for_stalled_read = reinterpret_cast<bool (*)()>(
        const_cast<void *>(lib.get_func_ptr(WAIT_FOR_STALLED_READ))
    );
    ASSERT_NE(wait_for_stalled_read, nullptr);
    x::breaker::Breaker breaker;
    breaker.start();
    bool stalled = false;
    std::thread stopper([&] {
        stalled = wait_for_stalled_read();
        breaker.stop();
    });
    double value = 0;
    int dev_backlog = 0;
    int ljm_backlog = 0;
    const auto start = x::telem::Timestamp::now();
    const auto err = dev.e_stream_read(&value, &dev_backlog, &ljm_backlog, breaker);
    const auto elapsed = x::telem::Timestamp::now() - start;
    stopper.join();
    EXPECT_TRUE(stalled);
    ASSERT_OCCURRED_AS(err, driver::errors::NOMINAL_SHUTDOWN_ERROR);
    EXPECT_LT(elapsed, x::telem::SECOND);
}

/// @brief it should keep the value of a read that warns of a default calibration, and
/// report the calibration as invalid from then on.
TEST(LJMDeviceTest, testReadWarnsOfDefaultCalibration) {
    const LJMDevice dev(open_fake_api(), DEFAULT_CALIBRATION_HANDLE);
    EXPECT_FALSE(dev.calibration_invalid());
    double value = 0;
    ASSERT_NIL(dev.e_read_name("AIN0", &value));
    EXPECT_EQ(value, READ_VALUE);
    EXPECT_TRUE(dev.calibration_invalid());
    ASSERT_NIL(start_stream(dev));
    EXPECT_TRUE(dev.calibration_invalid());
}

/// @brief it should pass the value to the library, and return the error of a write
/// that fails.
TEST(LJMDeviceTest, testWriteName) {
    const LJMDevice dev(open_fake_api(), WORKING_HANDLE);
    ASSERT_NIL(dev.e_write_name("DAC0", WRITE_VALUE));
    ASSERT_OCCURRED_AS(dev.e_write_name("DAC0", WRITE_VALUE + 1), FAKE_FAILURE);
}

/// @brief it should open a device whose open warns of a default calibration, and report
/// the calibration as invalid.
TEST(LJMManagerTest, testOpenWarnsOfDefaultCalibration) {
    LJMManager manager(open_fake_api());
    const auto dev = ASSERT_NIL_P(manager.acquire(DEFAULT_CALIBRATION_SERIAL));
    ASSERT_NE(dev, nullptr);
    EXPECT_TRUE(dev->calibration_invalid());
}

/// @brief it should list the devices that the library finds.
TEST(LJMManagerTest, testListsDevices) {
    LJMManager manager(open_fake_api());
    int found = 0;
    std::array<int, LJM_LIST_ALL_SIZE> dev_types = {};
    std::array<int, LJM_LIST_ALL_SIZE> conn_types = {};
    std::array<int, LJM_LIST_ALL_SIZE> serials = {};
    std::array<int, LJM_LIST_ALL_SIZE> ips = {};
    ASSERT_NIL(manager.list_all(
        LJM_dtANY,
        LJM_ctANY,
        &found,
        dev_types.data(),
        conn_types.data(),
        serials.data(),
        ips.data()
    ));
    EXPECT_EQ(found, 1);
    EXPECT_EQ(serials[0], LISTED_SERIAL);
}

/// @brief it should report a lost connection as unreachable, with one message for
/// every cause.
TEST(ParseErrorTest, testLostConnectionIsUnreachable) {
    const auto api = open_fake_api();
    for (const auto code:
         {LJME_DEVICE_NOT_FOUND,
          LJME_RECONNECT_FAILED,
          LJME_NO_RESPONSE_BYTES_RECEIVED}) {
        const auto err = ljm::parse_error(api, code);
        ASSERT_OCCURRED_AS(err, ljm::UNREACHABLE);
        EXPECT_EQ(err.data(), ljm::UNREACHABLE_MESSAGE);
    }
}

/// @brief it should report an error that a retry or a new stream clears as temporary.
TEST(ParseErrorTest, testRetryableErrorIsTemporary) {
    const auto api = open_fake_api();
    for (const auto code: {LJME_LJM_BUFFER_FULL, STREAM_BUFFER_FULL_CODE}) {
        const auto err = ljm::parse_error(api, code);
        ASSERT_OCCURRED_AS(err, ljm::TEMPORARY_ERROR);
        EXPECT_FALSE(err.matches(ljm::UNREACHABLE));
    }
}

/// @brief it should ignore a warning after which the operation still ran.
TEST(ParseErrorTest, testWarningIsNil) {
    const auto api = open_fake_api();
    ASSERT_NIL(ljm::parse_error(api, LJME_USING_DEFAULT_CALIBRATION));
    ASSERT_NIL(ljm::parse_error(api, LJME_DEBUG_LOG_FAILURE));
}

/// @brief it should report a configuration error, and a warning that skipped part of
/// the operation, as critical.
TEST(ParseErrorTest, testOtherErrorsAreCritical) {
    const auto api = open_fake_api();
    for (const auto code:
         {LJME_INVALID_ADDRESS, LJME_FRAMES_OMITTED_DUE_TO_PACKET_SIZE})
        ASSERT_OCCURRED_AS(ljm::parse_error(api, code), ljm::CRITICAL_ERROR);
}
}
