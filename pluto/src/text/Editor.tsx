// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { text } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { ReactElement, ReactNode } from "react";

import { Access } from "@/access";
import { type formSchema, useForm } from "@/text/queries";

export interface EditorProps {
  /** The key of the text style to edit. */
  itemKey: text.Key;
  children: ReactNode;
}

/**
 * Binds the fields inside it to a text style. Each edit saves at once and reaches every
 * use of the style. The fields only show the style to a user who cannot change it.
 */
export const Editor = ({ itemKey, children }: EditorProps): ReactElement => {
  const { form } = useForm({ query: { key: itemKey } });
  const canUpdate = Access.useUpdateGranted(text.resourceID(itemKey));
  return (
    <Form.Form<typeof formSchema> {...form} mode={canUpdate ? "normal" : "preview"}>
      {children}
    </Form.Form>
  );
};
