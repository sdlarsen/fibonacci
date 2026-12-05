package auth_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"testing"

	"github.com/sdlarsen/fibonacci/internal/auth"
)

type rejection struct {
	status int
	reason string
	detail string
}

func newTestMiddleware(disabled bool, cidrs ...string) (func(http.Handler) http.Handler, *[]rejection) {
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		prefixes = append(prefixes, netip.MustParsePrefix(c))
	}
	var rejections []rejection
	mw := auth.NewMiddleware(auth.Options{
		Disabled:       disabled,
		TrustedProxies: prefixes,
		UserHeader:     "X-Forwarded-User",
		GroupsHeader:   "X-Forwarded-Groups",
		AdminRole:      "admin",
		OnReject: func(w http.ResponseWriter, _ *http.Request, status int, reason, detail string) {
			rejections = append(rejections, rejection{status: status, reason: reason, detail: detail})
			w.WriteHeader(status)
		},
	})
	return mw, &rejections
}

func TestMiddlewareDisabledIgnoresForwardedHeaders(t *testing.T) {
	mw, rejections := newTestMiddleware(true, "127.0.0.1/32")

	var got auth.Identity
	var ok bool
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok = auth.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fibonacci/5", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("X-Forwarded-User", "søren")
	req.Header.Set("X-Forwarded-Groups", "admin")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(*rejections) != 0 {
		t.Fatalf("unexpected rejections: %+v", *rejections)
	}
	if !ok {
		t.Fatal("expected identity in context")
	}
	if got.Authenticated || got.Tier != auth.TierAnonymous || got.User != "anonymous" || len(got.Roles) != 0 {
		t.Fatalf("unexpected identity in disabled mode: %+v", got)
	}
}

func TestMiddlewareTrustedProxyAndRoles(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		userHeader []string
		groups     []string
		wantStatus int
		wantReason string
		wantID     auth.Identity
	}{
		{
			name:       "untrusted peer rejected even with valid headers",
			remoteAddr: "198.51.100.20:4444",
			userHeader: []string{"søren"},
			groups:     []string{"admin"},
			wantStatus: http.StatusForbidden,
			wantReason: "untrusted_proxy",
		},
		{
			name:       "invalid remote addr rejected",
			remoteAddr: "invalid-addr",
			userHeader: []string{"alice"},
			wantStatus: http.StatusForbidden,
			wantReason: "untrusted_proxy",
		},
		{
			name:       "missing user header rejected",
			remoteAddr: "127.0.0.1:5000",
			wantStatus: http.StatusUnauthorized,
			wantReason: "missing_user_header",
		},
		{
			name:       "blank user header rejected",
			remoteAddr: "127.0.0.1:5000",
			userHeader: []string{"   "},
			wantStatus: http.StatusUnauthorized,
			wantReason: "missing_user_header",
		},
		{
			name:       "multiple user headers rejected",
			remoteAddr: "127.0.0.1:5000",
			userHeader: []string{"alice", "bob"},
			wantStatus: http.StatusBadRequest,
			wantReason: "ambiguous_user_header",
		},
		{
			name:       "control character in user header rejected",
			remoteAddr: "127.0.0.1:5000",
			userHeader: []string{"alice\x00"},
			wantStatus: http.StatusBadRequest,
			wantReason: "invalid_user_header",
		},
		{
			name:       "control character in groups header rejected",
			remoteAddr: "127.0.0.1:5000",
			userHeader: []string{"alice"},
			groups:     []string{"user\x7f"},
			wantStatus: http.StatusBadRequest,
			wantReason: "invalid_groups_header",
		},
		{
			name:       "trusted ipv4 standard user",
			remoteAddr: "10.1.2.3:8443",
			userHeader: []string{" alice "},
			groups:     []string{"reader, viewer , reader, "},
			wantStatus: http.StatusOK,
			wantID: auth.Identity{
				User:          "alice",
				Roles:         []string{"reader", "viewer"},
				Tier:          auth.TierUser,
				Authenticated: true,
			},
		},
		{
			name:       "trusted ipv6 admin via multiple headers",
			remoteAddr: "[::1]:9000",
			userHeader: []string{"bob"},
			groups:     []string{"ops, dev", "admin, ops"},
			wantStatus: http.StatusOK,
			wantID: auth.Identity{
				User:          "bob",
				Roles:         []string{"ops", "dev", "admin"},
				Tier:          auth.TierAdmin,
				Authenticated: true,
			},
		},
		{
			name:       "ipv4-mapped ipv6 unmapped against ipv4 cidr",
			remoteAddr: "[::ffff:127.0.0.1]:4321",
			userHeader: []string{"carol"},
			groups:     []string{"admin"},
			wantStatus: http.StatusOK,
			wantID: auth.Identity{
				User:          "carol",
				Roles:         []string{"admin"},
				Tier:          auth.TierAdmin,
				Authenticated: true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mw, rejections := newTestMiddleware(false, "127.0.0.1/32", "10.0.0.0/8", "::1/128")

			var gotID auth.Identity
			calledNext := false
			h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calledNext = true
				gotID, _ = auth.FromContext(r.Context())
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/api/v1/fibonacci/5", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, u := range tc.userHeader {
				req.Header.Add("X-Forwarded-User", u)
			}
			for _, g := range tc.groups {
				req.Header.Add("X-Forwarded-Groups", g)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus != http.StatusOK {
				if calledNext {
					t.Fatal("next handler should not be called on rejection")
				}
				if len(*rejections) != 1 || (*rejections)[0].reason != tc.wantReason {
					t.Fatalf("rejections = %+v, want reason %q", *rejections, tc.wantReason)
				}
				return
			}
			if !calledNext {
				t.Fatal("expected next handler to be called")
			}
			if !reflect.DeepEqual(gotID, tc.wantID) {
				t.Fatalf("identity = %+v, want %+v", gotID, tc.wantID)
			}
		})
	}
}
