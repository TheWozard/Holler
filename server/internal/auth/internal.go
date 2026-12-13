package auth

import (
	"errors"
	"net/http"
	"net/url"
)

// internalClient returns a copy of c that sends requests for the issuer's
// origin to internal instead (OIDC_INTERNAL_URL). Only the connection
// changes: the Host header stays the issuer's, and discovery and token
// checks still use the issuer URL, so a provider at the wrong address can't
// pass for the real one.
func internalClient(c *http.Client, issuer, internal string) (*http.Client, error) {
	from, err := url.Parse(issuer)
	if err != nil || from.Host == "" {
		return nil, errors.New("auth: bad issuer URL")
	}
	to, err := url.Parse(internal)
	if err != nil || to.Host == "" {
		return nil, errors.New("auth: bad internal provider URL")
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cp := *c
	cp.Transport = &internalTransport{base: base, scheme: from.Scheme, host: from.Host, to: to}
	return &cp, nil
}

type internalTransport struct {
	base         http.RoundTripper
	scheme, host string
	to           *url.URL
}

func (t *internalTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != t.scheme || r.URL.Host != t.host {
		return t.base.RoundTrip(r)
	}
	r2 := r.Clone(r.Context())
	r2.URL.Scheme = t.to.Scheme
	// r2.Host is still the issuer's host: requests set it from their URL.
	r2.URL.Host = t.to.Host
	// As the edge proxy would say, for a provider that trusts it.
	r2.Header.Set("X-Forwarded-Proto", t.scheme)
	r2.Header.Set("X-Forwarded-Host", t.host)
	return t.base.RoundTrip(r2)
}
