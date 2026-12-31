// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import * as z from "zod";

import { Fields, Submit } from "@/ui/auth/Fields";
import type { Action } from "@/ui/useAction";

const schema = z.object({ code: z.string().trim().min(1, "Enter the code") });

const path = deep.path<z.infer<typeof schema>>();

/** useCodeForm holds the one-time code that a user types to verify a step. */
export const useCodeForm = () => Form.use({ values: { code: "" }, schema });

export interface CodeFormProps {
  methods: ReturnType<typeof useCodeForm>;
  /** verify runs when the user submits the code. */
  verify: Action;
}

/** CodeForm asks for a one-time code and submits it with verify. */
export const CodeForm = ({ methods, verify }: CodeFormProps): ReactElement => (
  <Form.Form<typeof schema> {...methods}>
    <Fields onSubmit={verify.run} disabled={verify.loading}>
      <Form.TextField
        path={path.code}
        label="Code"
        required={false}
        padHelpText={false}
        inputProps={{ autoFocus: true, autoComplete: "one-time-code" }}
      />
      <Submit loading={verify.loading}>Verify</Submit>
    </Fields>
  </Form.Form>
);
