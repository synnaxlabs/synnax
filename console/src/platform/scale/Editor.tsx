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
import { Access, Scale } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { LoadPoints } from "@/platform/scale/LoadPoints";
import { Task } from "@/platform/task";

export interface EditorProps {
  scale: scale.Key;
  /** Focuses the unit first, for a scale that the user just created. */
  autoFocus: boolean;
}

/**
 * Edits the unit and the curve of a scale in the form of a task that uses it. Each edit
 * saves to the scale at once, and a deploy of the task sends the pending ones first.
 */
export const Editor = ({ scale: key, autoFocus }: EditorProps): ReactElement => {
  const isPreview = Task.useIsPreview();
  const canUpdate = Access.useUpdateGranted(scale.resourceID(key));
  const { form, flush, settled } = Scale.useForm({
    query: { key },
    mode: isPreview || !canUpdate ? "preview" : "normal",
  });
  // An edit changes the config hash of each task that uses the scale, and a deploy pins
  // its start to the hash that the cache holds.
  Task.useFlushFirst(async () => {
    if (!(await flush())) return false;
    await settled();
    return true;
  });
  return (
    <Form.Form<typeof Scale.formSchema> {...form}>
      <Scale.InlineFields autoFocus={autoFocus} tableActions={<LoadPoints />} />
    </Form.Form>
  );
};
