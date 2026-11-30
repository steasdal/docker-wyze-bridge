package wyzeapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func TestEnsureAuth_CoalescesConcurrentRefreshes(t *testing.T) {
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/user/refresh_token" {
			refreshCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": "1",
				"data": map[string]interface{}{
					"access_token":  "refreshed_tok",
					"refresh_token": "refreshed_ref",
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(Credentials{Email: "a@b.com", Password: "p", APIID: "i", APIKey: "k"}, "v", zerolog.Nop())
	c.WyzeURL = srv.URL + "/app"
	c.SetAuth(&AuthState{
		AccessToken:  "old_tok",
		RefreshToken: "old_ref",
		PhoneID:      "ph-1",
		ExpiresAt:    time.Now().Add(-1 * time.Minute),
	})

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.Auth()
			errs <- c.EnsureAuth()
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("EnsureAuth failed: %v", err)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Errorf("refresh_token called %d times across %d concurrent callers, want 1", got, workers)
	}
	if got := c.Auth().AccessToken; got != "refreshed_tok" {
		t.Errorf("AccessToken = %q, want refreshed_tok", got)
	}
}

func TestEnsureAuth_FailedRefreshAndLoginPreservesNonNilAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": "1000", "msg": "cloud error"})
	}))
	defer srv.Close()

	c := NewClient(Credentials{Email: "a@b.com", Password: "p", APIID: "i", APIKey: "k"}, "v", zerolog.Nop())
	c.AuthURL = srv.URL
	c.WyzeURL = srv.URL + "/app"
	c.SetAuth(&AuthState{
		AccessToken:  "stale_tok",
		RefreshToken: "stale_ref",
		PhoneID:      "ph-1",
		ExpiresAt:    time.Now().Add(-1 * time.Minute),
	})

	// Concurrent readers must never observe a nil auth or panic while
	// EnsureAuth fails both refresh and re-login.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if a := c.Auth(); a == nil {
					t.Error("concurrent reader observed nil Auth()")
					return
				}
				_ = c.authenticatedPayload("default")
			}
		}
	}()

	err := c.EnsureAuth()
	close(stop)
	wg.Wait()

	if err == nil {
		t.Fatal("expected EnsureAuth to fail when cloud returns 500")
	}
	if c.Auth() == nil {
		t.Fatal("Auth() became nil after failed refresh+login")
	}
	if !c.NeedsRefresh() {
		t.Error("NeedsRefresh() should remain true after failed refresh+login")
	}
}

func TestDoAuthenticated_RetriesOn2001AndCoalesces(t *testing.T) {
	var refreshCalls, loginCalls, streamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/user/refresh_token":
			refreshCalls.Add(1)
			time.Sleep(25 * time.Millisecond)
			// Simulate revoked refresh token so EnsureAuth falls back to Login.
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": "2001", "msg": "expired"})
		case "/api/user/login":
			loginCalls.Add(1)
			time.Sleep(25 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": "1",
				"data": map[string]interface{}{
					"access_token":  "fresh_tok",
					"refresh_token": "fresh_ref",
					"user_id":       "uid-1",
				},
			})
		case "/new/v4/camera/get_streams":
			streamCalls.Add(1)
			if r.Header.Get("access_token") != "fresh_tok" || r.Header.Get("authorization") != "fresh_tok" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": "2001", "msg": "token expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": "1",
				"data": []interface{}{
					map[string]interface{}{
						"params": map[string]interface{}{
							"signaling_url": "wss://wyze-mars-webcsrv.wyzecam.com?token=ok",
							"ice_servers":   []interface{}{},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Credentials{Email: "a@b.com", Password: "p", APIID: "i", APIKey: "k"}, "v", zerolog.Nop())
	c.AuthURL = srv.URL
	c.WyzeURL = srv.URL + "/app"
	c.NewWyzeURL = srv.URL + "/new"
	// Token looks locally valid (+10h) so EnsureAuth won't refresh proactively;
	// Wyze rejects it with code 2001 and forces reactive reauth + retry.
	c.SetAuth(&AuthState{
		AccessToken:  "revoked_tok",
		RefreshToken: "revoked_ref",
		PhoneID:      "ph-1",
		ExpiresAt:    time.Now().Add(10 * time.Hour),
	})

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg, err := c.GetCameraKVSConfig("AABBCCDDEEFF", "HL_CAM4")
			if err != nil {
				errs <- err
				return
			}
			if cfg.SignalingURL != "wss://wyze-mars-webcsrv.wyzecam.com?token=ok" {
				t.Errorf("SignalingURL = %q", cfg.SignalingURL)
			}
			errs <- nil
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("GetCameraKVSConfig failed: %v", err)
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Errorf("refresh_token calls = %d, want 1", got)
	}
	if got := loginCalls.Load(); got != 1 {
		t.Errorf("login calls = %d, want 1", got)
	}
	if got := c.Auth().AccessToken; got != "fresh_tok" {
		t.Errorf("AccessToken = %q, want fresh_tok", got)
	}
	if got := streamCalls.Load(); got < workers {
		t.Errorf("expected at least %d get_streams calls, got %d", workers, got)
	}
}

func TestDoAuthenticated_Retries2001AtMostOnce(t *testing.T) {
	var apiCalls, refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/user/refresh_token":
			refreshCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": "1",
				"data": map[string]interface{}{
					"access_token":  "still_rejected_tok",
					"refresh_token": "ref2",
				},
			})
		case "/app/v2/home_page/get_object_list":
			apiCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": "2001", "msg": "still expired"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Credentials{Email: "a@b.com", Password: "p", APIID: "i", APIKey: "k"}, "v", zerolog.Nop())
	c.WyzeURL = srv.URL + "/app"
	c.SetAuth(&AuthState{
		AccessToken:  "old_tok",
		RefreshToken: "ref1",
		PhoneID:      "ph-1",
		ExpiresAt:    time.Now().Add(10 * time.Hour),
	})

	_, err := c.GetCameraList()
	if err == nil {
		t.Fatal("expected error when 2001 persists after refresh")
	}
	if !isAccessTokenExpired(err) {
		t.Errorf("expected wrapped 2001 error, got %v", err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Errorf("refresh_token calls = %d, want 1", got)
	}
	if got := apiCalls.Load(); got != 2 {
		t.Errorf("get_object_list calls = %d, want 2 (initial + 1 retry)", got)
	}
}
