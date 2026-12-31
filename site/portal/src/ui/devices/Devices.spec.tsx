// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import type { schema } from "@/server/db";
import { activationOf, HASH_A, LICENSE, NOW } from "@/server/license/testutil";
import { Devices } from "@/ui/devices";
import { stubBackground } from "@/ui/testutil";

const DESKTOP: schema.License = {
  ...LICENSE,
  edition: "desktop",
  expiresAt: new Date("2026-10-17T12:00:00Z"),
};

const renderDevices = (license: schema.License): void => {
  render(
    <Devices.Devices
      machines={[{ activation: activationOf([HASH_A], { name: "Rig" }), license }]}
      now={NOW}
    />,
  );
};

describe("Devices", () => {
  stubBackground();
  afterEach(cleanup);

  it("should say until when an active machine keeps working", () => {
    renderDevices(DESKTOP);
    expect(screen.getByText(/^Valid until \d{4}-\d{2}-\d{2}$/)).toBeTruthy();
  });

  it("should tell the user to renew an expired machine", () => {
    renderDevices({ ...DESKTOP, expiresAt: new Date("2026-09-01T12:00:00Z") });
    expect(screen.getByText(/^Expired .*Open the app on that machine/)).toBeTruthy();
  });

  it("should not call a revoked machine valid", () => {
    renderDevices({ ...DESKTOP, revokedAt: new Date("2026-09-10T12:00:00Z") });
    expect(screen.queryByText(/Valid until/)).toBeNull();
    expect(screen.getByText(/^Revoked \d{4}-\d{2}-\d{2}$/)).toBeTruthy();
  });
});
