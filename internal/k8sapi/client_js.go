//go:build js

// The browser has no pod, no service account and no API server, so the
// playground links none of client.go: no crypto/tls, no crypto/x509 (and
// with them RSA, ECDSA and Ed25519), no net/http client. InCluster is the
// same answer the native build gives in the playground (no
// KUBERNETES_SERVICE_HOST), and New and Do refuse the way a native call
// without a service account does. The Client type keeps the fields the
// callers read, and no *http.Client: a concrete one would keep the whole
// HTTP client linked.
package k8sapi

import (
	"errors"
	"net/http"
)

// InCluster is false: there is no pod around a browser tab.
func InCluster() bool { return false }

// Client has the fields the leader and retain packages read.
type Client struct {
	Base      string
	Namespace string
}

var errNoCluster = errors.New("k8sapi: no Kubernetes API in the browser")

// New always fails: there is no mounted service account.
func New() (*Client, error) { return nil, errNoCluster }

// Do always fails: there is no API server to ask.
func (c *Client) Do(method, path string, body []byte) (*http.Response, error) {
	return nil, errNoCluster
}
