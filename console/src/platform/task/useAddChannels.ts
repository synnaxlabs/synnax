// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import type { deep } from "@synnaxlabs/x";

import { useInheritFolder } from "@/platform/task/nameFields";
import { type Channel, channelToCopy } from "@/platform/task/types";

/**
 * @returns a function that adds entries to the list at the path. Their new channels go
 * in the folder of the entry with the key copy, or else of the last entry of the list.
 */
export const useAddChannels = <C extends Channel>(
  path: deep.Target<C[]>,
): ((added: C[], copy?: string) => void) => {
  const { get } = Form.useContext();
  const { push } = Form.useFieldListUtils(path);
  const inheritFolder = useInheritFolder();
  return (added, copy) => {
    const copied = channelToCopy(get(path).value, copy);
    push(added.map((entry) => inheritFolder(entry, copied)));
  };
};
