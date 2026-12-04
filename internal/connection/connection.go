// Package connection encodes the credentials used to reach a MorphNet control server.
package connection

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

const prefix = "morphnet://v1/"
const MaxLength = 4096

// Profile is a bearer credential. Use Encode only when deliberately sharing it.
// String and GoString redact credentials, including when nested in formatted values.
type Profile struct {
	Endpoint    string `json:"endpoint"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
}

func (Profile) String() string     { return "MorphNet connection [credentials redacted]" }
func (p Profile) GoString() string { return p.String() }

func (p Profile) Validate() error {
	host, port, err := net.SplitHostPort(p.Endpoint)
	n, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || n < 1 || n > 65535 || port != strconv.Itoa(n) || len(host) == 0 || len(host) > 253 {
		return errors.New("invalid server endpoint; expected host:port")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("invalid server endpoint")
		}
	} else {
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return errors.New("invalid server hostname")
			}
			for _, c := range label {
				if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
					return errors.New("invalid server hostname")
				}
			}
		}
	}
	fingerprint, err := hex.DecodeString(p.Fingerprint)
	if err != nil || len(fingerprint) != 32 || p.Fingerprint != strings.ToLower(p.Fingerprint) {
		return errors.New("invalid certificate fingerprint")
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(p.Token)
	if err != nil || len(token) != 32 || base64.RawURLEncoding.EncodeToString(token) != p.Token {
		return errors.New("invalid authentication token")
	}
	return nil
}

func Encode(p Profile) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "", errors.New("cannot encode connection string")
	}
	return prefix + base64.RawURLEncoding.EncodeToString(data), nil
}

// Parse deliberately returns fixed errors, never the supplied string or token.
func Parse(value string) (Profile, error) {
	var p Profile
	if len(value) > MaxLength || !strings.HasPrefix(value, prefix) {
		return p, errors.New("invalid connection string or unsupported version")
	}
	encoded := strings.TrimPrefix(value, prefix)
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != encoded {
		return p, errors.New("invalid connection string encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return Profile{}, errors.New("invalid connection string payload")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Profile{}, errors.New("invalid connection string payload")
	}
	// Comparing against the canonical encoding also rejects duplicate JSON keys.
	canonical, err := Encode(p)
	if err != nil {
		return Profile{}, fmt.Errorf("invalid connection string: %w", err)
	}
	if canonical != value {
		return Profile{}, errors.New("noncanonical connection string payload")
	}
	return p, nil
}
