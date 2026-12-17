// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Form } from "@synnaxlabs/lyra/form";
import { deep, sleep, TimeSpan } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { createSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const Wrapper = createSynnaxWrapper({ client });

beforeAll(async () => {
  await waitFor(() => expect(client.connection.status.details.epoch).toBe(1));
});

const schema = z.object({ key: z.string(), name: z.string(), age: z.number() });
type Cat = z.infer<typeof schema>;
const path = deep.path<Cat>();

describe("Check: a mounted form whose cached answer clears", () => {
  // A delete clears the answer of a form whose getCached maps a tombstone to undefined,
  // as the channel, device, and broker forms do.
  it("should keep the form and its edit on screen when it renders again", async () => {
    const cats = new Map<string, Cat>([["1", { key: "1", name: "Apple Cat", age: 3 }]]);
    const retrieve = vi.fn(async (): Promise<Cat> => {
      throw new Error("not found");
    });
    const useForm = Flux.createForm<{ key?: string }, typeof schema>({
      initialValues: { key: "", name: "", age: 0 },
      schema,
      name: "Cat",
      retrieve,
      getCached: ({ query: { key } }) => cats.get(key as string),
      update: vi.fn(),
    });
    let form: Form.UseReturn<typeof schema> | undefined;
    const Display = ({ n }: { n: number }): ReactElement => {
      form = useForm({ query: { key: "1" } }).form;
      return <div data-testid="form">{n}</div>;
    };
    const tree = (n: number): ReactElement => (
      <Wrapper>
        <Errors.SuspenseBoundary
          loading={<div data-testid="loading" />}
          FallbackComponent={({ error }) => (
            <div data-testid="error">{error.message}</div>
          )}
        >
          <Display n={n} />
        </Errors.SuspenseBoundary>
      </Wrapper>
    );
    let utils!: ReturnType<typeof render>;
    await act(async () => {
      utils = render(tree(0), { onCaughtError: () => {} });
    });
    expect(form?.value().name).toBe("Apple Cat");
    act(() => form?.set(path.name, "Edited Cat"));
    cats.delete("1");
    await act(async () => {
      utils.rerender(tree(1));
    });
    await act(async () => {
      await sleep.sleep(TimeSpan.ZERO);
    });
    expect({
      shown: utils.queryByTestId("form")?.textContent ?? null,
      loading: utils.queryByTestId("loading") != null,
      error: utils.queryByTestId("error")?.textContent ?? null,
      name: form?.value().name,
      fetches: retrieve.mock.calls.length,
    }).toEqual({
      shown: "1",
      loading: false,
      error: null,
      name: "Edited Cat",
      fetches: 0,
    });
  });
});
