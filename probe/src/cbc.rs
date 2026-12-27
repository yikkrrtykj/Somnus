//! TLS 1.2 with AES-CBC and HMAC-SHA1, which rustls leaves out. Web servers
//! of some ten years ago (IIS on Windows Server 2012 R2) and the pages of some
//! devices have nothing newer, and whether they answer is asked as well.
//!
//! These suites are weak: with a server that offers better they are not used,
//! and nothing secret is ever sent.

use aes::cipher::{BlockCipherDecrypt, BlockCipherEncrypt, KeyInit};
use aes::{Aes128, Aes256, Block};
use ring::hmac;
use rustls::crypto::cipher::{
    AeadKey, InboundOpaqueMessage, InboundPlainMessage, KeyBlockShape, MessageDecrypter,
    MessageEncrypter, OutboundOpaqueMessage, OutboundPlainMessage, PrefixedPayload,
    Tls12AeadAlgorithm, UnsupportedOperationError, make_tls12_aad,
};
use rustls::{
    CipherSuite, ConnectionTrafficSecrets, Error, SupportedCipherSuite, Tls12CipherSuite,
};

const BLOCK: usize = 16;
const MAC: usize = 20;

/// The suites, made from the GCM ones of the same key exchange and
/// certificate: only the cipher of the records differs.
pub fn suites(known: &[SupportedCipherSuite]) -> Vec<SupportedCipherSuite> {
    let mut out = Vec::new();
    for (like, suite, cipher) in [
        (
            CipherSuite::TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
            CipherSuite::TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
            &SHORT,
        ),
        (
            CipherSuite::TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
            CipherSuite::TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
            &SHORT,
        ),
        (
            CipherSuite::TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
            CipherSuite::TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
            &LONG,
        ),
        (
            CipherSuite::TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
            CipherSuite::TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
            &LONG,
        ),
    ] {
        for s in known {
            if let SupportedCipherSuite::Tls12(s) = s
                && s.common.suite == like
            {
                let mut s = Tls12CipherSuite {
                    common: rustls::CipherSuiteCommon { ..s.common },
                    ..**s
                };
                s.common.suite = suite;
                s.aead_alg = cipher;
                // Made once, and rustls wants them for good.
                out.push(SupportedCipherSuite::Tls12(Box::leak(Box::new(s))));
            }
        }
    }
    out
}

struct Cbc {
    key: usize,
}

static SHORT: Cbc = Cbc { key: 16 };
static LONG: Cbc = Cbc { key: 32 };

enum Aes {
    Short(Aes128),
    Long(Aes256),
}

impl Aes {
    fn new(key: &[u8]) -> Self {
        match Aes128::new_from_slice(key) {
            Ok(a) => Self::Short(a),
            Err(_) => Self::Long(Aes256::new_from_slice(key).expect("16 or 32 bytes")),
        }
    }
    fn encrypt(&self, b: &mut Block) {
        match self {
            Self::Short(a) => a.encrypt_block(b),
            Self::Long(a) => a.encrypt_block(b),
        }
    }
    fn decrypt(&self, b: &mut Block) {
        match self {
            Self::Short(a) => a.decrypt_block(b),
            Self::Long(a) => a.decrypt_block(b),
        }
    }
}

struct Records {
    aes: Aes,
    mac: hmac::Key,
}

impl Tls12AeadAlgorithm for Cbc {
    fn encrypter(&self, key: AeadKey, iv: &[u8], _: &[u8]) -> Box<dyn MessageEncrypter> {
        Box::new(Records::new(&key, iv))
    }
    fn decrypter(&self, key: AeadKey, iv: &[u8]) -> Box<dyn MessageDecrypter> {
        Box::new(Records::new(&key, iv))
    }
    /// RFC 5246, 6.3 cuts the key block into MAC keys, cipher keys and IVs,
    /// in this order. rustls says "key" to the first pair and "IV" to the
    /// second; the records carry IVs of their own.
    fn key_block_shape(&self) -> KeyBlockShape {
        KeyBlockShape {
            enc_key_len: MAC,
            fixed_iv_len: self.key,
            explicit_nonce_len: 0,
        }
    }
    fn extract_keys(
        &self,
        _: AeadKey,
        _: &[u8],
        _: &[u8],
    ) -> Result<ConnectionTrafficSecrets, UnsupportedOperationError> {
        Err(UnsupportedOperationError)
    }
}

impl Records {
    fn new(mac: &AeadKey, key: &[u8]) -> Self {
        Self {
            aes: Aes::new(key),
            mac: hmac::Key::new(hmac::HMAC_SHA1_FOR_LEGACY_USE_ONLY, mac.as_ref()),
        }
    }
}

fn block(b: &[u8]) -> Block {
    Block::try_from(b).expect("a whole block")
}

fn xor(b: &mut Block, with: &[u8]) {
    for (x, y) in b.iter_mut().zip(with) {
        *x ^= y;
    }
}

impl MessageEncrypter for Records {
    fn encrypt(
        &mut self,
        m: OutboundPlainMessage<'_>,
        seq: u64,
    ) -> Result<OutboundOpaqueMessage, Error> {
        let mut plain = m.payload.to_vec();
        let mut mac = hmac::Context::with_key(&self.mac);
        mac.update(&make_tls12_aad(seq, m.typ, m.version, plain.len()));
        mac.update(&plain);
        plain.extend_from_slice(mac.sign().as_ref());
        let pad = BLOCK - plain.len() % BLOCK;
        plain.resize(plain.len() + pad, (pad - 1) as u8);

        let mut last = block(&crate::net::random::<BLOCK>().map_err(|_| Error::EncryptError)?);
        let mut out = PrefixedPayload::with_capacity(BLOCK + plain.len());
        out.extend_from_slice(&last);
        for p in plain.chunks(BLOCK) {
            xor(&mut last, p);
            self.aes.encrypt(&mut last);
            out.extend_from_slice(&last);
        }
        Ok(OutboundOpaqueMessage::new(m.typ, m.version, out))
    }

    fn encrypted_payload_len(&self, len: usize) -> usize {
        BLOCK + (len + MAC) / BLOCK * BLOCK + BLOCK
    }
}

impl MessageDecrypter for Records {
    fn decrypt<'a>(
        &mut self,
        mut m: InboundOpaqueMessage<'a>,
        seq: u64,
    ) -> Result<InboundPlainMessage<'a>, Error> {
        let bad = Err(Error::DecryptError);
        let b = &mut *m.payload;
        // The IV and at least the MAC with a byte of padding.
        if !b.len().is_multiple_of(BLOCK) || b.len() < BLOCK + MAC + 1 {
            return bad;
        }
        // Each block goes where the one before it was: over the IV first.
        for i in (BLOCK..b.len()).step_by(BLOCK) {
            let mut p = block(&b[i..i + BLOCK]);
            self.aes.decrypt(&mut p);
            xor(&mut p, &b[i - BLOCK..i]);
            b[i - BLOCK..i].copy_from_slice(&p);
        }
        let end = b.len() - BLOCK;
        let pad = b[end - 1];
        let Some(mac_end) = end.checked_sub(usize::from(pad) + 1).filter(|n| *n >= MAC) else {
            return bad;
        };
        if b[mac_end..end].iter().any(|x| *x != pad) {
            return bad;
        }
        let len = mac_end - MAC;
        let mut signed = make_tls12_aad(seq, m.typ, m.version, len).to_vec();
        signed.extend_from_slice(&b[..len]);
        if hmac::verify(&self.mac, &signed, &b[len..mac_end]).is_err() {
            return bad;
        }
        m.payload.truncate(len);
        Ok(m.into_plain_message())
    }
}
