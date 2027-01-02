// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Fields } from "@/label/Fields";
import { type formSchema, useForm } from "@/label/queries";
import { Resource } from "@/resource";

interface EditViewProps {
  itemKey: label.Key;
}

const EditView = ({ itemKey }: EditViewProps): ReactElement => {
  const { form } = useForm({ query: { key: itemKey } });
  return (
    <Form.Form<typeof formSchema> {...form}>
      <Text.Text level="small" color={9}>
        Changes every use of this label.
      </Text.Text>
      <Fields placeholder="Name" />
    </Form.Form>
  );
};

/** The context menu of an option in a label select. Each edit saves at once. */
export const { OptionMenu, useHasOptionMenu } = Resource.createOptionMenu({
  title: "Edit label",
  EditView,
  resourceID: label.resourceID,
});
