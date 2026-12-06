package tlsconfig

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestSelfSignedCertificatePolicies(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(map[bool]string{false: "ephemeral", true: "persistent"}[persistent], func(t *testing.T) {
			before := time.Now()
			var cert tls.Certificate
			var err error
			if persistent {
				var certPEM, keyPEM []byte
				certPEM, keyPEM, err = generateSelfSignedPEM()
				if err == nil {
					cert, err = tls.X509KeyPair(certPEM, keyPEM)
				}
			} else {
				cert, err = EphemeralCertificate()
			}
			if err != nil {
				t.Fatal(err)
			}
			leaf, err := x509.ParseCertificate(cert.Certificate[0])
			if err != nil {
				t.Fatal(err)
			}
			names, backdate := []string{"localhost"}, time.Hour
			if persistent {
				names, backdate = append(names, "AnyKVM"), 24*time.Hour
				key, ok := cert.PrivateKey.(*rsa.PrivateKey)
				if !ok || key.N.BitLen() != 2048 {
					t.Fatal("persistent RSA-2048 policy changed")
				}
			} else {
				key, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
				if !ok || key.Curve != elliptic.P256() {
					t.Fatal("ephemeral ECDSA P-256 policy changed")
				}
			}
			if leaf.Subject.CommonName != "AnyKVM" || !reflect.DeepEqual(leaf.DNSNames, names) {
				t.Fatalf("unexpected certificate identity: %v %v", leaf.Subject, leaf.DNSNames)
			}
			if leaf.NotBefore.Before(before.Add(-backdate-time.Second)) || leaf.NotBefore.After(time.Now().Add(-backdate)) {
				t.Fatal("clock-skew allowance changed")
			}
			if leaf.NotAfter.Before(before.AddDate(5, 0, 0).Add(-time.Second)) || leaf.NotAfter.After(time.Now().AddDate(5, 0, 0)) {
				t.Fatal("five-year validity changed")
			}
			roots := x509.NewCertPool()
			roots.AddCert(leaf)
			for _, host := range append(names, "127.0.0.1", "::1") {
				if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: host}); err != nil {
					t.Fatal(err)
				}
			}
			if err := leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEnsureDefaultPreservesExistingIdentity(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, generated, err := EnsureDefaultIn(dir)
	if err != nil || !generated {
		t.Fatalf("initial generation: %t %v", generated, err)
	}
	certBefore, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	keyBefore, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	certAgain, keyAgain, generated, err := EnsureDefaultIn(dir)
	if err != nil || generated || certAgain != certPath || keyAgain != keyPath {
		t.Fatalf("identity reuse: %t %v", generated, err)
	}
	certAfter, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	keyAfter, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(certBefore, certAfter) || !bytes.Equal(keyBefore, keyAfter) {
		t.Fatal("existing identity was overwritten")
	}
}
