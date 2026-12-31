// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

namespace driver::labjack::device {
/// @brief a device handle whose stream starts fail in the fake LJM library.
constexpr int FAILING_START_HANDLE = 1;
/// @brief a device handle whose stream stops fail in the fake LJM library.
constexpr int FAILING_STOP_HANDLE = 2;
/// @brief an error code that the fake library names STREAM_BUFFER_FULL, a device error.
constexpr int STREAM_BUFFER_FULL_CODE = 2900;
/// @brief a device handle whose reads return LJME_USING_DEFAULT_CALIBRATION.
constexpr int DEFAULT_CALIBRATION_HANDLE = 3;
/// @brief a serial number whose open returns LJME_USING_DEFAULT_CALIBRATION.
constexpr const char *DEFAULT_CALIBRATION_SERIAL = "470000003";
/// @brief the value that every read of the fake library returns.
constexpr double READ_VALUE = 1.5;
/// @brief the addresses of the registers that the fake library keeps.
constexpr int DAC0_ADDRESS = 1000;
constexpr int DAC1_ADDRESS = 1002;
/// @brief the serial number of the one device that the fake library lists.
constexpr int LISTED_SERIAL = 470000001;
/// @brief the only value that the fake LJM_eWriteName accepts.
constexpr double WRITE_VALUE = 2.5;
/// @brief a device handle whose first LATE_SCANS_EMPTY_READS stream reads return
/// LJME_NO_SCANS_RETURNED.
constexpr int LATE_SCANS_HANDLE = 4;
constexpr int LATE_SCANS_EMPTY_READS = 3;
/// @brief a device handle whose first stream read returns LJME_NO_SCANS_RETURNED, and
/// whose next reads return LJME_NO_RESPONSE_BYTES_RECEIVED.
constexpr int LOST_STREAM_HANDLE = 5;
/// @brief a device handle whose first STALLED_STREAM_EMPTY_READS stream reads return
/// LJME_NO_SCANS_RETURNED, for at least five seconds.
constexpr int STALLED_STREAM_HANDLE = 6;
constexpr int STALLED_STREAM_EMPTY_READS = 5000;
/// @brief the name of a fake function, bool(), that blocks until a stream read of
/// STALLED_STREAM_HANDLE returns no scans. It returns false if none does in 5 seconds.
constexpr const char *WAIT_FOR_STALLED_READ = "Fake_WaitForStalledRead";
}
