// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma GCC visibility push(default)
extern "C" {
int DAQmxCreateTask(const char *, void **task) {
    *task = nullptr;
    return 0;
}

int DAQmxClearTask(void *) {
    return 0;
}

int DAQmxStartTask(void *) {
    return 0;
}

int DAQmxStopTask(void *) {
    return 0;
}

#ifndef OLD_LIBRARY
int DAQmxTaskControl(void *, int) {
    return 0;
}
#endif

int DAQmxGetExtendedErrorInfo(char *buf, unsigned int size) {
    if (size == 0) return 1;
    buf[0] = '\0';
    return 0;
}
}
#pragma GCC visibility pop
