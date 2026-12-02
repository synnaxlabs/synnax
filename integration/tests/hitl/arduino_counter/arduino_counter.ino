// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Sends the line "<count>,<millis>" every 10 ms at 9600 baud, the default of a Synnax
// serial port. The HITL cases on server-2 read it: a gap in the count is a lost line.

const unsigned long PERIOD_MS = 10;

unsigned long count = 0;
unsigned long next_ms = 0;

void setup() {
    Serial.begin(9600);
    next_ms = millis();
}

void loop() {
    const unsigned long now = millis();
    if ((long)(now - next_ms) < 0) return;
    next_ms += PERIOD_MS;
    Serial.print(count++);
    Serial.print(',');
    Serial.println(now);
}
