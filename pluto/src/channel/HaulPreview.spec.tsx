// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType } from "@synnaxlabs/client";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";

const createPayload = (fields: Partial<channel.Payload> = {}): channel.Payload =>
  channel.payloadZ.parse({
    key: 2,
    name: "pressure",
    dataType: DataType.FLOAT64,
    ...fields,
  });

const factsOf = (container: HTMLElement): string | null | undefined =>
  container.querySelector(".lyra-haul-preview__facts")?.textContent;

describe("Channel.HaulPreview", () => {
  it.each([
    ["a stored channel", {}, "float64"],
    ["a timestamp channel", { dataType: DataType.TIMESTAMP }, "Timestamp"],
    ["a calculated channel", { virtual: true, calculated: true }, "float64·Calculated"],
    [
      "a virtual channel",
      { virtual: true, dataType: DataType.FLOAT32 },
      "float32·Virtual",
    ],
  ])("should show the name and the facts of %s", (_, fields, facts) => {
    const { container } = render(
      <Channel.HaulPreview channel={createPayload(fields)} />,
    );
    expect(screen.getByText("pressure")).toBeDefined();
    expect(factsOf(container)).toBe(facts);
  });

  it("should stack with a count when the drag carries many channels", () => {
    const { container } = render(
      <Channel.HaulPreview channel={createPayload()} count={4} />,
    );
    expect(container.querySelector(".lyra-haul-preview__count")?.textContent).toBe("4");
  });
});
