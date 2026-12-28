// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/modals/Cards.css";

import { Modal } from "@synnaxlabs/lyra/modal";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

/** Props for {@link Cards}. */
export interface CardsProps extends Omit<Modal.BodyProps, "justify" | "empty"> {}

/**
 * The body of a large dialog whose parts work on each other. Each child is a card. The
 * first one, such as the channels, stands at the side. The dialog sets its own size.
 */
export const Cards = ({ className, ...rest }: CardsProps): ReactElement => (
  <Modal.Body
    justify="start"
    empty
    className={CSS.cls(CSS.B("modal-cards"), className)}
    {...rest}
  />
);
