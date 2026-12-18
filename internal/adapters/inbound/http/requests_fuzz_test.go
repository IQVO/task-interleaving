package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	inboundhttp "github.com/claudioed/task-interleaving/internal/adapters/inbound/http"
)

// fuzzRouter is the real router over in-memory repositories that never fail, with the SITE-1
// layout, task pool and policy and one station (STN-07) holding an Active hint, so mutated
// requests reach the success paths as well as every rejection. The Idempotency-Key middleware
// guards the POST, as in the binary.
func fuzzRouter(t *testing.T) http.Handler {
	t.Helper()
	w := newWorld()
	f := &fixture{world: w}
	f.seedWorld(t)
	srv, _ := w.server(true)
	router := inboundhttp.NewRouter(srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/sites/SITE-1/policy", strings.NewReader(policyBody))
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed policy: %d %s", rec.Code, rec.Body)
	}
	f.complete(t, "STN-07", "task-8a1f")
	return router
}

// fuzzServe sends one request, or skips the fuzz input when net/http cannot even build it.
func fuzzServe(t *testing.T, router http.Handler, method, target string, body []byte, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, bytes.NewReader(body))
	if err != nil || req.URL == nil {
		t.Skip()
	}
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] != "" {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// requireNoServerError: with healthy repositories no input is the server's fault, and every
// answer that carries a body is well-formed JSON.
func requireNoServerError(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	if rec.Code >= http.StatusInternalServerError {
		t.Fatalf("%s answered %d: %s", what, rec.Code, rec.Body)
	}
	ct := rec.Header().Get("Content-Type")
	if rec.Body.Len() > 0 && strings.HasPrefix(ct, "application/") && strings.Contains(ct, "json") && !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("%s answered %d with invalid JSON %q", what, rec.Code, rec.Body)
	}
}

// FuzzDeclarePolicyRequest: PUT /sites/{siteId}/policy with any site, If-Match and body never
// answers 5xx; a 200 carries the new version as its ETag.
func FuzzDeclarePolicyRequest(f *testing.F) {
	f.Add("SITE-1", `"1"`, []byte(policyBody))
	f.Add("SITE-2", "", []byte(`{"maxDetourM":1e308,"maxCandidates":5,"hintTtlSeconds":2147483647,"eligibleTaskTypes":["PICK"]}`))
	f.Add("SITE-1", "*", []byte(`{"maxDetourM":-1}`))
	f.Add("a%2Fb", "99999999999999999999", []byte(`{}`))
	f.Add("SITE-1", "", []byte(`{"maxDetourM":25,"maxCandidates":3,"hintTtlSeconds":90.5,"eligibleTaskTypes":null}`))
	f.Fuzz(func(t *testing.T, site, ifMatch string, body []byte) {
		router := fuzzRouter(t)
		rec := fuzzServe(t, router, http.MethodPut, "/sites/"+url.PathEscape(site)+"/policy", body, "If-Match", ifMatch, "Content-Type", "application/json")
		requireNoServerError(t, rec, "PUT policy")
		if rec.Code == http.StatusOK && !strings.HasPrefix(rec.Header().Get("ETag"), `"`) {
			t.Fatalf("PUT policy 200 without an ETag: %v", rec.Header())
		}
	})
}

// FuzzReadRequests: the read endpoints with any path ids and query parameters never answer 5xx.
func FuzzReadRequests(f *testing.F) {
	f.Add("STN-07", "SITE-1", "hint-test-001", "Active", "", "1")
	f.Add("", "", "", "Bogus", "aGludC10ZXN0LTAwMQ", "0")
	f.Add("a b", "a/b", "hint-", "", "!!!", "501")
	f.Add("STN-07", "SITE-1", "hint-test-001", "", "aGludC10ZXN0LTAwMQ", "-1")
	f.Fuzz(func(t *testing.T, station, site, hint, state, cursor, limit string) {
		router := fuzzRouter(t)
		q := url.Values{"stationId": {station}, "siteId": {site}, "state": {state}, "cursor": {cursor}, "limit": {limit}}
		for _, target := range []string{
			"/hints?" + q.Encode(),
			"/hints/" + url.PathEscape(hint),
			"/stations/" + url.PathEscape(station),
			"/sites/" + url.PathEscape(site) + "/policy",
		} {
			requireNoServerError(t, fuzzServe(t, router, http.MethodGet, target, nil), "GET "+target)
		}
	})
}

// FuzzRecommendationRequest: POST /recommendations with any Idempotency-Key and body never
// answers 5xx.
func FuzzRecommendationRequest(f *testing.F) {
	f.Add("k-1", []byte(`{"stationId":"STN-07"}`))
	f.Add("k-2", []byte(`{"stationId":"STN-07","fromLocation":"A-01"}`))
	f.Add("k-3", []byte(`{"stationId":"NEW","fromLocation":"NOGEO"}`))
	f.Add("", []byte(`{"stationId":"STN-07"}`))
	f.Add("k-4", []byte(`{"stationId":"STN-07","fromLocation":null}`))
	f.Fuzz(func(t *testing.T, key string, body []byte) {
		router := fuzzRouter(t)
		rec := fuzzServe(t, router, http.MethodPost, "/recommendations", body, "Idempotency-Key", key, "Content-Type", "application/json")
		requireNoServerError(t, rec, "POST /recommendations")
	})
}
