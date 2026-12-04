package control

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
)

// Identity holds private server credentials. Never include it in logs or API responses.
type Identity struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	CertificatePEM string `json:"certificate"`
	PrivateKeyPEM  string `json:"privateKey"`
	Token          string `json:"token"`
}

func (Identity) String() string     { return "MorphNet identity [credentials redacted]" }
func (i Identity) GoString() string { return i.String() }

func randomHex(bytes int) (string, error) {
	data := make([]byte, bytes)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

// LoadIdentity atomically creates a private identity file or reads the existing one.
// A corrupt identity is an error; credentials are never silently replaced.
func LoadIdentity(directory string) (*Identity, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, errors.New("cannot create server state directory")
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return nil, errors.New("cannot secure server state directory")
	}
	path := filepath.Join(directory, "identity.json")
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		identity, err := generateIdentity()
		if err != nil {
			return nil, errors.New("cannot generate server identity")
		}
		data, _ := json.Marshal(identity)
		file, err := os.CreateTemp(directory, ".identity-*")
		if err != nil {
			return nil, errors.New("cannot save server identity")
		}
		temporary := file.Name()
		defer os.Remove(temporary)
		if _, err = file.Write(data); err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			return nil, errors.New("cannot save server identity")
		}
		// Link publishes a complete file without replacing an identity created concurrently.
		if err = os.Link(temporary, path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.New("cannot save server identity")
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read server identity")
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.New("cannot secure server identity")
	}
	var identity Identity
	if json.Unmarshal(data, &identity) != nil {
		return nil, errors.New("invalid server identity file")
	}
	cert, err := identity.certificate()
	if err != nil || len(identity.ID) != 32 || len(identity.Name) == 0 || len(identity.Name) > 128 {
		return nil, errors.New("invalid server identity file")
	}
	id, err := hex.DecodeString(identity.ID)
	if err != nil || len(id) != 16 {
		return nil, errors.New("invalid server identity file")
	}
	profile := connection.Profile{Endpoint: "localhost:8443", Fingerprint: fingerprint(cert.Certificate[0]), Token: identity.Token}
	if profile.Validate() != nil {
		return nil, errors.New("invalid server identity file")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
		return nil, errors.New("server certificate is not currently valid")
	}
	return &identity, nil
}

func generateIdentity() (*Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "MorphNet control server"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	name, _ := os.Hostname()
	if name == "" {
		name = "MorphNet server"
	}
	if len(name) > 128 {
		name = name[:128]
	}
	return &Identity{ID: id, Name: name, CertificatePEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})), PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})), Token: base64.RawURLEncoding.EncodeToString(token)}, nil
}
func (i *Identity) certificate() (tls.Certificate, error) {
	return tls.X509KeyPair([]byte(i.CertificatePEM), []byte(i.PrivateKeyPEM))
}
func fingerprint(certificate []byte) string {
	sum := sha256.Sum256(certificate)
	return hex.EncodeToString(sum[:])
}
func (i *Identity) Profile(endpoint string) (connection.Profile, error) {
	cert, err := i.certificate()
	if err != nil {
		return connection.Profile{}, errors.New("invalid server identity")
	}
	profile := connection.Profile{Endpoint: endpoint, Fingerprint: fingerprint(cert.Certificate[0]), Token: i.Token}
	return profile, profile.Validate()
}
