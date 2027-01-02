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

const path = deep.path<{ confirmRequired: boolean }>();

/** Edits whether a press asks for a confirm before it writes. */
export const ConfirmField = (): ReactElement => (
  <Form.SwitchField path={path.confirmRequired} label="Confirm" padHelpText={false} />
);
