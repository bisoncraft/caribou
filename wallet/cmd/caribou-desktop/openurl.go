// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//go:build cgo

package main

import (
	"fmt"
	"net/url"
)

// externalURL returns rawURL in the form to hand to the system's URL opener,
// or an error if it isn't an absolute http or https URL with a host. The
// openers on Linux and Windows also start local files and other protocol
// handlers, so nothing else is passed to them.
func externalURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("only http and https links are opened, not %q", u.Scheme)
	}
	if u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("link %q has no host", rawURL)
	}
	return u.String(), nil
}

// navigationGuard runs in every page the webview loads, before the page's own
// scripts. It keeps the webview on the app: a link or window.open to another
// origin is opened in the system's browser through openUrl instead of in the
// webview, where the page would get the webview's bindings. Links to anything
// but http or https are not followed at all.
const navigationGuard = `(function () {
  function outside (href) {
    var u
    try { u = new URL(href, location.href) } catch (e) { return null }
    if (u.origin === location.origin) return null
    return u
  }
  function openOutside (u) {
    if ((u.protocol === 'https:' || u.protocol === 'http:') && window.openUrl) window.openUrl(u.href)
  }
  function onClick (e) {
    var a = e.target && e.target.closest ? e.target.closest('a[href]') : null
    if (!a) return
    var u = outside(a.href)
    if (!u) return
    e.preventDefault()
    e.stopPropagation()
    openOutside(u)
  }
  document.addEventListener('click', onClick, true)
  document.addEventListener('auxclick', onClick, true)
  var open = window.open
  window.open = function (href) {
    if (href !== undefined && href !== null) {
      var u = outside(String(href))
      if (u) {
        openOutside(u)
        return null
      }
    }
    return open.apply(window, arguments)
  }
})()`
