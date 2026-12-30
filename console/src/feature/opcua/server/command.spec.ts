// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type opcua, TimeSpan } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { commandTimeout, readNodeTimeout } from "@/feature/opcua/server/command";
import { ZERO_FORM_VALUES } from "@/feature/opcua/server/form";

const connection = (
  clientTimeout: TimeSpan,
  readTimeout = new TimeSpan(ZERO_FORM_VALUES.connection.readNodeTimeout),
): opcua.server.Connection => ({
  ...ZERO_FORM_VALUES.connection,
  clientTimeout: Number(clientTimeout.valueOf()),
  readNodeTimeout: Number(readTimeout.valueOf()),
});

describe("commandTimeout", () => {
  it("should wait twice the client timeout and a margin", () => {
    expect(commandTimeout(connection(TimeSpan.milliseconds(100))).valueOf()).toEqual(
      TimeSpan.milliseconds(2200).valueOf(),
    );
  });
});

describe("readNodeTimeout", () => {
  it("should outlast the default node read timeout and two client timeouts", () => {
    expect(readNodeTimeout(connection(TimeSpan.seconds(5))).valueOf()).toEqual(
      TimeSpan.seconds(32).valueOf(),
    );
  });

  it("should grow with the client timeout", () => {
    expect(readNodeTimeout(connection(TimeSpan.seconds(10))).valueOf()).toEqual(
      TimeSpan.seconds(42).valueOf(),
    );
  });

  it("should grow with the node read timeout of the connection", () => {
    expect(
      readNodeTimeout(connection(TimeSpan.seconds(5), TimeSpan.seconds(60))).valueOf(),
    ).toEqual(TimeSpan.seconds(72).valueOf());
  });
});
