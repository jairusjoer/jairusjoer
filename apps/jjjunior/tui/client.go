package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
)

// client talks to the server over its socket.
type client struct{ http *http.Client }

func newClient(socket string) *client {
	return &client{&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func (c *client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://jjjunior"+path, reader)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(res.Body, 1000))
		_ = res.Body.Close()
		return nil, errors.New(strings.TrimSpace(string(message)))
	}
	return res, nil
}

func (c *client) call(method, path string, body, into any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if into == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(into)
}

func (c *client) status() (s protocol.Status, err error) {
	return s, c.call("GET", "/status", nil, &s)
}

func (c *client) config() (cfg protocol.Config, err error) {
	return cfg, c.call("GET", "/config", nil, &cfg)
}

func (c *client) save(cfg protocol.Config) error { return c.call("PUT", "/config", cfg, nil) }

func (c *client) abort(issue string) error {
	return c.call("POST", "/issues/"+url.PathEscape(issue)+"/abort", nil, nil)
}

func (c *client) refresh() error { return c.call("POST", "/refresh", nil, nil) }

// events calls connected once the stream is open and then handle for every
// event, until the stream ends.
func (c *client) events(ctx context.Context, connected func(), handle func(protocol.Event)) error {
	res, err := c.request(ctx, "GET", "/events", nil)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	connected()
	reader := bufio.NewReader(res.Body)
	for {
		line, err := reader.ReadString('\n')
		if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data: "); ok {
			var e protocol.Event
			if err := json.Unmarshal([]byte(data), &e); err != nil {
				return fmt.Errorf("event: %w", err)
			}
			handle(e)
		}
		if err != nil {
			return err
		}
	}
}
