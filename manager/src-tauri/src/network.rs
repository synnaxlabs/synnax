// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::collections::HashSet;
use std::net::IpAddr;

use if_addrs::{IfAddr, IfOperStatus, Interface};
use serde::Serialize;
#[cfg(target_os = "macos")]
use system_configuration::network_configuration::get_interfaces;

use crate::settings::Network;

/// A network that this computer is on.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Entry {
    /// What the system calls the way to it, such as "Wi-Fi".
    pub name: String,
    /// The address of this computer in it.
    pub address: IpAddr,
    /// The network as the Core takes it.
    pub network: String,
}

/// Returns the networks that this computer is on, in the order of the system. The Core
/// also takes the IPv6 connections of a network that this shows with its IPv4 address,
/// so IPv6 shows only for a way that has no IPv4.
pub fn read() -> std::io::Result<Vec<Entry>> {
    Ok(list(&if_addrs::get_if_addrs()?, name))
}

fn list(interfaces: &[Interface], name: impl Fn(&str) -> String) -> Vec<Entry> {
    let usable: Vec<_> = interfaces
        .iter()
        .filter(|i| i.oper_status == IfOperStatus::Up && !i.is_loopback() && !i.is_link_local())
        .collect();
    let with_ipv4: HashSet<_> = usable
        .iter()
        .filter(|i| i.ip().is_ipv4())
        .map(|i| &i.name)
        .collect();
    let mut seen = HashSet::new();
    usable
        .into_iter()
        .filter(|i| i.ip().is_ipv4() || !with_ipv4.contains(&i.name))
        .map(|i| {
            let bits = match &i.addr {
                IfAddr::V4(address) => address.prefixlen,
                IfAddr::V6(address) => address.prefixlen,
            };
            Entry {
                name: name(&i.name),
                address: i.ip(),
                network: Network::new(i.ip(), bits).to_string(),
            }
        })
        // A computer has several IPv6 addresses in one network.
        .filter(|entry| seen.insert(entry.network.clone()))
        .collect()
}

/// Returns the name of the interface in the settings of the system.
#[cfg(target_os = "macos")]
fn name(interface: &str) -> String {
    get_interfaces()
        .iter()
        .find(|i| i.bsd_name().is_some_and(|name| name == interface))
        .and_then(|i| i.display_name())
        .map_or_else(|| interface.to_owned(), |name| name.to_string())
}

/// Windows itself gives each interface the name in its settings.
#[cfg(windows)]
fn name(interface: &str) -> String {
    interface.to_owned()
}

#[cfg(test)]
mod tests {
    use if_addrs::{Ifv4Addr, Ifv6Addr};

    use super::*;

    fn interface(name: &str, address: &str, bits: u8, up: bool) -> Interface {
        let addr = match address.parse().unwrap() {
            IpAddr::V4(ip) => IfAddr::V4(Ifv4Addr {
                ip,
                netmask: ip,
                prefixlen: bits,
                broadcast: None,
            }),
            IpAddr::V6(ip) => IfAddr::V6(Ifv6Addr {
                ip,
                netmask: ip,
                prefixlen: bits,
                broadcast: None,
            }),
        };
        Interface {
            name: name.to_owned(),
            addr,
            index: None,
            oper_status: if up {
                IfOperStatus::Up
            } else {
                IfOperStatus::Down
            },
            is_p2p: false,
            mac_addr: None,
            #[cfg(windows)]
            adapter_name: String::new(),
        }
    }

    #[test]
    fn lists_each_network_once() {
        let interfaces = [
            interface("lo0", "127.0.0.1", 8, true),
            interface("en0", "fe80::1", 64, true),
            interface("en0", "fd00:1::20", 64, true),
            interface("en0", "192.168.1.20", 24, true),
            interface("en4", "10.0.0.7", 8, false),
            interface("en5", "169.254.3.4", 16, true),
            interface("utun4", "100.64.0.9", 32, true),
            interface("en6", "fd00:2::20", 64, true),
            interface("en6", "fd00:2::21", 64, true),
        ];
        let entry = |name: &str, address: &str, network: &str| Entry {
            name: name.to_owned(),
            address: address.parse().unwrap(),
            network: network.to_owned(),
        };
        assert_eq!(
            list(&interfaces, str::to_uppercase),
            [
                entry("EN0", "192.168.1.20", "192.168.1.0/24"),
                entry("UTUN4", "100.64.0.9", "100.64.0.9/32"),
                entry("EN6", "fd00:2::20", "fd00:2::/64"),
            ]
        );
    }

    #[test]
    fn reads_the_networks_of_this_computer() {
        for entry in read().unwrap() {
            assert!(!entry.name.is_empty());
            assert!(!entry.address.is_loopback());
            assert!(entry.network.parse::<Network>().is_ok());
        }
    }
}
