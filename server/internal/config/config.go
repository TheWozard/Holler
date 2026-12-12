// Package config loads holler's settings from the environment.
package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
)

// Config holds holler's settings. The keys and OIDC settings are added in
// plan steps 3 and 4.
type Config struct {
	// Addr is the address to listen on, such as ":8080".
	Addr string

	// Dev turns on dev mode: holler proxies WebSockets to Centrifugo and the
	// front end to the Vite dev server, standing in for the edge proxy.
	Dev bool
	// CentrifugoURL is where WebSockets go in dev mode.
	CentrifugoURL *url.URL
	// DevWebURL is the Vite dev server, used in dev mode.
	DevWebURL *url.URL
}

// Load reads the config through getenv, usually os.Getenv.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{Addr: getenv("HOLLER_ADDR")}
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}

	if v := getenv("HOLLER_DEV"); v != "" {
		dev, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("HOLLER_DEV: %w", err)
		}
		cfg.Dev = dev
	}

	if cfg.Dev {
		var err error
		if cfg.CentrifugoURL, err = requireURL(getenv, "CENTRIFUGO_URL"); err != nil {
			return Config{}, err
		}
		if cfg.DevWebURL, err = requireURL(getenv, "HOLLER_DEV_WEB_URL"); err != nil {
			return Config{}, err
		}
	}

	return cfg, nil
}

func requireURL(getenv func(string) string, name string) (*url.URL, error) {
	v := getenv(name)
	if v == "" {
		return nil, fmt.Errorf("%s is required in dev mode", name)
	}
	u, err := url.Parse(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%s: want an http or https URL with a host", name)
	}
	return u, nil
}

// LoopbackAddr turns a listen address such as ":8080" into one a local
// client can dial, such as "127.0.0.1:8080".
func LoopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
