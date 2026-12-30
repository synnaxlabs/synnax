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

import { Modals } from "@/platform/modals";

const PATH = deep.path<{ name: string }>().name;

/** The first section of a device connect form. It holds the `name` field. */
export const NameSection = (): ReactElement => (
  <Form.Section>
    <Modals.NameField path={PATH} padHelpText={false} />
  </Form.Section>
);
