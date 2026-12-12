//go:build !windows && !darwin && !linux

package update

import (
	"net/http"
	"net/url"
)

func systemUpdateProxy(req *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(req)
}
