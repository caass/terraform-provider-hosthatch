// SPDX-License-Identifier: MPL-2.0

// Package hosthatch is a client for the HostHatch API.
package hosthatch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// DefaultEndpoint is the base URL of the HostHatch API.
const DefaultEndpoint = "https://console.hosthatch.com/api/v1"

const (
	requestTimeout = 60 * time.Second
	maxAttempts    = 5
	maxBodyBytes   = 10 << 20

	// Rate limits are counted per minute. A longer wait means something else is
	// wrong, such as the 10 minute block after repeated failed key checks.
	maxRetryAfter = 90 * time.Second
)

// Config configures a Client.
type Config struct {
	APIKey string
	// Endpoint defaults to DefaultEndpoint.
	Endpoint  string
	UserAgent string
	// RetryWait is the wait before the first retry when the API doesn't name
	// one. It doubles with each retry, and defaults to a second.
	RetryWait time.Duration
}

// Client talks to the HostHatch API. It is safe for concurrent use.
type Client struct {
	apiKey    string
	endpoint  string
	userAgent string
	retryWait time.Duration
	http      *http.Client
}

// New returns a client for the given configuration.
func New(cfg Config) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("an API key is required")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultEndpoint
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid endpoint %q: it must be an http or https URL", cfg.Endpoint)
	}
	if cfg.RetryWait == 0 {
		cfg.RetryWait = time.Second
	}
	return &Client{
		apiKey:    cfg.APIKey,
		endpoint:  strings.TrimRight(cfg.Endpoint, "/"),
		userAgent: cfg.UserAgent,
		retryWait: cfg.RetryWait,
		http:      &http.Client{Timeout: requestTimeout},
	}, nil
}

// do sends a request, with in as its JSON body unless it is nil, and decodes
// the answer into out unless that is nil.
//
// It retries rate limits and upstream failures. That is safe for reads, and for
// changes the API makes safe to repeat, which is every change that neither
// starts an action nor places an order. Use doOnce for those.
//
// uncertain reports whether an attempt before the last one may have taken
// effect although its answer was lost, so that a create answered with a
// conflict may have conflicted with itself.
func (c *Client) do(ctx context.Context, method, path string, in, out any) (uncertain bool, err error) {
	return c.send(ctx, method, path, "", in, out)
}

// doOnce is do for a request that starts an action or places an order. However
// often it is sent, the API carries it out once.
func (c *Client) doOnce(ctx context.Context, path string, in, out any) (uncertain bool, err error) {
	return c.send(ctx, http.MethodPost, path, rand.Text(), in, out)
}

func (c *Client) send(ctx context.Context, method, path, idempotencyKey string, in, out any) (uncertain bool, err error) {
	var body []byte
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return false, fmt.Errorf("encoding request: %w", err)
		}
	}

	wait := c.retryWait
	for attempt := 1; ; attempt++ {
		result := c.attempt(ctx, method, path, idempotencyKey, body, out)
		tflog.Debug(ctx, "HostHatch API request", map[string]any{
			"method": method, "path": path, "status": result.status, "attempt": attempt,
		})
		if result.err == nil {
			return uncertain, nil
		}
		if ctx.Err() != nil {
			return uncertain, ctx.Err()
		}

		delay := wait
		if result.retryAfter != nil {
			delay = *result.retryAfter
		}
		retry := result.retry || (uncertain && IsCode(result.err, CodeConflict))
		if !retry || attempt == maxAttempts || delay > maxRetryAfter {
			return uncertain, result.err
		}
		uncertain = uncertain || result.uncertain

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return uncertain, ctx.Err()
		case <-timer.C:
		}
		wait *= 2
	}
}

type attemptResult struct {
	status     int
	err        error
	retry      bool           // Sending the request again may help.
	uncertain  bool           // The request may have taken effect despite err.
	retryAfter *time.Duration // How long the API asked to wait, if it did.
}

func (c *Client) attempt(ctx context.Context, method, path, idempotencyKey string, body []byte, out any) attemptResult {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, reader)
	if err != nil {
		return attemptResult{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return attemptResult{err: err, retry: true, uncertain: true}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return attemptResult{
			status: resp.StatusCode, retry: true, uncertain: true,
			err: fmt.Errorf("reading response: %w", err),
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		result := attemptResult{status: resp.StatusCode, err: newError(resp.StatusCode, data)}
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			result.retry = true
			result.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		case http.StatusBadGateway, http.StatusGatewayTimeout:
			result.retry = true
			result.uncertain = true
		}
		return result
	}

	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return attemptResult{status: resp.StatusCode, err: fmt.Errorf("decoding response: %w", err)}
		}
	}
	return attemptResult{status: resp.StatusCode}
}

func parseRetryAfter(value string) *time.Duration {
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 0 {
		return nil
	}
	d := time.Duration(seconds) * time.Second
	return &d
}

func projectPath(project string) string {
	return "/projects/" + url.PathEscape(project) + "/"
}
