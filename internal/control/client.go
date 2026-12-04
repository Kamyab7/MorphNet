package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
)

var (
	ErrAuthentication = errors.New("server authentication failed; check the connection string")
	ErrCertificate    = errors.New("server certificate does not match the connection string or is expired")
	ErrUnavailable    = errors.New("cannot reach the control server")
	ErrSessionExpired = errors.New("server session expired or was removed")
	ErrResponse       = errors.New("invalid response from control server")
)

// Client disables proxies and redirects and replaces PKI hostname verification
// with an exact certificate pin from the imported connection string.
type Client struct {
	profile connection.Profile
	http    *http.Client
}

func NewClient(profile connection.Profile) (*Client, error) {
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	pin, _ := hex.DecodeString(profile.Fingerprint)
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			// Trust is supplied by the out-of-band certificate pin, not the public CA store.
			InsecureSkipVerify: true,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return ErrCertificate
				}
				leaf := state.PeerCertificates[0]
				sum := sha256.Sum256(leaf.Raw)
				now := time.Now()
				if subtle.ConstantTimeCompare(sum[:], pin) != 1 || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
					return ErrCertificate
				}
				return nil
			},
		},
	}
	return &Client{profile: profile, http: &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrResponse }}}, nil
}
func (c *Client) Close() { c.http.CloseIdleConnections() }
func (c *Client) request(ctx context.Context, method, path string, output any) error {
	return c.requestBody(ctx, method, path, nil, output)
}
func (c *Client) requestBody(ctx context.Context, method, path string, body []byte, output any) error {
	request, err := http.NewRequestWithContext(ctx, method, "https://"+c.profile.Endpoint+path, bytes.NewReader(body))
	if err != nil {
		return ErrResponse
	}
	request.Header.Set("Authorization", "Bearer "+c.profile.Token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrCertificate) {
			return ErrCertificate
		}
		if errors.Is(err, ErrResponse) {
			return ErrResponse
		}
		return ErrUnavailable
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return ErrAuthentication
	case http.StatusNotFound:
		return ErrSessionExpired
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
	default:
		return ErrResponse
	}
	if output == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 16385))
	if err != nil || len(data) > 16384 {
		return ErrResponse
	}
	if json.Unmarshal(data, output) != nil {
		return ErrResponse
	}
	return nil
}
func (c *Client) Info(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	err := c.request(ctx, http.MethodGet, "/v1/info", &info)
	return info, err
}
func (c *Client) Connect(ctx context.Context) (SessionInfo, error) {
	var session SessionInfo
	err := c.request(ctx, http.MethodPost, "/v1/sessions", &session)
	if err == nil {
		err = validateSession(session)
	}
	return session, err
}
func validSessionID(id string) bool {
	data, err := hex.DecodeString(id)
	return err == nil && len(data) == 16 && id == hex.EncodeToString(data)
}
func validateSession(session SessionInfo) error {
	if !validSessionID(session.ID) || !validSessionID(session.Server.ID) || len(session.Server.Name) == 0 || len(session.Server.Name) > 128 || !time.Now().Before(session.ExpiresAt) {
		return ErrResponse
	}
	return nil
}
func (c *Client) Refresh(ctx context.Context, id string) (SessionInfo, error) {
	if !validSessionID(id) {
		return SessionInfo{}, ErrResponse
	}
	var session SessionInfo
	err := c.request(ctx, http.MethodGet, "/v1/sessions/"+id, &session)
	if err == nil {
		err = validateSession(session)
		if session.ID != id {
			err = ErrResponse
		}
	}
	return session, err
}
func (c *Client) Disconnect(ctx context.Context, id string) error {
	if !validSessionID(id) {
		return ErrResponse
	}
	err := c.request(ctx, http.MethodDelete, "/v1/sessions/"+id, nil)
	if errors.Is(err, ErrSessionExpired) {
		return nil
	}
	return err
}

// NewTunnelConfig returns an in-memory credential. Do not log or persist it.
func (c *Client) NewTunnelConfig(ctx context.Context, id, protocolID string) (json.RawMessage, error) {
	if !validSessionID(id) || len(protocolID) == 0 || len(protocolID) > 63 {
		return nil, ErrResponse
	}
	body, _ := json.Marshal(struct {
		Protocol string `json:"protocol"`
	}{protocolID})
	var config json.RawMessage
	err := c.requestBody(ctx, http.MethodPost, "/v1/sessions/"+id+"/tunnels", body, &config)
	return config, err
}
