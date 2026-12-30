// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The TLS algorithms of the Console, all from OpenSSL.

use std::sync::LazyLock;

use openssl::error::ErrorStack;
use openssl::pkey::{KeyType, PKey};
use openssl::sign::Verifier;
use rustls::SignatureScheme;
use rustls::crypto::{CryptoProvider, WebPkiSupportedAlgorithms};
use rustls::pki_types::{
    AlgorithmIdentifier, InvalidSignature, SignatureVerificationAlgorithm, alg_id,
};

type Algorithm = &'static dyn SignatureVerificationAlgorithm;
type Mapping = (SignatureScheme, &'static [Algorithm]);

/// Returns the default provider: the one of rustls-openssl, which has no ML-DSA, with
/// ML-DSA certificates added.
pub fn default_provider() -> CryptoProvider {
    CryptoProvider {
        signature_verification_algorithms: WebPkiSupportedAlgorithms {
            all: &ALGORITHMS,
            mapping: &MAPPINGS,
        },
        ..rustls_openssl::default_provider()
    }
}

/// Returns the CNSA 2.0 provider: ML-KEM-1024 key exchange and the
/// TLS_AES_256_GCM_SHA384 suite only.
pub fn cnsa2_provider() -> CryptoProvider {
    CryptoProvider {
        cipher_suites: vec![rustls_openssl::cipher_suite::TLS13_AES_256_GCM_SHA384],
        kx_groups: vec![rustls_openssl::kx_group::MLKEM1024],
        ..default_provider()
    }
}

static ALGORITHMS: LazyLock<Vec<Algorithm>> = LazyLock::new(|| {
    let mut all = rustls_openssl::default_provider()
        .signature_verification_algorithms
        .all
        .to_vec();
    all.extend(ML_DSA.iter().flat_map(|(_, algorithms)| *algorithms));
    all
});

static MAPPINGS: LazyLock<Vec<Mapping>> = LazyLock::new(|| {
    let mut mapping = rustls_openssl::default_provider()
        .signature_verification_algorithms
        .mapping
        .to_vec();
    mapping.extend(ML_DSA);
    mapping
});

const ML_DSA: &[Mapping] = &[
    (
        SignatureScheme::ML_DSA_44,
        &[&MlDsa {
            key: KeyType::ML_DSA_44,
            id: alg_id::ML_DSA_44,
        }],
    ),
    (
        SignatureScheme::ML_DSA_65,
        &[&MlDsa {
            key: KeyType::ML_DSA_65,
            id: alg_id::ML_DSA_65,
        }],
    ),
    (
        SignatureScheme::ML_DSA_87,
        &[&MlDsa {
            key: KeyType::ML_DSA_87,
            id: alg_id::ML_DSA_87,
        }],
    ),
];

#[derive(Debug)]
struct MlDsa {
    key: KeyType,
    id: AlgorithmIdentifier,
}

impl SignatureVerificationAlgorithm for MlDsa {
    fn public_key_alg_id(&self) -> AlgorithmIdentifier {
        self.id
    }

    fn signature_alg_id(&self) -> AlgorithmIdentifier {
        self.id
    }

    fn verify_signature(
        &self,
        public_key: &[u8],
        message: &[u8],
        signature: &[u8],
    ) -> Result<(), InvalidSignature> {
        match verify_ml_dsa(self.key, public_key, message, signature) {
            Ok(true) => Ok(()),
            Ok(false) | Err(_) => Err(InvalidSignature),
        }
    }

    /// As for the other algorithms, true when OpenSSL takes only FIPS algorithms.
    fn fips(&self) -> bool {
        rustls_openssl::default_provider()
            .signature_verification_algorithms
            .fips()
    }
}

/// Returns true when signature is the signature of message with the raw public key of
/// the ML-DSA key type.
pub fn verify_ml_dsa(
    key_type: KeyType,
    public_key: &[u8],
    message: &[u8],
    signature: &[u8],
) -> Result<bool, ErrorStack> {
    let key = PKey::public_key_from_raw_bytes_ex(None, key_type, None, public_key)?;
    Verifier::new_without_digest(&key)?.verify_oneshot(signature, message)
}

#[cfg(test)]
mod tests {
    use rustls::crypto::aws_lc_rs;

    use super::*;

    // AWS-LC was the library before OpenSSL. A certificate that it took stays valid.
    #[test]
    fn checks_each_signature_that_aws_lc_checks() {
        let schemes = default_provider()
            .signature_verification_algorithms
            .supported_schemes();
        for scheme in aws_lc_rs::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
        {
            assert!(schemes.contains(&scheme), "{scheme:?}");
        }
    }

    #[test]
    fn refuses_a_malformed_ml_dsa_key_and_signature() {
        for (_, algorithms) in ML_DSA {
            for algorithm in *algorithms {
                assert!(algorithm.verify_signature(b"key", b"m", b"sig").is_err());
            }
        }
    }
}
