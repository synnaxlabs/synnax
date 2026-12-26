// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { DataType, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Framer } from "@/feature/framer";
import {
  findButton,
  getSwitch,
  type ModalOpenerHandle,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { pickOption } from "@/testutil";

const client = createTestClient();

const SAMPLES = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];

const openModal = async (c: Synnax | null = null): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(Framer.useDeleteDataModal, [], { client: c });
  await screen.findByText("Delete data");
  return handle;
};

const createStored = async (dataType: DataType): Promise<channel.Channel> =>
  await client.channels.create({ name: uniqueName("data"), dataType });

const createWritten = async (): Promise<channel.Channel> => {
  const data = await createStored(DataType.FLOAT64);
  await client.write(TimeStamp.seconds(1), {
    time: SAMPLES.map((i) => TimeStamp.seconds(i)),
    [data.key]: SAMPLES,
  });
  return data;
};

const selectChannel = async (name: string): Promise<void> => {
  fireEvent.click(screen.getByText("Select channels to delete"));
  await pickOption(name, "Search channels...");
};

const goToConfirmStep = async (): Promise<void> => {
  const next = findButton("Next");
  expect(next.className).not.toContain("lyra--disabled");
  await act(async () => {
    fireEvent.click(next);
  });
  await screen.findByText("Are you sure you want to delete this data?");
};

const expectDeleted = async (key: channel.Key): Promise<void> => {
  await waitFor(() =>
    expect(screen.queryByText("Are you sure you want to delete this data?")).toBeNull(),
  );
  await waitFor(async () => {
    const after = await client.read(TimeRange.MAX, key);
    expect(after.length).toEqual(0);
  });
};

describe("DeleteModal", () => {
  describe("form step", () => {
    it("should disable the Next button while no channels are selected", async () => {
      await openModal();
      await waitFor(() =>
        expect(findButton("Next").className).toContain("lyra--disabled"),
      );
    });

    it("should default to the full time range with no explicit bounds", async () => {
      await openModal();
      expect(getSwitch("From beginning of time").checked).toBe(true);
      expect(getSwitch("To end of time").checked).toBe(true);
      expect(screen.queryByText("From")).toBeNull();
      expect(screen.queryByText("To")).toBeNull();
    });

    it("should reveal the bound inputs when the checkboxes are unchecked", async () => {
      await openModal();
      fireEvent.click(getSwitch("From beginning of time"));
      expect(screen.getByText("From")).toBeTruthy();
      fireEvent.click(getSwitch("To end of time"));
      expect(screen.getByText("To")).toBeTruthy();
    });
  });

  describe("with test client", () => {
    it("should delete the channel's data through the confirm flow", async () => {
      const data = await createWritten();
      const before = await client.read(TimeRange.MAX, data.key);
      expect(before.data.length).toEqual(SAMPLES.length);

      await openModal(client);
      await selectChannel(data.name);
      await goToConfirmStep();

      await act(async () => {
        fireEvent.click(findButton("Delete"));
      });
      await expectDeleted(data.key);
    });

    it("should delete on the shortcut the confirm step advertises", async () => {
      const data = await createWritten();
      await openModal(client);
      await selectChannel(data.name);
      await goToConfirmStep();
      await act(async () => {
        pressSubmit();
      });
      await expectDeleted(data.key);
    });

    describe("for video", () => {
      const KEPT = /^Video channels keep the frames/;

      it("should say that it keeps frames only when the time range has an end", async () => {
        const video = await createStored(DataType.VIDEO);
        await openModal(client);
        await selectChannel(video.name);
        fireEvent.click(getSwitch("To end of time"));
        await goToConfirmStep();
        await screen.findByText(KEPT);
        fireEvent.click(findButton("Back"));
        await screen.findByText("Delete data");
        fireEvent.click(getSwitch("To end of time"));
        await goToConfirmStep();
        expect(screen.queryByText(KEPT)).toBeNull();
      });

      it("should not say so for channels with no video", async () => {
        const data = await createStored(DataType.FLOAT64);
        await openModal(client);
        await selectChannel(data.name);
        fireEvent.click(getSwitch("To end of time"));
        await goToConfirmStep();
        await act(async () => {});
        expect(screen.queryByText(KEPT)).toBeNull();
      });
    });

    it("should preserve the selection and delete nothing when backing out of the confirmation", async () => {
      const data = await createWritten();
      await openModal(client);
      await selectChannel(data.name);
      await goToConfirmStep();

      await act(async () => {
        fireEvent.click(findButton("Back"));
      });
      await screen.findByText("Delete data");
      expect(screen.getByText(data.name)).toBeTruthy();
      expect(findButton("Next").className).not.toContain("lyra--disabled");

      const after = await client.read(TimeRange.MAX, data.key);
      expect(after.data.length).toEqual(SAMPLES.length);
    });
  });
});
