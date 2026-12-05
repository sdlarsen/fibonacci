package auth

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// RejectFunc handles rejected authentication requests with a structured error response.
type RejectFunc func(w http.ResponseWriter, r *http.Request, status int, reason, detail string)

// Options configures trusted-proxy identity extraction.
type Options struct {
	Disabled       bool
	TrustedProxies []netip.Prefix
	UserHeader     string
	GroupsHeader   string
	AdminRole      string
	OnReject       RejectFunc
}

// NewMiddleware validates the immediate TCP peer against TrustedProxies and extracts
// forwarded user/group headers into the request context.
// When Disabled is true, incoming identity headers are ignored and an anonymous identity is injected.
func NewMiddleware(opts Options) func(http.Handler) http.Handler {
	onReject := opts.OnReject
	if onReject == nil {
		onReject = defaultReject
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if opts.Disabled {
				id := Identity{
					User:          "anonymous",
					Tier:          TierAnonymous,
					Authenticated: false,
				}
				next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
				return
			}

			peerIP, ok := parsePeerIP(r.RemoteAddr)
			if !ok || !isTrustedPeer(peerIP, opts.TrustedProxies) {
				onReject(w, r, http.StatusForbidden, "untrusted_proxy", "direct peer is not a trusted reverse proxy")
				return
			}

			userValues := r.Header.Values(opts.UserHeader)
			if len(userValues) > 1 {
				onReject(w, r, http.StatusBadRequest, "ambiguous_user_header", "multiple user identity headers received")
				return
			}

			var user string
			if len(userValues) == 1 {
				user = strings.TrimSpace(userValues[0])
			}
			if user == "" {
				onReject(w, r, http.StatusUnauthorized, "missing_user_header", "missing authenticated user identity header")
				return
			}
			if hasControlChars(user) {
				onReject(w, r, http.StatusBadRequest, "invalid_user_header", "user identity header contains invalid control characters")
				return
			}

			groupValues := r.Header.Values(opts.GroupsHeader)
			if slices.ContainsFunc(groupValues, hasControlChars) {
				onReject(w, r, http.StatusBadRequest, "invalid_groups_header", "groups header contains invalid control characters")
				return
			}

			roles := parseRoles(groupValues)
			tier := TierUser
			if opts.AdminRole != "" && slices.Contains(roles, opts.AdminRole) {
				tier = TierAdmin
			}

			id := Identity{
				User:          user,
				Roles:         roles,
				Tier:          tier,
				Authenticated: true,
			}
			next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
		})
	}
}

func parsePeerIP(remoteAddr string) (netip.Addr, bool) {
	if remoteAddr == "" {
		return netip.Addr{}, false
	}
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap(), true
	}
	if addr, err := netip.ParseAddr(remoteAddr); err == nil {
		return addr.Unmap(), true
	}
	return netip.Addr{}, false
}

func isTrustedPeer(addr netip.Addr, trusted []netip.Prefix) bool {
	return slices.ContainsFunc(trusted, func(p netip.Prefix) bool {
		return p.Contains(addr)
	})
}

func hasControlChars(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	})
}

func parseRoles(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	roles := make([]string, 0, len(values))
	for _, raw := range values {
		for token := range strings.SplitSeq(raw, ",") {
			role := strings.TrimSpace(token)
			if role == "" {
				continue
			}
			if _, ok := seen[role]; ok {
				continue
			}
			seen[role] = struct{}{}
			roles = append(roles, role)
		}
	}
	return roles
}

func defaultReject(w http.ResponseWriter, _ *http.Request, status int, _ string, detail string) {
	http.Error(w, detail, status)
}
