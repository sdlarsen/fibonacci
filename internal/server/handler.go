package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/sdlarsen/fibonacci/internal/auth"
	"github.com/sdlarsen/fibonacci/internal/fibonacci"
)

type problemDetails struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail"`
	RequestID string `json:"request_id,omitempty"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	writeProblemWithRequestID(w, requestIDFromContext(r.Context()), status, code, detail)
}

func writeProblemWithRequestID(w http.ResponseWriter, requestID string, status int, code, detail string) {
	problem := problemDetails{
		Type:      "urn:fibonacci:problem:" + code,
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		RequestID: requestID,
	}
	payload, err := json.Marshal(problem)
	if err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	payload = append(payload, '\n')

	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

type fibRejection struct {
	status  int
	outcome string
	reason  string
	code    string
	detail  string
}

type fibonacciAudit struct {
	identity      auth.Identity
	rawN          string
	requestedN    int
	effectiveMaxN int
	outcome       string
	reason        string
	status        int
	start         time.Time
}

func (s *Server) handleFibonacci(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id, _ := auth.FromContext(r.Context())

	if id.Authenticated {
		s.metrics.ObserveUser(id.User)
	}

	rawN := r.PathValue("n")
	effectiveMax := s.effectiveMaxN(id)

	reject := func(requestedN int, rej fibRejection) {
		s.auditFibonacci(r, fibonacciAudit{
			identity:      id,
			rawN:          rawN,
			requestedN:    requestedN,
			effectiveMaxN: effectiveMax,
			outcome:       rej.outcome,
			reason:        rej.reason,
			status:        rej.status,
			start:         start,
		})
		s.metrics.RecordFibonacciRequest(string(id.Tier), rej.outcome)
		writeProblem(w, r, rej.status, rej.code, rej.detail)
	}

	n, rej := s.parseAndAuthorizeN(rawN, effectiveMax)
	if rej != nil {
		reject(n, *rej)
		return
	}

	seq, err := fibonacci.Sequence(r.Context(), n)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			reject(n, fibRejection{
				status:  http.StatusServiceUnavailable,
				outcome: "cancelled",
				reason:  "context_cancelled",
				code:    "request_cancelled",
				detail:  "request cancelled before computation finished",
			})
			return
		}
		s.logger.ErrorContext(r.Context(), "unexpected fibonacci computation error", "error", err, "request_id", requestIDFromContext(r.Context()))
		reject(n, fibRejection{
			status:  http.StatusInternalServerError,
			outcome: "error",
			reason:  "computation_failed",
			code:    "internal_error",
			detail:  "failed to compute fibonacci sequence",
		})
		return
	}

	payload, err := json.Marshal(seq)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "failed to marshal fibonacci response", "error", err, "request_id", requestIDFromContext(r.Context()))
		reject(n, fibRejection{
			status:  http.StatusInternalServerError,
			outcome: "error",
			reason:  "marshal_failed",
			code:    "internal_error",
			detail:  "failed to encode response",
		})
		return
	}
	payload = append(payload, '\n')

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)

	s.metrics.RecordFibonacciRequest(string(id.Tier), "allowed")
	s.metrics.ObserveRequestedN(n)
	s.auditFibonacci(r, fibonacciAudit{
		identity:      id,
		rawN:          rawN,
		requestedN:    n,
		effectiveMaxN: effectiveMax,
		outcome:       "allowed",
		reason:        "ok",
		status:        http.StatusOK,
		start:         start,
	})
}

func (s *Server) effectiveMaxN(id auth.Identity) int {
	if id.Tier == auth.TierAdmin {
		return s.cfg.AdminMaxN
	}
	return s.cfg.DefaultMaxN
}

func (s *Server) parseAndAuthorizeN(rawN string, effectiveMax int) (int, *fibRejection) {
	n, err := strconv.Atoi(rawN)
	if err != nil {
		return 0, &fibRejection{
			status:  http.StatusBadRequest,
			outcome: "denied_invalid",
			reason:  "invalid_input",
			code:    "invalid_input",
			detail:  "path parameter n must be an integer",
		}
	}
	if n < 0 {
		return n, &fibRejection{
			status:  http.StatusBadRequest,
			outcome: "denied_negative",
			reason:  "negative_input",
			code:    "negative_input",
			detail:  "n must be a non-negative integer",
		}
	}
	if n > s.cfg.AdminMaxN {
		return n, &fibRejection{
			status:  http.StatusBadRequest,
			outcome: "denied_limit",
			reason:  "exceeds_service_max",
			code:    "limit_exceeded",
			detail:  fmt.Sprintf("requested n=%d exceeds service maximum %d", n, s.cfg.AdminMaxN),
		}
	}
	if n > effectiveMax {
		if !s.cfg.AuthDisabled {
			return n, &fibRejection{
				status:  http.StatusForbidden,
				outcome: "denied_limit",
				reason:  "exceeds_tier_limit",
				code:    "forbidden_limit",
				detail:  fmt.Sprintf("requested n=%d exceeds the limit (%d) permitted for your account", n, effectiveMax),
			}
		}
		return n, &fibRejection{
			status:  http.StatusBadRequest,
			outcome: "denied_limit",
			reason:  "exceeds_default_limit",
			code:    "limit_exceeded",
			detail:  fmt.Sprintf("requested n=%d exceeds default maximum %d", n, effectiveMax),
		}
	}
	return n, nil
}

func (s *Server) handleAuthReject(w http.ResponseWriter, r *http.Request, status int, reason, detail string) {
	s.metrics.RecordAuthRejection(reason)
	s.metrics.RecordFibonacciRequest(string(auth.TierAnonymous), "denied_auth")

	s.logger.WarnContext(r.Context(), "authentication rejected",
		"audit", true,
		"event", "auth.rejected",
		"request_id", requestIDFromContext(r.Context()),
		"outcome", "denied",
		"reason", reason,
		"status", status,
		"method", r.Method,
		"path", r.URL.Path,
		"remote_addr", r.RemoteAddr,
	)

	writeProblem(w, r, status, reason, detail)
}

func (s *Server) auditFibonacci(r *http.Request, entry fibonacciAudit) {
	actor := entry.identity.User
	if actor == "" {
		actor = "anonymous"
	}
	tier := string(entry.identity.Tier)
	if tier == "" {
		tier = string(auth.TierAnonymous)
	}

	s.logger.InfoContext(r.Context(), "fibonacci request processed",
		"audit", true,
		"event", "fibonacci.access",
		"request_id", requestIDFromContext(r.Context()),
		"actor", actor,
		"tier", tier,
		"roles", entry.identity.Roles,
		"raw_n", entry.rawN,
		"requested_n", entry.requestedN,
		"effective_max_n", entry.effectiveMaxN,
		"outcome", entry.outcome,
		"reason", entry.reason,
		"status", entry.status,
		"remote_addr", r.RemoteAddr,
		"duration_ms", time.Since(entry.start).Milliseconds(),
	)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !s.ready.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"shutting_down"}` + "\n"))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ready"}` + "\n"))
}
