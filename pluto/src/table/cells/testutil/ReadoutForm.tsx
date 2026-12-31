// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";

import { CreatePromptStub } from "@/enumeration/testutil";
import { createSynnaxWrapper } from "@/testutil";

type Schema = typeof table.readoutCellConfigZ;

const SynnaxWrapper = createSynnaxWrapper({ client: null });

let methods: Form.ContextValue<Schema> | undefined;

/** @returns the methods of the form that ReadoutFormWrapper last rendered. */
export const readoutFormMethods = (): Form.ContextValue<Schema> => {
  if (methods == null) throw new Error("ReadoutFormWrapper has not rendered");
  return methods;
};

/** Renders its children in a form of a default readout cell config, with no client. */
export const ReadoutFormWrapper = ({ children }: PropsWithChildren): ReactElement => {
  const form = Form.use<Schema>({
    values: table.readoutCellConfigZ.parse({ variant: "readout" }),
    schema: table.readoutCellConfigZ,
  });
  useEffect(() => {
    methods = form;
  });
  return (
    <SynnaxWrapper>
      <CreatePromptStub>
        <Form.Form<Schema> {...form}>{children}</Form.Form>
      </CreatePromptStub>
    </SynnaxWrapper>
  );
};
