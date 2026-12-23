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

const createPayload = (fields: Partial<channel.Payload>): channel.Payload =>
  channel.payloadZ.parse({
    key: 2,
    name: "pressure",
    dataType: DataType.FLOAT64,
    ...fields,
  });

const TIME = createPayload({
  key: 1,
  name: "time",
  dataType: DataType.TIMESTAMP,
  isIndex: true,
});

const factsOf = (container: HTMLElement): string | null | undefined =>
  container.querySelector(".lyra-haul-preview__facts")?.textContent;

describe("Channel.HaulPreview", () => {
  it("should show the name and the data type of a stored channel", () => {
    const { container } = render(
      <Channel.HaulPreview channel={createPayload({ index: 1 })} />,
    );
    expect(screen.getByText("pressure")).toBeDefined();
    expect(factsOf(container)).toBe("float64");
  });

  it("should show an index channel as a timestamp channel", () => {
    const { container } = render(<Channel.HaulPreview channel={TIME} />);
    expect(factsOf(container)).toBe("Timestamp");
  });

  it("should name a calculated channel as calculated", () => {
    const calculated = createPayload({
      virtual: true,
      calculated: true,
    });
    const { container } = render(<Channel.HaulPreview channel={calculated} />);
    expect(factsOf(container)).toBe("float64·Calculated");
  });

  it("should name a virtual channel as virtual", () => {
    const virtual = createPayload({ virtual: true, dataType: DataType.FLOAT32 });
    const { container } = render(<Channel.HaulPreview channel={virtual} />);
    expect(factsOf(container)).toBe("float32·Virtual");
  });

  it("should stack with a count when the drag carries many channels", () => {
    const { container } = render(<Channel.HaulPreview channel={TIME} count={4} />);
    expect(container.querySelector(".lyra-haul-preview__count")?.textContent).toBe("4");
  });
});
