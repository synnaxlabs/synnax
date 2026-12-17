// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ICD } from "@synnaxlabs/pluto";

import { useOpen } from "@/feature/icd/useOpen";
import { Session } from "@/session";

/**
 * @returns a function that creates an empty ICD and opens it in a tab, with its name
 * focused and selected.
 */
export const useCreate = (): (() => void) => {
  const open = useOpen();
  const dispatch = Session.useDispatch();
  const { update } = ICD.useCreate({
    afterOptimistic: ({ data: { key } }) => {
      dispatch(Session.ICD.setCreated({ key, created: true }));
      open(key);
    },
  });
  return () => update({ name: "ICD", messages: [] });
};
