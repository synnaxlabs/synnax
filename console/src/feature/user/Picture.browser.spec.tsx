// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { avatar, Synnax } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestUser,
} from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { User } from "@/feature/user";
import { Modals } from "@/platform/modals";
import {
  clickAndSettle,
  createConsoleWrapper,
  getBySelector,
  interceptFilePicker,
} from "@/testutil";

const client = createTestClient();

const UPLOAD = "Upload picture";
const CHANGE = "Change picture";

type RGB = [number, number, number];

const RED: RGB = [255, 0, 0];
const GREEN: RGB = [0, 255, 0];
const BLUE: RGB = [0, 0, 255];

interface Band {
  color: RGB;
  size: number;
}

const BANDS: Band[] = [
  { color: RED, size: 200 },
  { color: GREEN, size: 200 },
  { color: BLUE, size: 200 },
];

/** Draws the bands from left to right, 200 px tall. */
const createImage = async (bands: Band[], type: string): Promise<Blob> => {
  const canvas = new OffscreenCanvas(
    bands.reduce((sum, { size }) => sum + size, 0),
    200,
  );
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas");
  let x = 0;
  for (const { color, size } of bands) {
    ctx.fillStyle = `rgb(${color.join(",")})`;
    ctx.fillRect(x, 0, size, 200);
    x += size;
  }
  return await canvas.convertToBlob({ type, quality: 0.95 });
};

/** Adds the EXIF tag that a phone writes on a photo taken a quarter turn clockwise. */
const rotate = async (jpeg: Blob): Promise<Blob> => {
  // Marker, length, "Exif", a big-endian TIFF header, and one entry: orientation 6.
  const exif = [
    0xff, 0xe1, 0x00, 0x22, 0x45, 0x78, 0x69, 0x66, 0x00, 0x00, 0x4d, 0x4d, 0x00, 0x2a,
    0x00, 0x00, 0x00, 0x08, 0x00, 0x01, 0x01, 0x12, 0x00, 0x03, 0x00, 0x00, 0x00, 0x01,
    0x00, 0x06, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
  ];
  return new Blob([jpeg.slice(0, 2), new Uint8Array(exif), jpeg.slice(2)]);
};

/** Presses the button on the picture, which shows only an icon. */
const press = async (label: string): Promise<void> => {
  const button = await screen.findByLabelText(label);
  await act(async () => {
    fireEvent.click(button);
  });
};

/** The stored picture of the subject, with a reader for the color at a point. */
const readStored = async (stored: avatar.Avatar) => {
  if (stored.source !== "uploaded") throw new Error("expected a picture");
  const bitmap = await createImageBitmap(new Blob([stored.image]));
  const canvas = new OffscreenCanvas(bitmap.width, bitmap.height);
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas");
  ctx.drawImage(bitmap, 0, 0);
  // JPEG shifts a color a little, so round each channel to all or nothing.
  const colorAt = (x: number, y: number): RGB => {
    const [r, g, b] = ctx.getImageData(x, y, 1, 1).data;
    return [r, g, b].map((v) => (v > 127 ? 255 : 0)) as RGB;
  };
  return { width: bitmap.width, height: bitmap.height, colorAt };
};

describe("User.ProfileSettings picture", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  const open = async (linked = false) => {
    const role = await createEmptyRole(client);
    const {
      user: u,
      username,
      password,
    } = await createTestUser(client, {
      role: role.key,
      name: "Ada Lovelace",
    });
    const as: Synnax = createTestClientAs(username, password);
    // No provider backs the test Core, so the client reads a stand-in link.
    if (linked)
      vi.spyOn(as.auth.oidc, "retrieve").mockResolvedValue([
        {
          key: uuid.create(),
          user: u.key,
          issuer: "https://sso.example.com",
          account: "1234567890",
          label: "ada@example.com",
        },
      ]);
    const { wrapper } = await createConsoleWrapper({ client: as });
    const picker = interceptFilePicker();
    const { container } = await act(async () =>
      render(
        <>
          <User.ProfileSettings />
          <Modals.Stack />
        </>,
        { wrapper },
      ),
    );
    const retrieve = async () => await client.avatars.retrieve({ users: [u.key] });
    const pick = async (file: Blob, name = "me.jpg"): Promise<void> => {
      await act(async () => picker.selectFiles([new File([file], name)]));
    };
    const pickAndSave = async (file: Blob): Promise<void> => {
      await pick(file);
      await clickAndSettle("Save");
    };
    return { container, picker, pick, pickAndSave, retrieve };
  };

  it("should store the center of the picked photo", async () => {
    const { container, pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    await pickAndSave(await createImage(BANDS, "image/jpeg"));
    await screen.findByLabelText(CHANGE);
    expect(container.querySelector("img")).not.toBeNull();
    const [stored] = await retrieve();
    const { width, height, colorAt } = await readStored(stored);
    expect([width, height]).toEqual([256, 256]);
    expect([colorAt(8, 128), colorAt(128, 128), colorAt(247, 128)]).toEqual([
      GREEN,
      GREEN,
      GREEN,
    ]);
  });

  it("should store the center of a photo too large to hold in full", async () => {
    const { pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    const bands = BANDS.map(({ color }) => ({ color, size: 3000 }));
    await pickAndSave(await createImage(bands, "image/jpeg"));
    await screen.findByLabelText(CHANGE);
    const { colorAt } = await readStored((await retrieve())[0]);
    expect([colorAt(8, 128), colorAt(247, 128)]).toEqual([GREEN, GREEN]);
  });

  it("should store the part of the photo that the user frames", async () => {
    const { pick, retrieve } = await open();
    await press(UPLOAD);
    await pick(await createImage(BANDS, "image/jpeg"));
    const photo = await screen.findByRole("group", { name: "Picture" });
    // Each press moves the photo right by a tenth of the frame, up to its left edge.
    for (let i = 0; i < 10; i++)
      fireEvent.keyDown(photo, { key: "ArrowRight", shiftKey: true });
    await clickAndSettle("Save");
    await screen.findByLabelText(CHANGE);
    const { colorAt } = await readStored((await retrieve())[0]);
    expect([colorAt(8, 128), colorAt(247, 128)]).toEqual([RED, RED]);
  });

  it("should store the photo as the user rotates it", async () => {
    const { pick, retrieve } = await open();
    await press(UPLOAD);
    await pick(
      await createImage(
        [
          { color: RED, size: 100 },
          { color: BLUE, size: 100 },
        ],
        "image/jpeg",
      ),
    );
    await press("Rotate");
    await clickAndSettle("Save");
    await screen.findByLabelText(CHANGE);
    const { colorAt } = await readStored((await retrieve())[0]);
    expect([colorAt(20, 20), colorAt(235, 20)]).toEqual([RED, RED]);
    expect([colorAt(20, 235), colorAt(235, 235)]).toEqual([BLUE, BLUE]);
  });

  it("should keep the framed part through a rotation", async () => {
    const { pick, retrieve } = await open();
    await press(UPLOAD);
    await pick(await createImage(BANDS, "image/jpeg"));
    const photo = await screen.findByRole("group", { name: "Picture" });
    for (let i = 0; i < 10; i++)
      fireEvent.keyDown(photo, { key: "ArrowRight", shiftKey: true });
    await press("Rotate");
    await clickAndSettle("Save");
    await screen.findByLabelText(CHANGE);
    const { colorAt } = await readStored((await retrieve())[0]);
    expect([colorAt(128, 8), colorAt(128, 247)]).toEqual([RED, RED]);
  });

  it("should keep the picture when the user cancels the crop", async () => {
    const { pick, pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await press(CHANGE);
    await clickAndSettle("Upload new picture");
    await pick(await createImage([{ color: BLUE, size: 200 }], "image/png"));
    await clickAndSettle("Cancel");
    await waitFor(() => expect(screen.queryByText("Crop picture")).toBeNull());
    expect((await readStored((await retrieve())[0])).colorAt(128, 128)).toEqual(RED);
  });

  it("should turn a photo upright", async () => {
    const { pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    const sideways = await createImage(
      [
        { color: RED, size: 100 },
        { color: BLUE, size: 100 },
      ],
      "image/jpeg",
    );
    await pickAndSave(await rotate(sideways));
    await screen.findByLabelText(CHANGE);
    const { colorAt } = await readStored((await retrieve())[0]);
    // The left half of the stored bytes is the top half of the upright photo.
    expect([colorAt(20, 20), colorAt(235, 20)]).toEqual([RED, RED]);
    expect([colorAt(20, 235), colorAt(235, 235)]).toEqual([BLUE, BLUE]);
  });

  it("should replace a picture, then remove it", async () => {
    const { container, pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await press(CHANGE);
    await clickAndSettle("Upload new picture");
    await pickAndSave(await createImage([{ color: BLUE, size: 200 }], "image/png"));
    await expect
      .poll(async () => (await readStored((await retrieve())[0])).colorAt(128, 128))
      .toEqual(BLUE);
    await press(CHANGE);
    expect(await screen.findByRole("dialog", { name: "Picture" })).toBeTruthy();
    await clickAndSettle("Remove picture");
    await screen.findByLabelText(UPLOAD);
    expect(container.querySelector("img")).toBeNull();
    expect((await retrieve())[0].source).toEqual("removed");
  });

  it("should give the choice of picture back to a linked provider", async () => {
    const { container, pickAndSave, retrieve } = await open(true);
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await press(CHANGE);
    await clickAndSettle("Remove picture");
    await waitFor(() => expect(container.querySelector("img")).toBeNull());
    // A user who removed their picture can still take the provider's.
    await press(CHANGE);
    await screen.findByText("Upload picture");
    expect(screen.queryByText("Remove picture")).toBeNull();
    await clickAndSettle("Use picture from provider");
    await screen.findByText(/appears at your next login/);
    expect(await retrieve()).toEqual([]);
    expect(await screen.findByLabelText(UPLOAD)).toBeTruthy();
  });

  it("should offer no provider's picture to a user with no linked account", async () => {
    const { pickAndSave } = await open();
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await press(CHANGE);
    await screen.findByText("Remove picture");
    expect(screen.queryByText("Use picture from provider")).toBeNull();
  });

  it("should say when it cannot read a file, until a good one", async () => {
    const { pick, pickAndSave, retrieve } = await open();
    vi.spyOn(console, "error").mockImplementation(() => {});
    await press(UPLOAD);
    await pick(new Blob(["not a picture"]));
    await screen.findByText(/Cannot read that file/);
    expect(await retrieve()).toEqual([]);
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await screen.findByText("Other users see this picture beside your name.");
    expect(await screen.findByLabelText(CHANGE)).toBeTruthy();
  });

  it("should keep the picture when the user picks no file", async () => {
    const { picker, pickAndSave, retrieve } = await open();
    await press(UPLOAD);
    await pickAndSave(await createImage([{ color: RED, size: 200 }], "image/png"));
    await press(CHANGE);
    await clickAndSettle("Upload new picture");
    await act(async () => picker.cancel());
    expect(screen.getByLabelText(CHANGE)).toBeTruthy();
    expect((await retrieve())[0].source).toEqual("uploaded");
  });

  it("should hang the edit button over the lower right corner", async () => {
    const { container } = await open();
    const button = (await screen.findByLabelText(UPLOAD)).getBoundingClientRect();
    const picture = getBySelector(container, ".lyra-avatar").getBoundingClientRect();
    await waitFor(() => expect(picture.width).toBeGreaterThan(0));
    expect(button.right).toBeGreaterThan(picture.right);
    expect(button.bottom).toBeGreaterThan(picture.bottom);
    expect(button.left).toBeLessThan(picture.right);
    expect(button.top).toBeLessThan(picture.bottom);
  });
});
