package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type pendingPKCE struct {
	CodeVerifier string
	RedirectURI  string
	Epoch        uint64
	CreatedAt    time.Time
}

type Manager struct {
	mu             sync.Mutex
	baseURL        string
	httpClient     *http.Client
	db             *sql.DB
	session        Session
	authEpoch      uint64
	catalogVersion string
	pendingAuth    map[string]pendingPKCE
}

func NewManager(db *sql.DB, httpClient *http.Client) *Manager {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FREELLM_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	m := &Manager{
		baseURL:     baseURL,
		httpClient:  httpClient,
		db:          db,
		pendingAuth: make(map[string]pendingPKCE),
	}
	if db != nil {
		m.session = loadSessionFromDB(db)
		m.catalogVersion = loadCatalogVersion(db)
		if m.catalogVersion == "" {
			m.catalogVersion = m.session.CatalogVersion
		}
	}
	return m
}

func (m *Manager) SetBaseURL(baseURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed != "" {
		m.baseURL = trimmed
	}
}

func (m *Manager) AttachDB(db *sql.DB) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.db = db
	if db != nil {
		m.session = loadSessionFromDB(db)
		m.catalogVersion = loadCatalogVersion(db)
		if m.catalogVersion == "" {
			m.catalogVersion = m.session.CatalogVersion
		}
	}
}

func (m *Manager) Status() Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.session
	cp.Token = ""
	cp.CatalogVersion = m.catalogVersion
	return cp
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomPKCEVerifier() (string, string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func (m *Manager) StartLogin(callbackPort string) (string, error) {
	if strings.TrimSpace(callbackPort) == "" {
		callbackPort = "8399"
	}
	state, err := randomHex(16)
	if err != nil {
		return "", err
	}
	verifier, challenge, err := randomPKCEVerifier()
	if err != nil {
		return "", err
	}

	redirectURI := fmt.Sprintf("http://127.0.0.1:%s/api/cloud/callback", callbackPort)

	m.mu.Lock()
	now := time.Now()
	for k, v := range m.pendingAuth {
		if now.Sub(v.CreatedAt) > 10*time.Minute {
			delete(m.pendingAuth, k)
		}
	}
	m.pendingAuth[state] = pendingPKCE{
		CodeVerifier: verifier,
		RedirectURI:  redirectURI,
		Epoch:        m.authEpoch,
		CreatedAt:    now,
	}
	baseURL := m.baseURL
	m.mu.Unlock()

	q := url.Values{}
	q.Set("client_id", "lapwing")
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	return baseURL + "/oauth/authorize?" + q.Encode(), nil
}

// DiscardPendingAuth clears a pending PKCE login state (e.g. when user clicks Cancel on OAuth page).
func (m *Manager) DiscardPendingAuth(state string) {
	state = strings.TrimSpace(state)
	if state == "" {
		return
	}
	m.mu.Lock()
	delete(m.pendingAuth, state)
	m.mu.Unlock()
}

func (m *Manager) HandleCallback(ctx context.Context, code, state string) (Session, error) {
	code = strings.TrimSpace(code)
	state = strings.TrimSpace(state)
	if code == "" || state == "" {
		return Session{}, ErrInvalidState
	}

	m.mu.Lock()
	pkce, ok := m.pendingAuth[state]
	if ok {
		delete(m.pendingAuth, state)
	}
	expectedEpoch := pkce.Epoch
	curEpoch := m.authEpoch
	baseURL := m.baseURL
	m.mu.Unlock()

	if !ok || time.Since(pkce.CreatedAt) > 10*time.Minute || expectedEpoch != curEpoch {
		return Session{}, ErrInvalidState
	}

	reqBody, _ := json.Marshal(map[string]string{
		"code":          code,
		"code_verifier": pkce.CodeVerifier,
		"client_id":     "lapwing",
		"redirect_uri":  pkce.RedirectURI,
	})

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/api/v1/oauth/token", bytes.NewReader(reqBody))
	if err != nil {
		return Session{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := m.httpClient.Do(httpReq)
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return Session{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Session{}, fmt.Errorf("FreeLLM.net OAuth token exchange failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var tokenResp struct {
		Token         string        `json:"token"`
		AccessToken   string        `json:"access_token"`
		SyncToken     string        `json:"sync_token"`
		IsPro         bool          `json:"is_pro"`
		Plan          string        `json:"plan"`
		PlanExpiresAt string        `json:"plan_expires_at"`
		User          *CloudAccount `json:"user"`
		Account       *CloudAccount `json:"account"`
	}
	if err := json.Unmarshal(bodyBytes, &tokenResp); err != nil {
		return Session{}, fmt.Errorf("invalid OAuth token response: %w", err)
	}
	tok := strings.TrimSpace(tokenResp.Token)
	if tok == "" {
		tok = strings.TrimSpace(tokenResp.SyncToken)
	}
	if tok == "" {
		tok = strings.TrimSpace(tokenResp.AccessToken)
	}
	if tok == "" {
		return Session{}, fmt.Errorf("OAuth token response missing token")
	}

	acct := tokenResp.User
	if acct == nil {
		acct = tokenResp.Account
	}
	sess := Session{
		LoggedIn:      true,
		Token:         tok,
		IsPro:         tokenResp.IsPro,
		Plan:          tokenResp.Plan,
		PlanExpiresAt: tokenResp.PlanExpiresAt,
	}
	if acct != nil {
		sess.UserID = acct.ID
		if sess.UserID == "" {
			sess.UserID = acct.UserID
		}
		sess.Email = acct.Email
		sess.Name = acct.Name
		sess.AvatarURL = acct.AvatarURL
		if acct.IsPro || strings.EqualFold(acct.Plan, "pro") || strings.EqualFold(acct.Plan, "lifetime") {
			sess.IsPro = true
		}
		if sess.Plan == "" {
			sess.Plan = acct.Plan
		}
		if sess.PlanExpiresAt == "" {
			sess.PlanExpiresAt = acct.PlanExpiresAt
		}
	}
	if strings.EqualFold(sess.Plan, "pro") || strings.EqualFold(sess.Plan, "lifetime") {
		sess.IsPro = true
	}

	m.mu.Lock()
	if m.authEpoch != expectedEpoch {
		m.mu.Unlock()
		m.revokeToken(context.Background(), baseURL, tok)
		return Session{}, ErrSessionRevoked
	}
	m.authEpoch++
	m.session = sess
	if m.db != nil {
		_ = saveSessionToDB(m.db, sess)
	}
	m.mu.Unlock()

	safe := sess
	safe.Token = ""
	return safe, nil
}

// FetchSync fetches cloud providers from FreeLLM.net using the stored session token.
// Returns (nil, true, nil) when ETag returns 304 Not Modified.
func (m *Manager) FetchSync(ctx context.Context) (*SyncResponse, bool, error) {
	m.mu.Lock()
	sess := m.session
	reqEpoch := m.authEpoch
	baseURL := m.baseURL
	m.mu.Unlock()

	if !sess.LoggedIn || sess.Token == "" {
		return nil, false, ErrNotLoggedIn
	}

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/api/v1/gateway/sync", nil)
	if err != nil {
		return nil, false, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+sess.Token)
	if sess.ETag != "" {
		httpReq.Header.Set("If-None-Match", sess.ETag)
	}

	resp, err := m.httpClient.Do(httpReq)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		m.mu.Lock()
		if !m.session.LoggedIn || m.session.Token != sess.Token || m.authEpoch != reqEpoch {
			m.mu.Unlock()
			return nil, false, ErrSessionRevoked
		}
		m.session.LastSyncAt = time.Now().Unix()
		if m.db != nil {
			_ = saveSessionToDB(m.db, m.session)
		}
		m.mu.Unlock()
		return nil, true, nil
	}

	if resp.StatusCode == http.StatusUnauthorized {
		m.clearLocalSessionIfMatch(sess.Token, reqEpoch)
		return nil, false, ErrSessionRevoked
	}
	if resp.StatusCode == http.StatusPaymentRequired || resp.StatusCode == http.StatusForbidden {
		m.mu.Lock()
		if !m.session.LoggedIn || m.session.Token != sess.Token || m.authEpoch != reqEpoch {
			m.mu.Unlock()
			return nil, false, ErrSessionRevoked
		}
		m.session.IsPro = false
		m.session.Plan = "free"
		if m.db != nil {
			_ = saveSessionToDB(m.db, m.session)
		}
		m.mu.Unlock()
		return nil, false, ErrProRequired
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("FreeLLM.net sync failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var syncResp SyncResponse
	if err := json.Unmarshal(bodyBytes, &syncResp); err != nil {
		return nil, false, fmt.Errorf("invalid sync payload: %w", err)
	}

	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	now := time.Now().Unix()

	m.mu.Lock()
	if !m.session.LoggedIn || m.session.Token != sess.Token || m.authEpoch != reqEpoch {
		m.mu.Unlock()
		return nil, false, ErrSessionRevoked
	}
	if etag != "" {
		m.session.ETag = etag
	}
	m.session.LastSyncAt = now
	if acct := syncResp.Account; acct != nil {
		m.session.IsPro = acct.IsPro || strings.EqualFold(acct.Plan, "pro") || strings.EqualFold(acct.Plan, "lifetime")
		if acct.Plan != "" {
			m.session.Plan = acct.Plan
		}
		if acct.PlanExpiresAt != "" {
			m.session.PlanExpiresAt = acct.PlanExpiresAt
		}
	}
	if m.db != nil {
		_ = saveSessionToDB(m.db, m.session)
	}
	m.mu.Unlock()

	return &syncResp, false, nil
}

func (m *Manager) clearLocalSessionOnly() {
	m.mu.Lock()
	m.authEpoch++
	m.session = Session{}
	m.pendingAuth = make(map[string]pendingPKCE)
	if m.db != nil {
		_ = clearSessionFromDB(m.db)
	}
	m.mu.Unlock()
}

func (m *Manager) clearLocalSessionIfMatch(reqToken string, reqEpoch uint64) {
	m.mu.Lock()
	if m.session.Token != reqToken || m.authEpoch != reqEpoch {
		m.mu.Unlock()
		return
	}
	m.authEpoch++
	m.session = Session{}
	m.pendingAuth = make(map[string]pendingPKCE)
	if m.db != nil {
		_ = clearSessionFromDB(m.db)
	}
	m.mu.Unlock()
}

func (m *Manager) revokeToken(ctx context.Context, baseURL, tok string) {
	if tok == "" || baseURL == "" {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/api/v1/auth/device-logout", nil)
	if err != nil {
		return
	}
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	resp, doErr := m.httpClient.Do(httpReq)
	if doErr == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (m *Manager) Logout(ctx context.Context) {
	m.mu.Lock()
	tok := m.session.Token
	baseURL := m.baseURL
	m.authEpoch++
	m.session = Session{}
	m.pendingAuth = make(map[string]pendingPKCE)
	if m.db != nil {
		_ = clearSessionFromDB(m.db)
	}
	m.mu.Unlock()

	m.revokeToken(ctx, baseURL, tok)
}
