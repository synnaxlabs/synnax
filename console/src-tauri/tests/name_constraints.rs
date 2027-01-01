// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! What Windows does with the names that a CA can sign for, its name constraints. Each
//! spec keeps its CA in memory and installs nothing in a trust store.

#![cfg(windows)]

use std::net::Ipv4Addr;
use std::ptr;

use rcgen::{
    BasicConstraints, CertificateParams, CidrSubnet, DnType, ExtendedKeyUsagePurpose,
    GeneralSubtree, IsCa, Issuer, KeyPair, KeyUsagePurpose, NameConstraints,
};
use windows_sys::Win32::Security::Cryptography::{
    CERT_CHAIN_CACHE_ONLY_URL_RETRIEVAL, CERT_CHAIN_CONTEXT, CERT_CHAIN_ENGINE_CONFIG,
    CERT_CHAIN_PARA, CERT_CONTEXT, CERT_STORE_ADD_ALWAYS, CERT_STORE_PROV_MEMORY,
    CERT_TRUST_HAS_NOT_PERMITTED_NAME_CONSTRAINT, CERT_TRUST_NO_ERROR,
    CertAddEncodedCertificateToStore, CertCloseStore, CertCreateCertificateChainEngine,
    CertFreeCertificateChain, CertFreeCertificateChainEngine, CertFreeCertificateContext,
    CertGetCertificateChain, CertOpenStore, HCERTCHAINENGINE, HCERTSTORE, X509_ASN_ENCODING,
};

const PERMITTED: &str = "core.plant.example";

struct Authority {
    der: Vec<u8>,
    issuer: Issuer<'static, KeyPair>,
}

/// Makes a CA that parent signs, or a root. A limited one can sign only for
/// plant.example and 10.0.0.0/8, in a critical extension.
fn authority(name: &str, limited: bool, parent: Option<&Authority>) -> Authority {
    let mut params = CertificateParams::default();
    params.is_ca = IsCa::Ca(BasicConstraints::Constrained(1));
    params.key_usages = vec![KeyUsagePurpose::KeyCertSign];
    params.distinguished_name.push(DnType::CommonName, name);
    params.name_constraints = limited.then(|| NameConstraints {
        permitted_subtrees: vec![
            GeneralSubtree::DnsName("plant.example".into()),
            GeneralSubtree::IpAddress(CidrSubnet::from_v4_prefix([10, 0, 0, 0], 8)),
        ],
        excluded_subtrees: Vec::new(),
    });
    let key = KeyPair::generate().unwrap();
    let certificate = match parent {
        Some(parent) => params.signed_by(&key, &parent.issuer),
        None => params.self_signed(&key),
    };
    Authority {
        der: certificate.unwrap().der().to_vec(),
        issuer: Issuer::new(params, key),
    }
}

/// A certificate store in memory.
struct Store(HCERTSTORE);

impl Store {
    fn new() -> Self {
        // SAFETY: a memory store takes no other argument.
        let store = unsafe { CertOpenStore(CERT_STORE_PROV_MEMORY, 0, 0, 0, ptr::null()) };
        assert!(!store.is_null());
        Self(store)
    }

    fn add(&self, der: &[u8]) -> *mut CERT_CONTEXT {
        let mut context = ptr::null_mut();
        // SAFETY: the pointer and the length are those of der, which Windows copies.
        let added = unsafe {
            CertAddEncodedCertificateToStore(
                self.0,
                X509_ASN_ENCODING,
                der.as_ptr(),
                der.len().try_into().unwrap(),
                CERT_STORE_ADD_ALWAYS,
                &raw mut context,
            )
        };
        assert_ne!(added, 0);
        context
    }
}

impl Drop for Store {
    fn drop(&mut self) {
        // SAFETY: the store is open, and nothing uses it after this.
        unsafe { CertCloseStore(self.0, 0) };
    }
}

fn size_of_u32<T>() -> u32 {
    size_of::<T>().try_into().unwrap()
}

/// Returns the errors that Windows finds in the chain from a certificate for the host,
/// which the last CA signs, to the first CA, the only root that it trusts.
fn errors(authorities: &[&Authority], host: &str) -> u32 {
    let mut params = CertificateParams::new(vec![host.to_string()]).unwrap();
    params
        .distinguished_name
        .push(DnType::CommonName, "Synnax Node");
    params.key_usages = vec![KeyUsagePurpose::DigitalSignature];
    params.extended_key_usages = vec![ExtendedKeyUsagePurpose::ServerAuth];
    let key = KeyPair::generate().unwrap();
    let signer = authorities.last().unwrap();
    let leaf = params.signed_by(&key, &signer.issuer).unwrap();

    let (roots, others) = (Store::new(), Store::new());
    let mut contexts = vec![others.add(leaf.der())];
    for (i, authority) in authorities.iter().enumerate() {
        let store = if i == 0 { &roots } else { &others };
        contexts.push(store.add(&authority.der));
    }
    let config = CERT_CHAIN_ENGINE_CONFIG {
        cbSize: size_of_u32::<CERT_CHAIN_ENGINE_CONFIG>(),
        hExclusiveRoot: roots.0,
        ..Default::default()
    };
    let para = CERT_CHAIN_PARA {
        cbSize: size_of_u32::<CERT_CHAIN_PARA>(),
        ..Default::default()
    };
    let mut engine: HCERTCHAINENGINE = ptr::null_mut();
    let mut chain: *mut CERT_CHAIN_CONTEXT = ptr::null_mut();
    // SAFETY: each pointer is to a value that lives until the end of the block, and
    // Windows sets chain when it returns true.
    unsafe {
        assert_ne!(
            CertCreateCertificateChainEngine(&raw const config, &raw mut engine),
            0
        );
        assert_ne!(
            CertGetCertificateChain(
                engine,
                contexts[0],
                ptr::null(),
                others.0,
                &raw const para,
                CERT_CHAIN_CACHE_ONLY_URL_RETRIEVAL,
                ptr::null(),
                &raw mut chain,
            ),
            0
        );
        let errors = (*chain).TrustStatus.dwErrorStatus;
        CertFreeCertificateChain(chain);
        CertFreeCertificateChainEngine(engine);
        for context in contexts {
            CertFreeCertificateContext(context);
        }
        errors
    }
}

#[test]
fn windows_enforces_the_name_constraints_of_a_root() {
    let free = authority("Free", false, None);
    let limited = authority("Limited", true, None);
    let below = authority("Limited below a free root", true, Some(&free));
    let address = Ipv4Addr::new(10, 0, 0, 5).to_string();
    let refused = CERT_TRUST_HAS_NOT_PERMITTED_NAME_CONSTRAINT;
    let cases = [
        ("free root", vec![&free], "example.com", CERT_TRUST_NO_ERROR),
        ("root", vec![&limited], PERMITTED, CERT_TRUST_NO_ERROR),
        ("root", vec![&limited], &address, CERT_TRUST_NO_ERROR),
        ("root", vec![&limited], "example.com", refused),
        ("root", vec![&limited], "192.0.2.1", refused),
        ("below", vec![&free, &below], PERMITTED, CERT_TRUST_NO_ERROR),
        ("below", vec![&free, &below], "example.com", refused),
    ];
    // One comparison, so a failure shows what Windows does in each case.
    let describe = |ca: &str, host: &str, errors: u32| format!("{ca} {host}: {errors:#x}");
    let (found, want): (Vec<_>, Vec<_>) = cases
        .iter()
        .map(|(ca, chain, host, want)| {
            let found = errors(chain, host);
            (describe(ca, host, found), describe(ca, host, *want))
        })
        .unzip();
    assert_eq!(found, want);
}
