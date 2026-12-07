// Package proxy provides the CaddyDriver implementation of the Driver
// interface. It manages routes via the Caddy admin API with atomic load
// and last-known-good rollback.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// CaddyDriver manages routes via the Caddy admin API.
type CaddyDriver struct {
	adminURL string
	client   *http.Client
}

func NewCaddyDriver(adminURL string) *CaddyDriver {
	return &CaddyDriver{
		adminURL: adminURL,
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

// SetRoutes replaces the full route table atomically. If the new config
// fails to load, the previous config is kept.
func (d *CaddyDriver) SetRoutes(ctx context.Context, routes []Route) error {
	cfg, err := buildCaddyConfig(routes)
	if err != nil {
		return fmt.Errorf("build config: %w", err)
	}

	// Get current config for rollback.
	prev, err := d.getConfig(ctx)
	if err != nil {
		return fmt.Errorf("get current config: %w", err)
	}

	// Try loading the new config.
	if err := d.loadConfig(ctx, cfg); err != nil {
		// Rollback to previous config.
		if prev != nil {
			if rerr := d.loadConfig(ctx, prev); rerr != nil {
				return fmt.Errorf("new config failed: %v; rollback also failed: %v", err, rerr)
			}
		}
		return err
	}
	return nil
}

// EnsureCertificates triggers certificate issuance for the given domains.
func (d *CaddyDriver) EnsureCertificates(ctx context.Context, domains []Domain) error {
	// Caddy manages certificates automatically based on route config.
	// This is a no-op in MVP; cert issuance happens via the ACME module.
	return nil
}

// ---- Caddy config building -----------------------------------------------

type caddyConfig struct {
	Apps map[string]json.RawMessage `json:"apps"`
}

type caddyHTTPApp struct {
	Servers map[string]caddyServer `json:"servers"`
}

type caddyServer struct {
	Listen  []string      `json:"listen,omitempty"`
	Routes  []caddyRoute  `json:"routes,omitempty"`
}

type caddyRoute struct {
	Match  []caddyMatch     `json:"match,omitempty"`
	Handle []caddyHandler   `json:"handle,omitempty"`
}

type caddyMatch struct {
	Host []string `json:"host,omitempty"`
	Path []string `json:"path,omitempty"`
}

type caddyHandler struct {
	Handler     string          `json:"handler"`
	Routes      []caddyRoute    `json:"routes,omitempty"`
	Upstreams   []caddyUpstream `json:"upstreams,omitempty"`
	Root        string          `json:"root,omitempty"`
	StatusCode  int             `json:"status_code,omitempty"`
	To          string          `json:"to,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

type caddyUpstream struct {
	Dial string `json:"dial"`
}

func buildCaddyConfig(routes []Route) (json.RawMessage, error) {
	serverRoutes := make([]caddyRoute, 0, len(routes))
	for _, r := range routes {
		route := caddyRoute{
			Match: []caddyMatch{},
		}
		if r.Hostname != "" {
			route.Match = append(route.Match, caddyMatch{Host: []string{r.Hostname}})
		}
		if r.PathPrefix != "" {
			route.Match = append(route.Match, caddyMatch{Path: []string{r.PathPrefix}})
		}

		if r.RedirectTo != "" {
			route.Handle = []caddyHandler{
				{
					Handler:   "redirect",
					StatusCode: 302,
					To:        r.RedirectTo,
				},
			}
		} else if r.Static != nil {
			route.Handle = []caddyHandler{
				{
					Handler: "file_server",
					Root:    r.Static.Root,
				},
			}
		} else {
			upstreams := []caddyUpstream{{Dial: r.Upstream}}
			route.Handle = []caddyHandler{
				{
					Handler:    "reverse_proxy",
					Upstreams:  upstreams,
					Headers:    r.Headers,
				},
			}
		}
		serverRoutes = append(serverRoutes, route)
	}

	httpApp := caddyHTTPApp{
		Servers: map[string]caddyServer{
			"srv0": {
				Listen:  []string{":80", ":443"},
				Routes:  serverRoutes,
			},
		},
	}
	httpAppJSON, err := json.Marshal(httpApp)
	if err != nil {
		return nil, err
	}
	cfg := caddyConfig{
		Apps: map[string]json.RawMessage{
			"http": httpAppJSON,
		},
	}
	return json.Marshal(cfg)
}

// ---- Caddy admin API calls -----------------------------------------------

func (d *CaddyDriver) getConfig(ctx context.Context) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", d.adminURL+"/config", nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (d *CaddyDriver) loadConfig(ctx context.Context, cfg json.RawMessage) error {
	body := bytes.NewReader(cfg)
	req, err := http.NewRequestWithContext(ctx, "POST", d.adminURL+"/load", body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("config load failed: %s", string(respBody))
	}
	return nil
}

var (
	ErrProxyUnavailable = errors.New("proxy unavailable")
)
