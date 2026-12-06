package tlsconfig

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultCertName = "cert.pem"
	defaultKeyName  = "key.pem"
)

// EnsureDefault returns the paths of the default TLS cert/key stored next
// to the executable. When they do not exist yet, a self-signed pair covering
// localhost and all local interface addresses is generated and saved so the
// same certificate is reused across restarts.
func EnsureDefault() (certFile, keyFile string, generated bool, err error) {
	dir := "."
	if exe, exeErr := os.Executable(); exeErr == nil {
		dir = filepath.Dir(exe)
	}
	return EnsureDefaultIn(dir)
}

// EnsureDefaultIn keeps mutable certificates outside a signed application bundle.
func EnsureDefaultIn(dir string) (certFile, keyFile string, generated bool, err error) {
	certFile = filepath.Join(dir, defaultCertName)
	keyFile = filepath.Join(dir, defaultKeyName)

	if fileExists(certFile) && fileExists(keyFile) {
		return certFile, keyFile, false, nil
	}

	certPEM, keyPEM, err := generateSelfSignedPEM()
	if err != nil {
		return "", "", false, err
	}
	if err = os.WriteFile(certFile, certPEM, 0o644); err != nil {
		return "", "", false, err
	}
	if err = os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		return "", "", false, err
	}
	return certFile, keyFile, true, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// generateSelfSignedPEM creates an RSA-2048 self-signed certificate valid for
// 5 years, covering localhost, loopback and every non-loopback local IP so
// both RDP clients and browsers can connect by LAN address.
func generateSelfSignedPEM() (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	cert, err := selfSignedCertificate(key, []string{"localhost", "AnyKVM"}, 24*time.Hour)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, nil
}

// EphemeralCertificate creates the Web HTTPS fallback without persisting a key.
// Keep its ECDSA algorithm, localhost DNS name and one-hour clock-skew allowance
// independent of the persistent RSA identity shared by desktop protocols.
func EphemeralCertificate() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	return selfSignedCertificate(key, []string{"localhost"}, time.Hour)
}

func selfSignedCertificate(key crypto.Signer, dnsNames []string, backdate time.Duration) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}

	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "AnyKVM"},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	tmpl.IPAddresses = append(tmpl.IPAddresses, localIPs()...)

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// localIPs returns the host's non-loopback interface addresses.
func localIPs() []net.IP {
	var ips []net.IP
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() {
			ips = append(ips, ipn.IP)
		}
	}
	return ips
}
