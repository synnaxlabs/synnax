# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# The paths the runner agents take to the Core. Runners in the Core's VPC use its
# private address. The other region's VPC has the same address range, so it cannot peer.
# A NAT gateway there carries only the traffic to the Core, from one fixed address.

provider "aws" {
  alias  = "remote"
  region = var.remote_region
}

locals {
  core_port = 9090
}

data "aws_instance" "sandbox" {
  instance_id = var.sandbox_instance
}

data "aws_eip" "sandbox" {
  filter {
    name   = "instance-id"
    values = [var.sandbox_instance]
  }
}

data "aws_vpc" "sandbox" {
  default = true
}

data "aws_vpc" "remote" {
  provider = aws.remote
  default  = true
}

data "aws_internet_gateway" "remote" {
  provider = aws.remote
  filter {
    name   = "attachment.vpc-id"
    values = [data.aws_vpc.remote.id]
  }
}

resource "aws_subnet" "nat" {
  provider          = aws.remote
  vpc_id            = data.aws_vpc.remote.id
  cidr_block        = var.nat_subnet
  availability_zone = "${var.remote_region}a"
  tags              = { Name = "runner-core-nat" }
}

# The gateway's own subnet keeps the default route, so its traffic to the Core leaves.
resource "aws_route_table" "nat" {
  provider = aws.remote
  vpc_id   = data.aws_vpc.remote.id
  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = data.aws_internet_gateway.remote.id
  }
  tags = { Name = "runner-core-nat" }
}

resource "aws_route_table_association" "nat" {
  provider       = aws.remote
  subnet_id      = aws_subnet.nat.id
  route_table_id = aws_route_table.nat.id
}

resource "aws_eip" "nat" {
  provider = aws.remote
  domain   = "vpc"
  tags     = { Name = "runner-core-nat" }
}

resource "aws_nat_gateway" "core" {
  provider      = aws.remote
  allocation_id = aws_eip.nat.id
  subnet_id     = aws_subnet.nat.id
  tags          = { Name = "runner-core-nat" }
}

resource "aws_route" "core" {
  provider               = aws.remote
  route_table_id         = data.aws_vpc.remote.main_route_table_id
  destination_cidr_block = "${data.aws_eip.sandbox.public_ip}/32"
  nat_gateway_id         = aws_nat_gateway.core.id
}

resource "aws_vpc_security_group_ingress_rule" "remote_agents" {
  security_group_id = one(data.aws_instance.sandbox.vpc_security_group_ids)
  description       = "Runner agents in ${var.remote_region}"
  ip_protocol       = "tcp"
  from_port         = local.core_port
  to_port           = local.core_port
  cidr_ipv4         = "${aws_eip.nat.public_ip}/32"
}

resource "aws_vpc_security_group_ingress_rule" "vpc_agents" {
  security_group_id = one(data.aws_instance.sandbox.vpc_security_group_ids)
  description       = "Runner agents in the VPC"
  ip_protocol       = "tcp"
  from_port         = local.core_port
  to_port           = local.core_port
  cidr_ipv4         = data.aws_vpc.sandbox.cidr_block
}

# The runners in the VPC use this group too, and it limits what they can reach.
resource "aws_vpc_security_group_egress_rule" "vpc_agents" {
  security_group_id = one(data.aws_instance.sandbox.vpc_security_group_ids)
  description       = "Runner agents to the Core"
  ip_protocol       = "tcp"
  from_port         = local.core_port
  to_port           = local.core_port
  cidr_ipv4         = "${data.aws_instance.sandbox.private_ip}/32"
}
