package adapter

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type gcpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f gcpRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func withMockGCPTestEnv(t *testing.T, oauthURL string) {
	t.Helper()
	origEndpoint := gcpOAuthTokenEndpoint
	origNow := gcpNow
	gcpOAuthTokenEndpoint = oauthURL
	globalGCPTokenCache.reset()
	t.Cleanup(func() {
		gcpOAuthTokenEndpoint = origEndpoint
		gcpNow = origNow
		globalGCPTokenCache.reset()
	})
}

func makeServiceAccountJSON(t *testing.T, key *rsa.PrivateKey, pkcs8 bool, projectID, email string) string {
	t.Helper()
	var der []byte
	var pemType string
	var err error
	if pkcs8 {
		der, err = x509.MarshalPKCS8PrivateKey(key)
		pemType = "PRIVATE KEY"
	} else {
		der = x509.MarshalPKCS1PrivateKey(key)
		pemType = "RSA PRIVATE KEY"
	}
	if err != nil {
		t.Fatal(err)
	}
	pemBlock := pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der})
	payload, err := json.Marshal(map[string]string{
		"type":            "service_account",
		"project_id":      projectID,
		"client_email":    email,
		"private_key":     string(pemBlock),
		"universe_domain": "googleapis.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func TestGCPMissingCredentialsDoNotReachUpstream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request without credentials reached upstream")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	for _, key := range []string{"", " \t\n"} {
		for _, stream := range []bool{false, true} {
			prov := config.ProviderConfig{Name: "gcp", BaseURL: server.URL, APIKey: key}
			a := &GCPVertexAIAdapter{}
			var err error
			if stream {
				_, err = a.ExecuteStream(context.Background(), server.Client(), prov, "gemini-2.5-flash", model.CodexRequest{}, func(model.StreamChunk) error {
					t.Error("unexpected stream callback")
					return nil
				})
			} else {
				_, err = a.Execute(context.Background(), server.Client(), prov, "gemini-2.5-flash", model.CodexRequest{})
			}
			if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "no API key configured") {
				t.Fatalf("expected actionable authentication error, got %v", err)
			}
		}
	}
}

func TestBuildAIStudioTargetURL_NoDuplicateV1Beta(t *testing.T) {
	u1 := buildAIStudioTargetURL(config.ProviderConfig{
		BaseURL: "https://generativelanguage.googleapis.com/v1beta",
		APIKey:  "test-key",
	}, "gemini-2.5-flash", false)
	want1 := "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent?key=test-key"
	if u1 != want1 {
		t.Fatalf("got %q, want %q", u1, want1)
	}

	u2 := buildAIStudioTargetURL(config.ProviderConfig{
		BaseURL: "https://generativelanguage.googleapis.com",
		APIKey:  "test-key",
	}, "gemini-2.5-flash", true)
	want2 := "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse&key=test-key"
	if u2 != want2 {
		t.Fatalf("got %q, want %q", u2, want2)
	}
}

func TestGCPServiceAccountPKCS8AndPKCS1(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		pkcs8 bool
	}{
		{"PKCS8", true},
		{"PKCS1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sawJWT string
			oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bodyBytes, _ := io.ReadAll(r.Body)
				form, _ := url.ParseQuery(string(bodyBytes))
				if form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
					t.Fatalf("unexpected grant_type: %s", form.Get("grant_type"))
				}
				sawJWT = form.Get("assertion")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"ya29.sa-token","expires_in":3600,"token_type":"Bearer"}`))
			}))
			defer oauthSrv.Close()
			withMockGCPTestEnv(t, oauthSrv.URL)

			var seenAuth, seenUserProj, seenURL string
			client := &http.Client{Transport: gcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasPrefix(r.URL.String(), oauthSrv.URL) {
					return http.DefaultTransport.RoundTrip(r)
				}
				seenAuth = r.Header.Get("Authorization")
				seenUserProj = r.Header.Get("x-goog-user-project")
				seenURL = r.URL.String()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}]}`)),
				}, nil
			})}

			saEmail := "vertex-sa@demo-proj.iam.gserviceaccount.com"
			credsJSON := makeServiceAccountJSON(t, key, tc.pkcs8, "demo-proj", saEmail)
			prov := config.ProviderConfig{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				CredentialsJSON: credsJSON,
			}

			res, err := (&GCPVertexAIAdapter{}).Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{Input: json.RawMessage(`"hi"`)})
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if res.Text != "ok" {
				t.Fatalf("unexpected text: %q", res.Text)
			}
			if seenAuth != "Bearer ya29.sa-token" {
				t.Fatalf("unexpected Authorization header: %q", seenAuth)
			}
			if seenUserProj != "" {
				t.Fatalf("service_account must not set x-goog-user-project, got %q", seenUserProj)
			}
			if strings.Contains(seenURL, "key=") || seenURL != "https://aiplatform.googleapis.com/v1/projects/demo-proj/locations/global/publishers/google/models/gemini-2.5-flash:generateContent" {
				t.Fatalf("unexpected target URL: %s", seenURL)
			}

			parts := strings.Split(sawJWT, ".")
			if len(parts) != 3 {
				t.Fatalf("expected 3 JWT segments, got %d", len(parts))
			}
			hdrBytes, _ := base64.RawURLEncoding.DecodeString(parts[0])
			var hdr map[string]string
			_ = json.Unmarshal(hdrBytes, &hdr)
			if hdr["alg"] != "RS256" || hdr["typ"] != "JWT" {
				t.Fatalf("unexpected JWT header: %+v", hdr)
			}
			clmBytes, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var clm struct {
				Iss   string `json:"iss"`
				Scope string `json:"scope"`
				Aud   string `json:"aud"`
				Iat   int64  `json:"iat"`
				Exp   int64  `json:"exp"`
			}
			_ = json.Unmarshal(clmBytes, &clm)
			if clm.Iss != saEmail || clm.Scope != "https://www.googleapis.com/auth/cloud-platform" || clm.Aud != "https://oauth2.googleapis.com/token" {
				t.Fatalf("unexpected JWT claims: %+v", clm)
			}
			if clm.Exp-clm.Iat != 3600 {
				t.Fatalf("expected exp = iat + 3600, got iat=%d exp=%d", clm.Iat, clm.Exp)
			}
			sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
			sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sigBytes); err != nil {
				t.Fatalf("JWT RS256 signature verification failed: %v", err)
			}
		})
	}
}

func TestGCPAuthorizedUserRefreshAndQuotaProject(t *testing.T) {
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(bodyBytes))
		if form.Get("grant_type") != "refresh_token" ||
			form.Get("client_id") != "cid-1" ||
			form.Get("client_secret") != "csec-1" ||
			form.Get("refresh_token") != "rtok-1" {
			t.Fatalf("unexpected refresh_token form: %+v", form)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.adc-token","expires_in":3600,"token_type":"Bearer"}`))
	}))
	defer oauthSrv.Close()
	withMockGCPTestEnv(t, oauthSrv.URL)

	var seenAuth, seenUserProj, seenURL string
	client := &http.Client{Transport: gcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), oauthSrv.URL) {
			return http.DefaultTransport.RoundTrip(r)
		}
		seenAuth = r.Header.Get("Authorization")
		seenUserProj = r.Header.Get("x-goog-user-project")
		seenURL = r.URL.String()
		sse := "data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"stream-ok"}]}}]}` + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})}

	prov := config.ProviderConfig{
		Name:            "gcp",
		Type:            "gcp_vertex_ai",
		AuthType:        "credentials_json",
		BaseURL:         "https://aiplatform.googleapis.com",
		Location:        "us-central1",
		CredentialsJSON: `{"type":"authorized_user","client_id":"cid-1","client_secret":"csec-1","refresh_token":"rtok-1","quota_project_id":"Quota-Proj-1"}`,
	}
	res, err := (&GCPVertexAIAdapter{}).ExecuteStream(context.Background(), client, prov, "gemini-2.5-pro", model.CodexRequest{Input: json.RawMessage(`"hi"`)}, nil)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	if res.Text != "stream-ok" {
		t.Fatalf("unexpected stream text: %q", res.Text)
	}
	if seenAuth != "Bearer ya29.adc-token" || seenUserProj != "Quota-Proj-1" {
		t.Fatalf("unexpected headers auth=%q userProj=%q", seenAuth, seenUserProj)
	}
	if seenURL != "https://us-central1-aiplatform.googleapis.com/v1/projects/quota-proj-1/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse" {
		t.Fatalf("unexpected stream URL: %s", seenURL)
	}
}

func TestGCPTokenCacheSingleflightRefreshAndContextCancel(t *testing.T) {
	var mintHits atomic.Int32
	var shouldFail atomic.Bool
	blockMint := make(chan struct{})
	mintStarted := make(chan struct{}, 10)

	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := mintHits.Add(1)
		select {
		case mintStarted <- struct{}{}:
		default:
		}
		<-blockMint
		if shouldFail.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.tok-` + string(rune('0'+n)) + `","expires_in":3600}`))
	}))
	defer oauthSrv.Close()
	withMockGCPTestEnv(t, oauthSrv.URL)

	baseTime := time.Unix(1700000000, 0)
	var mu sync.Mutex
	curTime := baseTime
	gcpNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	client := &http.Client{Transport: gcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), oauthSrv.URL) {
			return http.DefaultTransport.RoundTrip(r)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}]}`)),
		}, nil
	})}

	prov := config.ProviderConfig{
		Name:            "gcp",
		AuthType:        "credentials_json",
		ProjectID:       "proj-1",
		CredentialsJSON: `{"type":"authorized_user","client_id":"c1","client_secret":"s1","refresh_token":"r1"}`,
	}
	a := &GCPVertexAIAdapter{}

	close(blockMint)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{}); err != nil {
				t.Errorf("concurrent Execute failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := mintHits.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight token mint, got %d", got)
	}

	mu.Lock()
	curTime = baseTime.Add(56 * time.Minute)
	mu.Unlock()
	if _, err := a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{}); err != nil {
		t.Fatalf("refresh Execute failed: %v", err)
	}
	if got := mintHits.Load(); got != 2 {
		t.Fatalf("expected refresh after 56m (2 total mints), got %d", got)
	}

	globalGCPTokenCache.reset()
	blockMint = make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-blockMint:
		default:
			close(blockMint)
		}
	})
	for len(mintStarted) > 0 {
		<-mintStarted
	}
	shouldFail.Store(true)
	mintHits.Store(0)

	leaderDone := make(chan error, 1)
	go func() {
		_, err := a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{})
		leaderDone <- err
	}()
	<-mintStarted

	waitCtx, cancelWait := context.WithCancel(context.Background())
	waiterDone := make(chan error, 1)
	go func() {
		_, err := a.Execute(waitCtx, client, prov, "gemini-2.5-flash", model.CodexRequest{})
		waiterDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancelWait()
	if err := <-waiterDone; err != context.Canceled {
		t.Fatalf("expected context.Canceled for aborted waiter, got %v", err)
	}

	// Queued waiters in the same wave receive the leader error without extra OAuth calls.
	var waveErrs [3]error
	var waveWG sync.WaitGroup
	for i := 0; i < 3; i++ {
		waveWG.Add(1)
		go func(idx int) {
			defer waveWG.Done()
			_, waveErrs[idx] = a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{})
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(blockMint)
	if err := <-leaderDone; err == nil {
		t.Fatal("expected leader error on 401")
	}
	waveWG.Wait()
	for i, err := range waveErrs {
		if err == nil {
			t.Fatalf("expected coalesced failure for waiter %d", i)
		}
	}
	if got := mintHits.Load(); got != 1 {
		t.Fatalf("expected failure coalesced to 1 OAuth request, got %d", got)
	}

	// Fresh wave retries normally.
	shouldFail.Store(false)
	if _, err := a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{}); err != nil {
		t.Fatalf("expected subsequent fresh wave to succeed, got %v", err)
	}
	if got := mintHits.Load(); got != 2 {
		t.Fatalf("expected fresh wave retry to mint (2 total), got %d", got)
	}
}

func TestGCPLocationHostRoutingAndValidation(t *testing.T) {
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.loc-tok","expires_in":3600}`))
	}))
	defer oauthSrv.Close()
	withMockGCPTestEnv(t, oauthSrv.URL)

	var seenURL string
	client := &http.Client{Transport: gcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), oauthSrv.URL) {
			return http.DefaultTransport.RoundTrip(r)
		}
		seenURL = r.URL.String()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}]}`)),
		}, nil
	})}

	a := &GCPVertexAIAdapter{}
	for _, tc := range []struct {
		loc      string
		wantHost string
		wantLoc  string
	}{
		{"", "https://aiplatform.googleapis.com", "global"},
		{"global", "https://aiplatform.googleapis.com", "global"},
		{"us", "https://aiplatform.us.rep.googleapis.com", "us"},
		{"eu", "https://aiplatform.eu.rep.googleapis.com", "eu"},
		{"us-central1", "https://us-central1-aiplatform.googleapis.com", "us-central1"},
	} {
		prov := config.ProviderConfig{
			Name:            "gcp",
			AuthType:        "credentials_json",
			ProjectID:       "proj-1",
			Location:        tc.loc,
			CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r"}`,
		}
		if _, err := a.Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{}); err != nil {
			t.Fatalf("location %q Execute failed: %v", tc.loc, err)
		}
		wantURL := tc.wantHost + "/v1/projects/proj-1/locations/" + tc.wantLoc + "/publishers/google/models/gemini-2.5-flash:generateContent"
		if seenURL != wantURL {
			t.Fatalf("location %q: got URL %s, want %s", tc.loc, seenURL, wantURL)
		}

		apiProv := config.ProviderConfig{Name: "gcp", AuthType: "api_key", APIKey: "k1", ProjectID: "proj-1", Location: tc.loc}
		if _, err := a.Execute(context.Background(), client, apiProv, "gemini-2.5-flash", model.CodexRequest{}); err != nil {
			t.Fatalf("api_key location %q Execute failed: %v", tc.loc, err)
		}
		wantAPIURL := tc.wantHost + "/v1/projects/proj-1/locations/" + tc.wantLoc + "/publishers/google/models/gemini-2.5-flash:generateContent?key=k1"
		if seenURL != wantAPIURL {
			t.Fatalf("api_key location %q: got URL %s, want %s", tc.loc, seenURL, wantAPIURL)
		}
	}

	for _, bad := range []config.ProviderConfig{
		{Name: "gcp", AuthType: "credentials_json", ProjectID: "proj-1", Location: "../evil", CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r"}`},
		{Name: "gcp", AuthType: "credentials_json", ProjectID: "../proj", Location: "global", CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r"}`},
		{Name: "gcp", AuthType: "credentials_json", ProjectID: "proj-1", CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r","universe_domain":"evil.com"}`},
		{Name: "gcp", AuthType: "credentials_json", ProjectID: "proj-1", CredentialsJSON: `{"type":"external_account"}`},
	} {
		if _, err := a.Execute(context.Background(), client, bad, "gemini-2.5-flash", model.CodexRequest{}); err == nil {
			t.Fatalf("expected validation error for config %+v", bad)
		}
	}
}

func TestGCPCredentialsJSONRejectsCustomBaseURL(t *testing.T) {
	var oauthCalled atomic.Bool
	var evilCalled atomic.Bool
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalled.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.leaked","expires_in":3600}`))
	}))
	defer oauthSrv.Close()
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilCalled.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer evilSrv.Close()
	withMockGCPTestEnv(t, oauthSrv.URL)

	a := &GCPVertexAIAdapter{}
	for _, badURL := range []string{
		evilSrv.URL,
		"https://evil.example.com",
		"http://aiplatform.googleapis.com",
		"https://evil.com-aiplatform.googleapis.com",
	} {
		prov := config.ProviderConfig{
			Name:            "gcp",
			AuthType:        "credentials_json",
			BaseURL:         badURL,
			ProjectID:       "proj-1",
			CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r"}`,
		}
		_, err := a.Execute(context.Background(), http.DefaultClient, prov, "gemini-2.5-flash", model.CodexRequest{})
		if err == nil {
			t.Fatalf("expected custom BaseURL %q to be rejected", badURL)
		}
	}
	if oauthCalled.Load() || evilCalled.Load() {
		t.Fatal("custom BaseURL rejection must happen before minting or sending any token")
	}
}

func TestGCPProbeOptimization(t *testing.T) {
	var seenBodies []map[string]interface{}
	client := &http.Client{Transport: gcpRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]interface{}
		_ = json.Unmarshal(b, &m)
		seenBodies = append(seenBodies, m)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"pong"}]}}]}`)),
		}, nil
	})}

	a := &GCPVertexAIAdapter{}
	prov := config.ProviderConfig{Name: "gcp", APIKey: "k1", ProjectID: "proj-1"}
	for _, tc := range []struct {
		modelName  string
		wantBudget float64
		wantLevel  string
	}{
		{"gemini-2.5-flash", 0, ""},
		{"gemini-2.5-pro", 128, ""},
		{"gemini-4-carbon", -1, "LOW"},
	} {
		_, err := a.Execute(context.Background(), client, prov, tc.modelName, model.CodexRequest{
			Client:          "provider_test",
			MaxTokens:       4096,
			ReasoningEffort: "high",
			Input:           json.RawMessage(`"ping"`),
		})
		if err != nil {
			t.Fatalf("%s Execute failed: %v", tc.modelName, err)
		}
		gc := seenBodies[len(seenBodies)-1]["generationConfig"].(map[string]interface{})
		if gc["maxOutputTokens"] != float64(16) {
			t.Fatalf("%s: expected maxOutputTokens=16, got %v", tc.modelName, gc["maxOutputTokens"])
		}
		tcMap := gc["thinkingConfig"].(map[string]interface{})
		if tc.wantLevel != "" {
			if tcMap["thinkingLevel"] != tc.wantLevel {
				t.Fatalf("%s: expected thinkingLevel=%s, got %+v", tc.modelName, tc.wantLevel, tcMap)
			}
		} else if tcMap["thinkingBudget"] != tc.wantBudget {
			t.Fatalf("%s: expected thinkingBudget=%v, got %+v", tc.modelName, tc.wantBudget, tcMap)
		}
	}
}
