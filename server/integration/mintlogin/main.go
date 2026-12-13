//go:build integration

// Command mintlogin prints a login cookie for a test host, signed with the
// cookie keys in HOLLER_COOKIE_KEYS, so integration tests can act as a
// signed-in host without an OIDC provider. It is built only with the
// integration tag and never ships in holler.
//
// It prints "<cookie name>=<value>": a working login for 12 hours on any
// holler with the same keys. scripts/test-centrifugo.sh keeps it in an
// environment variable and never prints it.
package main

import (
	"fmt"
	"net/url"
	"os"

	"github.com/TheWozard/holler/server/internal/auth"
	"github.com/TheWozard/holler/server/internal/config"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mintlogin:", err)
		os.Exit(1)
	}
}

func run() error {
	keys, err := config.CookieKeys(os.Getenv("HOLLER_COOKIE_KEYS"))
	if err != nil {
		return err
	}
	a, err := auth.New(auth.Options{PublicURL: &url.URL{Scheme: "https", Host: "localhost"}, CookieKeys: keys})
	if err != nil {
		return err
	}
	v, err := a.EncodeLogin(auth.User{ID: "https://integration.test#contract-host", Name: "Contract test host"})
	if err != nil {
		return err
	}
	fmt.Printf("%s=%s\n", auth.LoginCookie, v)
	return nil
}
