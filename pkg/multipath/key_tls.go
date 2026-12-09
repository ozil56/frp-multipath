package multipath

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"
)

const keyNameSuffix = ".frp-key.invalid"

func keyName(target string) string {
	label := sha256.Sum256([]byte(target))
	return hex.EncodeToString(label[:16]) + keyNameSuffix
}

func strongCredential(credential string) ([]byte, error) {
	if len(credential) != 64 || strings.ToLower(credential) != credential {
		return nil, errors.New("certificate-free multipath requires a random 64-character lowercase hexadecimal credential")
	}
	key, err := hex.DecodeString(credential)
	if err != nil || bytes.Equal(key, bytes.Repeat(key[:1], len(key))) {
		return nil, errors.New("certificate-free multipath requires a random 64-character lowercase hexadecimal credential")
	}
	return key, nil
}

// Both peers derive the same scoped trust anchor from their configuration.
// Only the relay needs the signing key to issue its in-memory TLS leaf.
func credentialAnchor(name string, credential string) (*x509.Certificate, ed25519.PrivateKey, error) {
	key, err := strongCredential(credential)
	if err != nil {
		return nil, nil, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("FRP multipath TLS trust anchor v1\x00" + name))
	signer := ed25519.NewKeyFromSeed(mac.Sum(nil))
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name + " root"},
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, signer.Public(), signer)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, signer, err
}

func credentialTLSRoots(target, credential string) (*x509.CertPool, error) {
	root, _, err := credentialAnchor(keyName(target), credential)
	if err != nil {
		return nil, err
	}
	trust := x509.NewCertPool()
	trust.AddCert(root)
	return trust, nil
}

func credentialTLSLeaf(name, credential string) (*tls.Certificate, error) {
	ca, signer, err := credentialAnchor(name, credential)
	if err != nil {
		return nil, err
	}
	pub, ephemeral, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	serial.Add(serial, big.NewInt(1))
	leaf := &x509.Certificate{
		SerialNumber: serial, DNSNames: []string{name},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, pub, signer)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: ephemeral}, nil
}
