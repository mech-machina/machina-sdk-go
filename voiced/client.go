// Package voiced is the client of the voiced service: text to speech and speech to text.
package voiced

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// defaultTimeout covers a cache miss, which voiced synthesizes within 2 minutes.
const defaultTimeout = 2*time.Minute + 30*time.Second

// Config configures a Client.
type Config struct {
	// BaseURL is the service's http or https URL; required.
	BaseURL string
	// APIKey is sent in X-API-Key; required.
	APIKey string
	// HTTPClient sends the requests; nil means one with a 150 second timeout.
	HTTPClient *http.Client
}

// Client calls voiced. It is safe for concurrent use. Create it with New.
type Client struct {
	speechURL, transcribeURL, key string
	http                          *http.Client
}

// New returns a client, or an error for a missing or malformed setting. It does no I/O.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("voiced: BaseURL must be an http or https URL")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("voiced: APIKey is required")
	}
	c := &Client{
		speechURL: u.JoinPath("v1", "voice").String(), transcribeURL: u.JoinPath("v1", "transcribe").String(),
		key: cfg.APIKey, http: cfg.HTTPClient,
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: defaultTimeout}
	}
	return c, nil
}

// Request is the text to speak.
type Request struct {
	Text string `json:"text"`
	// Voice is a voice of the service's provider; empty means the service's default.
	Voice string `json:"voice,omitempty"`
	// Params are the provider's voice settings, a JSON object; nil means none.
	Params json.RawMessage `json:"params,omitempty"`
}

// StatusError is a refusal by the service.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("voiced: status %d: %s", e.Code, e.Message)
}

// Speech returns the WAV audio of req, which the caller closes. A refusal is a *StatusError.
func (c *Client) Speech(ctx context.Context, req Request) (io.ReadCloser, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("voiced: encode request: %w", err)
	}
	return c.post(ctx, c.speechURL, "application/json", bytes.NewReader(body))
}

// Transcribe returns the words spoken in wav, a 16 kHz WAV file; empty when nothing was said. A refusal is
// a *StatusError, with code 404 from a service that has no speech to text.
func (c *Client) Transcribe(ctx context.Context, wav io.Reader) (string, error) {
	res, err := c.post(ctx, c.transcribeURL, "audio/wav", wav)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Close() }()
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(res).Decode(&out); err != nil {
		return "", fmt.Errorf("voiced: decode transcript: %w", err)
	}
	return out.Text, nil
}

// post sends body and returns the body of a 200 reply, which the caller closes.
func (c *Client) post(ctx context.Context, endpoint, contentType string, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("voiced: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-API-Key", c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("voiced: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		defer func() { _ = res.Body.Close() }()
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return nil, &StatusError{Code: res.StatusCode, Message: strings.TrimSpace(string(msg))}
	}
	return res.Body, nil
}
