package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"unicode/utf8"
)

// FuzzParseIfMatch: any header value is classified without a panic. A version always parses back
// from its own ETag, and a header that parses to a version is that version in digits (quoted or
// not); everything else is the stale marker.
func FuzzParseIfMatch(f *testing.F) {
	for _, s := range []string{``, `"1"`, `7`, `"12`, `W/"1"`, `*`, `99999999999999999999`, `-1`, `"`, `""`} {
		f.Add(s, int64(3))
	}
	f.Fuzz(func(t *testing.T, raw string, version int64) {
		req := httptest.NewRequest(http.MethodPut, "/", http.NoBody)
		req.Header.Set("If-Match", raw)
		got, present := parseIfMatch(req)
		if want := req.Header.Get("If-Match") != ""; present != want {
			t.Fatalf("If-Match %q: present = %v, want %v", raw, present, want)
		}
		if present && got != staleIfMatch {
			if want, err := strconv.ParseInt(trimQuotes(raw), 10, 64); err != nil || want != got || !allDigits(trimQuotes(raw)) {
				t.Fatalf("If-Match %q parsed to %d", raw, got)
			}
		}
		if version >= 0 {
			again := httptest.NewRequest(http.MethodPut, "/", http.NoBody)
			again.Header.Set("If-Match", etag(version))
			if v, ok := parseIfMatch(again); !ok || v != version {
				t.Fatalf("etag(%d) = %s parsed back to %d %v", version, etag(version), v, ok)
			}
		}
	})
}

func trimQuotes(s string) string {
	if s != "" && s[0] == '"' {
		s = s[1:]
	}
	if s != "" && s[len(s)-1] == '"' {
		s = s[:len(s)-1]
	}
	return s
}

// FuzzValidLocationRef: a location reference is valid exactly when it is at most 128 characters
// and holds a non-space character; it never panics on invalid UTF-8.
func FuzzValidLocationRef(f *testing.F) {
	for _, s := range []string{``, ` `, `A-01`, "\u00a0", "\u2028", "\ufeff", "\u0085", string(make([]byte, 129)), "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := validLocationRef(s)
		if utf8.RuneCountInString(s) > maxFromLocation && got {
			t.Fatalf("validLocationRef accepted %d characters", utf8.RuneCountInString(s))
		}
		if s == "" && got {
			t.Fatal("validLocationRef accepted the empty reference")
		}
		if got && isBlank(s) {
			t.Fatalf("validLocationRef accepted the blank %q", s)
		}
	})
}

// FuzzIntParam: a query parameter is absent (0), or a positive integer exactly once; nothing
// else is accepted and nothing panics.
func FuzzIntParam(f *testing.F) {
	for _, s := range []string{``, `1`, `0`, `-1`, `+5`, `05`, `abc`, `9223372036854775808`, `1 `} {
		f.Add(s, s, true)
		f.Add(s, "", false)
	}
	f.Fuzz(func(t *testing.T, first, second string, twice bool) {
		vals := url.Values{"limit": {first}}
		if twice {
			vals["limit"] = append(vals["limit"], second)
		}
		req := httptest.NewRequest(http.MethodGet, "/hints?"+vals.Encode(), http.NoBody)
		n, err := intParam(req, "limit", errInvalidParam)
		if err == nil && (twice || n < 1) {
			t.Fatalf("intParam(%q twice=%v) = %d, nil", vals["limit"], twice, n)
		}
		if err != nil && n != 0 {
			t.Fatalf("intParam returned %d with an error", n)
		}
	})
}
