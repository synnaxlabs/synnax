// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { canBus } from "@/can/bus";

/** The type of the task that lists the CAN interfaces of the host of a Driver. */
export const SCAN_TYPE = "can_scan";

/** The command that makes the scan task list the interfaces of its host. */
export const LIST_INTERFACES_COMMAND_TYPE = "list_interfaces";

/** An interface that a backend of the Driver finds on its host. */
export const interfaceZ = z.object({
  /** adapter is the adapter of a bus that opens the interface. */
  adapter: canBus.adapterZ,
  /**
   * product is the product name of the adapter, such as its USB product string. It is
   * absent when the backend gives none.
   */
  product: z.string().optional(),
  /**
   * serial is the serial number of the adapter. It is absent when the backend gives
   * none.
   */
  serial: z.string().optional(),
});

export interface Interface extends z.infer<typeof interfaceZ> {}

/** Why a backend of the Driver could not list one or more of its interfaces. */
export const listFailureZ = z.object({
  backend: canBus.backendZ,
  message: z.string(),
});

export interface ListFailure extends z.infer<typeof listFailureZ> {}

/** The CAN interfaces of the host of a Driver. */
export const listingZ = z.object({
  /** interfaces is the interfaces found, in the order that the host gives them. */
  interfaces: z.array(interfaceZ),
  /**
   * failures is what interfaces can lack, and why. A backend that fails does not hide
   * the interfaces of the others.
   */
  failures: z.array(listFailureZ),
});

export interface Listing extends z.infer<typeof listingZ> {}
