// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { license } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, License as PLicense } from "@synnaxlabs/pluto";
import { type CrudeTimeSpan, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import { useEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { License } from "@/feature/license";
import { stubLicense } from "@/feature/license/testutil";
import {
  createTestClientWithGrants,
  type Grants,
  renderWithStatus,
  type StatusHarness,
} from "@/testutil";

// 2027-03-01T00:00:00Z
const EXP = 1_803_859_200;
const EXPIRY = TimeStamp.seconds(EXP);

const ENTERPRISE: license.License = {
  jti: "6d1f7a0e-1c3b-4e2a-9f7d-2a1b3c4d5e6f",
  iat: 1_700_000_000,
  exp: EXP,
  claimsVersion: 1,
  organization: "0f8fad5b-d9cb-469f-a165-70867728950e",
  edition: "e",
  fingerprints: [],
  fingerprintScheme: 1,
  machines: 1,
  channels: 0,
  required: [],
};

const ADMIN: Grants = {
  retrieve: [license.RESOURCE_ID],
  update: [license.RESOURCE_ID],
};

const root = createTestClient();

const QUERIES = {
  retrieve: { objects: license.RESOURCE_ID, action: "retrieve" },
  update: { objects: license.RESOURCE_ID, action: "update" },
} as const;

interface ProbeProps {
  onLoad: (loaded: boolean) => void;
}

/**
 * Reports whether the grants and the license have loaded. React runs the effects of
 * siblings in order, so a Probe after the notice reports after the notice has acted.
 */
const Probe = ({ onLoad }: ProbeProps): null => {
  const canRead = Access.useResultGranted(QUERIES.retrieve).data;
  const canActivate = Access.useResultGranted(QUERIES.update).data;
  const { data } = PLicense.useResult({});
  const loaded = canRead != null && canActivate != null && data != null;
  useEffect(() => onLoad(loaded), [loaded, onLoad]);
  return null;
};

interface SetupParams {
  /** The time before the expiry. Negative after it. */
  before: CrudeTimeSpan;
  license?: Partial<license.License>;
  state?: license.State;
  grants?: Grants;
}

interface Harness extends StatusHarness {
  added: () => Status.Status[];
  reconnect: () => Promise<void>;
  setTime: (time: TimeStamp) => void;
}

const setup = async ({
  before,
  license: overrides,
  state = "ok",
  grants = ADMIN,
}: SetupParams): Promise<Harness> => {
  const info: license.Info = {
    state,
    warning: "",
    fingerprint: [],
    license: { ...ENTERPRISE, ...overrides },
  };
  const client = await createTestClientWithGrants(root, grants);
  stubLicense(client, info);
  // The first render then has the grants and the license.
  const user = await client.users.current.retrieve();
  await client.access.granted.retrieve(user, QUERIES.retrieve);
  await client.access.granted.retrieve(user, QUERIES.update);
  await client.license.retrieve();
  let time = EXPIRY.sub(before);
  // A new value on each read, as React skips a state change to the same object.
  const clock = (): TimeStamp => new TimeStamp(time);
  const onLoad = vi.fn<(loaded: boolean) => void>();
  const onAdd = vi.fn<(status: Status.Status) => void>();
  const harness = await renderWithStatus(
    <ClockProvider value={clock}>
      <Status.Aggregator onAdd={onAdd}>
        <License.ExpiryNotice />
        <Probe onLoad={onLoad} />
      </Status.Aggregator>
    </ClockProvider>,
    { client },
  );
  await waitFor(() => expect(onLoad).toHaveBeenLastCalledWith(true));
  return {
    ...harness,
    added: () => onAdd.mock.calls.map(([added]) => added),
    reconnect: async () => {
      harness.setClient(null);
      await waitFor(() => expect(onLoad).toHaveBeenLastCalledWith(false));
      harness.setClient(client);
      await waitFor(() => expect(onLoad).toHaveBeenLastCalledWith(true));
    },
    setTime: (next) => {
      time = next;
    },
  };
};

describe("License.ExpiryNotice", () => {
  it("should warn when the license expires within 30 days", async () => {
    const { added } = await setup({ before: TimeSpan.days(30) });
    await waitFor(() => expect(added()).toHaveLength(1));
    expect(added()[0]).toMatchObject({
      variant: "warning",
      name: "Core",
      message: "License expires soon",
      description:
        "The license expires on Mar 1, 2027. Get a new key on the License page in Settings.",
    });
  });

  it("should say that the license expired during the grace period", async () => {
    const { added } = await setup({ before: TimeSpan.days(-2) });
    await waitFor(() => expect(added()).toHaveLength(1));
    expect(added()[0]).toMatchObject({
      message: "License expired",
      description:
        "The license expired on Mar 1, 2027. Get a new key on the License page in Settings.",
    });
  });

  it.each<[string, SetupParams]>([
    ["is far from its expiry", { before: TimeSpan.days(31) }],
    [
      "never expires",
      { before: TimeSpan.ZERO, license: { exp: undefined, maxVersion: "0.63" } },
    ],
    [
      "is refused, as the Core is locked",
      { before: TimeSpan.days(-20), state: "expired" },
    ],
    ["renews on its own", { before: TimeSpan.days(1), license: { edition: "d" } }],
    [
      "ended long ago but covers this version",
      { before: TimeSpan.days(-40), license: { maxVersion: "0.63" } },
    ],
  ])("should not warn when the license %s", async (_, params) => {
    const { added } = await setup(params);
    expect(added()).toHaveLength(0);
  });

  it("should not warn a user who may not activate a license", async () => {
    const { added } = await setup({
      before: TimeSpan.days(1),
      grants: { retrieve: [license.RESOURCE_ID] },
    });
    expect(added()).toHaveLength(0);
  });

  it("should not warn again when the Console reconnects", async () => {
    const { added, reconnect } = await setup({ before: TimeSpan.days(10) });
    await waitFor(() => expect(added()).toHaveLength(1));
    await reconnect();
    expect(added()).toHaveLength(1);
  });

  // The clock stands still 1 ms before each instant, so the notice cannot pass it until
  // the spec sets the time.
  it("should warn again on the next day", async () => {
    const { added, setTime } = await setup({
      before: TimeSpan.DAY.add(TimeSpan.MILLISECOND),
    });
    await waitFor(() => expect(added()).toHaveLength(1));
    setTime(EXPIRY.sub(TimeSpan.DAY));
    await waitFor(() => expect(added()).toHaveLength(2));
    expect(added()[1].key).toBe(added()[0].key);
  });

  it("should warn under a new key at the moment the license expires", async () => {
    const { added, setTime } = await setup({ before: TimeSpan.MILLISECOND });
    await waitFor(() => expect(added()).toHaveLength(1));
    expect(added()[0].message).toBe("License expires soon");
    setTime(EXPIRY);
    await waitFor(() => expect(added()).toHaveLength(2));
    expect(added()[1].message).toBe("License expired");
    expect(added()[1].key).not.toBe(added()[0].key);
  });
});
