package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func jwtWithExp(t *testing.T, exp any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`))
	payloadBytes, err := json.Marshal(map[string]any{"sub": "ada", "exp": exp})
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	return header + "." + payload + ".sig"
}

func okResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestARequestsOwnTimeoutReplacesTheDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client := &Client{Origin: server.URL, HTTP: server.Client(), Token: func(context.Context) (string, error) { return "token", nil }}

	started := time.Now()
	_, err := client.Send(context.Background(), Request{Method: http.MethodPost, Path: Path("users", "u-ada", "restore-serving"), Timeout: 20 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the request to time out, got %v", err)
	}
	if waited := time.Since(started); waited > requestTimeout/2 {
		t.Fatalf("waited %s, as long as the default allows", waited)
	}
}

func TestBearerReusesValidUnexpiredJWT(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token1 := jwtWithExp(t, now.Add(10*time.Minute).Unix())
	tokenCalls := 0
	var seen []string

	client := &Client{
		Origin: "https://admin.example",
		Now:    func() time.Time { return now },
		Token: func(context.Context) (string, error) {
			tokenCalls++
			return token1, nil
		},
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Header.Get("Authorization"))
			return okResponse(`{}`), nil
		}),
	}

	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(8*time.Minute + 59*time.Second)
	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 1 {
		t.Fatalf("expected 1 token fetch while outside skew window, got %d", tokenCalls)
	}
	if len(seen) != 2 || seen[0] != "Bearer "+token1 || seen[1] != "Bearer "+token1 {
		t.Fatalf("unexpected authorizations %v", seen)
	}
}

func TestBearerRefreshesJWTWithinExpirySkew(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token1 := jwtWithExp(t, now.Add(10*time.Minute).Unix())
	token2 := jwtWithExp(t, now.Add(20*time.Minute).Unix())
	tokens := []string{token1, token2}
	tokenCalls := 0
	var seen []string

	client := &Client{
		Origin: "https://admin.example",
		Now:    func() time.Time { return now },
		Token: func(context.Context) (string, error) {
			tok := tokens[tokenCalls]
			tokenCalls++
			return tok, nil
		},
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Header.Get("Authorization"))
			return okResponse(`{}`), nil
		}),
	}

	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(9 * time.Minute)
	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 2 {
		t.Fatalf("expected token refresh at 60s skew boundary, got %d calls", tokenCalls)
	}
	if len(seen) != 2 || seen[0] != "Bearer "+token1 || seen[1] != "Bearer "+token2 {
		t.Fatalf("unexpected authorizations %v", seen)
	}
}

func TestBearerRefreshesExpiredJWTAcrossStreamCalls(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token1 := jwtWithExp(t, float64(now.Add(10*time.Minute).Unix())+0.5)
	token2 := jwtWithExp(t, now.Add(30*time.Minute).Unix())
	tokens := []string{token1, token2}
	tokenCalls := 0
	var seen []string

	client := &Client{
		Origin: "https://admin.example",
		Now:    func() time.Time { return now },
		Token: func(context.Context) (string, error) {
			tok := tokens[tokenCalls]
			tokenCalls++
			return tok, nil
		},
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Header.Get("Authorization"))
			return okResponse("line-1\n"), nil
		}),
	}

	if err := client.Stream(context.Background(), Request{Method: http.MethodGet, Path: Path("logs")}, func([]byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	if err := client.Stream(context.Background(), Request{Method: http.MethodGet, Path: Path("logs")}, func([]byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 2 {
		t.Fatalf("expected 2 token fetches across expired stream calls, got %d", tokenCalls)
	}
	if len(seen) != 2 || seen[0] != "Bearer "+token1 || seen[1] != "Bearer "+token2 {
		t.Fatalf("unexpected authorizations %v", seen)
	}
}

func TestBearerEvictsCachedTokenOnUnauthorized(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token1 := jwtWithExp(t, now.Add(10*time.Minute).Unix())
	token2 := jwtWithExp(t, now.Add(20*time.Minute).Unix())
	tokens := []string{token1, token2}
	tokenCalls := 0
	httpCalls := 0
	var seen []string

	client := &Client{
		Origin: "https://admin.example",
		Now:    func() time.Time { return now },
		Token: func(context.Context) (string, error) {
			tok := tokens[tokenCalls]
			tokenCalls++
			return tok, nil
		},
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			httpCalls++
			seen = append(seen, r.Header.Get("Authorization"))
			if httpCalls == 1 {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"error":"expired"}`)),
				}, nil
			}
			return okResponse(`{}`), nil
		}),
	}

	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err == nil {
		t.Fatal("expected 401 error")
	}
	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatalf("expected second request with refreshed token to succeed, got %v", err)
	}
	if tokenCalls != 2 {
		t.Fatalf("expected 2 token fetches after 401 eviction, got %d", tokenCalls)
	}
	if len(seen) != 2 || seen[0] != "Bearer "+token1 || seen[1] != "Bearer "+token2 {
		t.Fatalf("unexpected authorizations %v", seen)
	}
}

func TestBearerRefreshFailureDoesNotSendExpiredToken(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token1 := jwtWithExp(t, now.Add(10*time.Minute).Unix())
	tokenCalls := 0
	httpCalls := 0

	client := &Client{
		Origin: "https://admin.example",
		Now:    func() time.Time { return now },
		Token: func(context.Context) (string, error) {
			tokenCalls++
			if tokenCalls == 1 {
				return token1, nil
			}
			return "", errors.New("refresh revoked")
		},
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			httpCalls++
			return okResponse(`{}`), nil
		}),
	}

	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(9*time.Minute + 30*time.Second)
	_, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")})
	if err == nil || !strings.Contains(err.Error(), "refresh revoked") {
		t.Fatalf("expected refresh error, got %v", err)
	}
	if httpCalls != 1 {
		t.Fatalf("expected no HTTP request with expired token, saw %d", httpCalls)
	}
}

func TestErrorCodeReasonAndDryRunCapabilities(t *testing.T) {
	var captured *http.Request
	client := &Client{
		Origin: "https://admin.example",
		Token:  func(context.Context) (string, error) { return "tok", nil },
		HTTP: doerFunc(func(r *http.Request) (*http.Response, error) {
			captured = r
			if r.URL.Path == "/api/admin/gateways" {
				h := http.Header{}
				h.Add(capabilitiesHeader, DryRun)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(`{"gateways":[]}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusConflict,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader(`{"code":"precondition-failed","reasonCode":"source-not-stranded","error":"not stranded"}`)),
			}, nil
		}),
	}

	if _, err := client.Send(context.Background(), Request{Method: http.MethodGet, Path: Path("gateways")}); err != nil {
		t.Fatal(err)
	}
	if !client.Supports(DryRun) {
		t.Fatal("expected dry-run capability to be observed")
	}

	dry := Request{
		Method:         http.MethodPost,
		Path:           Path("users", "u-ada", "restore-serving"),
		IdempotencyKey: "key-1",
	}.AsDryRun()
	if dry.IdempotencyKey != "" || dry.Query.Get(dryRunParameter) != "true" {
		t.Fatalf("unexpected dry-run request: %+v", dry)
	}

	_, err := client.Send(context.Background(), dry)
	_, hasIdempotencyHeader := map[string][]string(captured.Header)[http.CanonicalHeaderKey("Idempotency-Key")]
	if captured == nil || captured.URL.Query().Get(dryRunParameter) != "true" || hasIdempotencyHeader {
		t.Fatalf("expected wire request to retain dryRun=true and omit Idempotency-Key header, got %+v", captured)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected *HTTPError, got %T (%v)", err, err)
	}
	if httpErr.Status != http.StatusConflict || httpErr.Code != "precondition-failed" || httpErr.Reason != "source-not-stranded" {
		t.Fatalf("unexpected HTTPError: %+v", httpErr)
	}
}
