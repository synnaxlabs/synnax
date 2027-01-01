// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { id, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Logix } from "@/feature/logix";

const { READ_SCHEMAS, WRITE_SCHEMAS, deployReadConfigZ, deployWriteConfigZ } =
  Logix.Task;

const createRead = (fields: Partial<Logix.Task.ReadChannel> = {}) =>
  logix.readChannelZ.parse({ key: id.create(), tag: "Rate", ...fields });

const createWrite = (fields: Partial<Logix.Task.WriteChannel> = {}) =>
  logix.writeChannelZ.parse({ key: id.create(), tag: "Rate", ...fields });

const readIssues = (channels: Logix.Task.ReadChannel[]) =>
  issuesOf(
    deployReadConfigZ.safeParse(
      READ_SCHEMAS.config.parse({ device: uuid.create(), channels }),
    ),
  );

const writeIssues = (channels: Logix.Task.WriteChannel[]) =>
  issuesOf(
    deployWriteConfigZ.safeParse(
      WRITE_SCHEMAS.config.parse({ device: uuid.create(), channels }),
    ),
  );

const issuesOf = ({ error }: z.ZodSafeParseResult<unknown>) =>
  (error?.issues ?? []).map(({ message, path }) => ({ message, path }));

describe("deploy checks of a Logix task", () => {
  it("should require a tag on each enabled channel", () => {
    const issue = { message: "Tag is required", path: ["channels", 1, "tag"] };
    expect(readIssues([createRead(), createRead({ tag: "" })])).toEqual([issue]);
    expect(writeIssues([createWrite(), createWrite({ tag: "" })])).toEqual([issue]);
  });

  it("should not require a tag on a disabled channel", () => {
    const disabled = { tag: "", disabled: true };
    expect(readIssues([createRead(), createRead(disabled)])).toEqual([]);
    expect(writeIssues([createWrite(), createWrite(disabled)])).toEqual([]);
  });

  it("should refuse a second write of a tag, whatever its case", () => {
    expect(
      writeIssues([createWrite({ tag: "Rate" }), createWrite({ tag: "RATE" })]),
    ).toEqual([
      {
        message: "Another channel writes the same tag",
        path: ["channels", 1, "tag"],
      },
    ]);
  });

  it("should allow a second write of a tag that is disabled", () => {
    expect(writeIssues([createWrite(), createWrite({ disabled: true })])).toEqual([]);
  });

  it("should allow two reads of a tag", () => {
    expect(readIssues([createRead(), createRead()])).toEqual([]);
  });

  it("should name the tags of two reads on one channel", () => {
    const message =
      "Rate and Level both use one channel. Give each its own channel, or switch one " +
      "off, then deploy the task.";
    expect(
      readIssues([
        createRead({ channel: 5 }),
        createRead({ tag: "Level", channel: 5 }),
      ]),
    ).toEqual([
      { message, path: ["channels", 0, "channel"] },
      { message, path: ["channels", 1, "channel"] },
    ]);
  });
});
