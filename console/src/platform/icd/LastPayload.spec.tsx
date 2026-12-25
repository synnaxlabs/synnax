// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const FIELD = "6f1c3a4e-2b7d-4c1e-9a8f-0d2e5b6c7a81";

const createPayload = (prefix: string, tag: string): icd.TextPayload => ({
  format: "text",
  delimiter: ",",
  prefix,
  fields: [
    {
      key: FIELD,
      name: "value",
      encoding: "tagged",
      tag,
      scale: 1,
      offset: 0,
      units: "",
    },
  ],
});

const createState = (line: string): ICD.LastPayloadState => ({
  result: Flux.successResult(
    "listen",
    {
      sample: {
        time: TimeStamp.now(),
        format: "text",
        payload: line,
        truncated: false,
      },
    },
    undefined as never,
  ),
  settling: false,
  listen: () => {},
});

const renderLine = (line: string, payload: icd.TextPayload): void => {
  render(
    <ICD.LastPayload
      state={createState(line)}
      payload={payload}
      field={FIELD}
      pendingMessage="Listening"
      emptyMessage="No message"
    />,
  );
};

const markedPart = (): string | null | undefined =>
  document.querySelector(".console-icd-last-payload__part.console--marked")
    ?.lastElementChild?.textContent;

describe("LastPayload", () => {
  describe("tagged text field", () => {
    it("should not read a tag from a part that ends inside the prefix", () => {
      renderLine("TEMP,T21.5", createPayload("TEMP", "T"));
      expect(markedPart()).toBe("1 · T");
      expect(screen.getByText("Last value 21.5")).toBeTruthy();
    });

    it("should read a tag from a part that holds the end of the prefix", () => {
      renderLine("T21.5,H40", createPayload("T", "T"));
      expect(markedPart()).toBe("0 · T");
      expect(screen.getByText("Last value 21.5")).toBeTruthy();
    });

    it("should read a tag from the first part when the line lacks the prefix", () => {
      renderLine("T21.5,H40", createPayload("TEMP", "T"));
      expect(markedPart()).toBe("0 · T");
    });
  });
});
