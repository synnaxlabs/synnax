// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstring>

#include "driver/ni/daqmx/nidaqmx.h"

namespace {
constexpr const char *ERROR_TEXT = "Task specified is invalid.";
constexpr int32 ERROR_TEXT_SIZE = 27;

int32 check(TaskHandle task) {
    return task == nullptr ? DAQmxErrorInvalidTask : 0;
}
}

#pragma GCC visibility push(default)
extern "C" {
int32 __CFUNC DAQmxCreateTask(const char *, TaskHandle *task) {
    static int handle = 0;
    *task = &handle;
    return 0;
}

int32 __CFUNC DAQmxClearTask(TaskHandle task) {
    return check(task);
}

int32 __CFUNC DAQmxStartTask(TaskHandle task) {
    return check(task);
}

int32 __CFUNC DAQmxStopTask(TaskHandle task) {
    return check(task);
}

#ifndef OLD_LIBRARY
int32 __CFUNC DAQmxTaskControl(TaskHandle task, int32) {
    return check(task);
}
#endif

int32 __CFUNC DAQmxGetExtendedErrorInfo(char *buf, const uInt32 size) {
    if (size == 0) return ERROR_TEXT_SIZE;
    std::strncpy(buf, ERROR_TEXT, size);
    return 0;
}
}
#pragma GCC visibility pop
