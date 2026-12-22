// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type access, user } from "@synnaxlabs/client";
import { createEmptyRole, createTestClient } from "@synnaxlabs/client/testutil";
import { binary } from "@synnaxlabs/x";
import { render, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { User } from "@/user";

// A PNG file of one pixel.
const PICTURE = binary.bytesZ.parse(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
);

describe("User.Avatar", () => {
  const client = createTestClient();
  let role: access.role.Role;

  beforeAll(async () => {
    role = await createEmptyRole(client);
  });

  it("should replace the initials of a user with a picture that another client sets", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client: createTestClient() });
    const u = await client.users.create({ name: "Ada Lovelace", role: role.key });
    const { container } = render(<User.Avatar user={u} />, { wrapper });
    expect(container.textContent).toContain("AL");
    await client.avatars.set(PICTURE, { subject: user.resourceID(u.key) });
    await waitFor(() => expect(container.querySelector("img")).not.toBeNull());
    expect(container.textContent).not.toContain("AL");
  });

  it("should show initials with no Core", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client: null });
    const { container } = render(
      <User.Avatar user={{ key: user.keyZ.parse(crypto.randomUUID()), name: "Ada" }} />,
      { wrapper },
    );
    expect(container.textContent).toContain("AD");
  });
});
