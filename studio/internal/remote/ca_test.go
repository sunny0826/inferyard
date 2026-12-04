package remote

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCAPersistsKeyAndRevocations(t *testing.T) {
	dataDir := t.TempDir()
	first, err := loadCertificateAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := first.sha256()
	issued, err := first.issueNode("node-test")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pemDecode(issued.CertPEM)
	cert, err := x509.ParseCertificate(block)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.verifyPeer([]*x509.Certificate{cert}); err != nil {
		t.Fatal(err)
	}
	if err := first.revoke("node-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.verifyPeer([]*x509.Certificate{cert}); err == nil {
		t.Fatal("revoked certificate verified")
	}
	second, err := loadCertificateAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if second.sha256() != fingerprint {
		t.Fatal("CA changed after reload")
	}
	if _, err := second.verifyPeer([]*x509.Certificate{cert}); err == nil {
		t.Fatal("revocation was not persisted")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dataDir, "ca", "root-key.pem"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("key mode = %o", info.Mode().Perm())
		}
	}

	// Re-issuing a revoked nodeID (e.g., reconnecting a removed SSH host) must allow the fresh cert
	// while keeping the older revoked cert permanently rejected, even across CA reload.
	reissued, err := second.issueNode("node-test")
	if err != nil {
		t.Fatal(err)
	}
	reBlock, _ := pemDecode(reissued.CertPEM)
	reCert, err := x509.ParseCertificate(reBlock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.verifyPeer([]*x509.Certificate{reCert}); err != nil {
		t.Fatalf("reissued cert failed verification: %v", err)
	}
	if _, err := second.verifyPeer([]*x509.Certificate{cert}); err == nil {
		t.Fatal("old revoked cert verified after re-issue")
	}
	third, err := loadCertificateAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := third.verifyPeer([]*x509.Certificate{reCert}); err != nil {
		t.Fatalf("reissued cert failed verification after reload: %v", err)
	}
	if _, err := third.verifyPeer([]*x509.Certificate{cert}); err == nil {
		t.Fatal("old revoked cert verified after reload")
	}
	if err := third.revoke("node-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := third.verifyPeer([]*x509.Certificate{reCert}); err == nil {
		t.Fatal("re-revoked cert still verified")
	}
}

func TestServerCertificateSANs(t *testing.T) {
	ca, err := loadCertificateAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := ca.serverCertificate([]string{"gpu.local", "100.100.1.2"})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname("gpu.local"); err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname("100.100.1.2"); err != nil {
		t.Fatal(err)
	}
	if len(certificate.Certificate) != 2 {
		t.Fatal("server chain does not include root CA")
	}
}

func pemDecode(data []byte) ([]byte, []byte) {
	block, rest := pem.Decode(data)
	return block.Bytes, rest
}
