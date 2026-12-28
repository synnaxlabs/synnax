// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scale } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { ReactElement } from "react";

import { Access } from "@/access";
import { Fields, type FieldsProps } from "@/scale/Fields";
import { type formSchema, useForm } from "@/scale/queries";

export interface EditorProps extends FieldsProps {
  scale: scale.Key;
}

/** Edits every field of a stored scale. Each edit saves at once. */
export const Editor = ({ scale: key, ...rest }: EditorProps): ReactElement => {
  const { form } = useForm({ query: { key } });
  const canUpdate = Access.useUpdateGranted(scale.resourceID(key));
  return (
    <Form.Form<typeof formSchema> {...form} mode={canUpdate ? "normal" : "preview"}>
      <Fields {...rest} />
    </Form.Form>
  );
};
