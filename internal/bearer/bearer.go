// Package bearer holds the optional bearer token of the event trigger and the
// event capture APIs of SDD section 3.3. The server half checks the token, and
// the client half sends it.
package bearer

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

// HealthPath is the one path that stays open when a token is set. The container
// health check and the kubelet probe carry no token.
const HealthPath = "/health"

const scheme = "Bearer"

// Require returns next unchanged when token is empty. Otherwise it answers 401
// to a request for any path except HealthPath that does not carry the header
// "Authorization: Bearer <token>".
func Require(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == HealthPath || matches(r.Header.Get("Authorization"), want) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", scheme+` realm="citadel"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("{\"error\":\"missing or invalid bearer token\"}\n"))
	})
}

// matches compares the digests, so the comparison takes the same time for a
// presented token of any length.
func matches(header string, want [sha256.Size]byte) bool {
	got, ok := cutScheme(header)
	if !ok || got == "" {
		return false
	}
	sum := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(sum[:], want[:]) == 1
}

// cutScheme returns the credential of a bearer Authorization header. RFC 6750
// makes the scheme name case insensitive.
func cutScheme(header string) (string, bool) {
	name, credential, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(name, scheme) {
		return "", false
	}
	return credential, true
}

// Set adds the header "Authorization: Bearer <token>" to req. Set does nothing
// when token is empty, so a client with no token sends what it sent before.
func Set(req *http.Request, token string) {
	if token == "" {
		return
	}
	req.Header.Set("Authorization", scheme+" "+token)
}
