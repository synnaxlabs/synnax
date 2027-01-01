# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


variable "region" {
  type    = string
  default = "us-east-1"
}

variable "sandbox_instance" {
  description = "ID of the Sandbox-Windows instance that manages the runners"
  type        = string
  default     = "i-0daf42c1631de819a"
}

variable "remote_region" {
  description = "Region of the runners outside the VPC of the Core"
  type        = string
  default     = "us-east-2"
}

variable "nat_subnet" {
  description = "Free range in the remote VPC for the subnet of the NAT gateway"
  type        = string
  default     = "172.31.255.240/28"
}

variable "challenge_zone" {
  description = "Route 53 zone of the Let's Encrypt challenge record of the Core"
  type        = string
  default     = "preview.synnaxlabs.com"
}

variable "challenge_record" {
  description = "Record that the challenge record of the Core's name is a CNAME to"
  type        = string
  default     = "_acme-challenge.runners.preview.synnaxlabs.com"
}

variable "repository" {
  description = "GitHub repository whose workflows may check the scaler"
  type        = string
  default     = "synnaxlabs/synnax"
}
