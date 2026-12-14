package spotify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAccountsBaseURL = "https://accounts.spotify.com"
	defaultAPIBaseURL      = "https://api.spotify.com"
	authScopes             = "playlist-read-private playlist-read-collaborative"
	pendingAuthTTL         = 15 * time.Minute
	maxPendingAuths        = 32
)

// Config configures the Spotify OAuth and Web API client.
type Config struct {
	ClientID         string
	ClientSecret     string
	RedirectURI      string
	RefreshToken     string
	TokenFile        string
	AccountsBaseURL  string
	APIBaseURL       string
	HTTPClient       *http.Client
	PlaylistCacheTTL time.Duration
	Logger           *slog.Logger
}

type pendingAuth struct {
	codeVerifier string
	createdAt    time.Time
}

type persistedToken struct {
	RefreshToken string `json:"refresh_token"`
	UserName     string `json:"user_name,omitempty"`
}

// Client manages Spotify OAuth 2.0 (Auth Code or PKCE), token refresh, playlists, and search.
type Client struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger

	refreshMu sync.Mutex
	mu        sync.RWMutex

	accessToken    string
	refreshToken   string
	expiresAt      time.Time
	userName       string
	tokenPersisted bool

	pending       map[string]pendingAuth
	playlistCache []Item
	playlistAt    time.Time
}

// NewClient creates a Spotify API client and loads any persisted or configured refresh token.
func NewClient(cfg Config) *Client {
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	cfg.RefreshToken = strings.TrimSpace(cfg.RefreshToken)
	cfg.TokenFile = strings.TrimSpace(cfg.TokenFile)

	if strings.TrimSpace(cfg.AccountsBaseURL) == "" {
		cfg.AccountsBaseURL = defaultAccountsBaseURL
	} else {
		cfg.AccountsBaseURL = strings.TrimRight(strings.TrimSpace(cfg.AccountsBaseURL), "/")
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultAPIBaseURL
	} else {
		cfg.APIBaseURL = strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	}
	if cfg.PlaylistCacheTTL <= 0 {
		cfg.PlaylistCacheTTL = 60 * time.Second
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	c := &Client{
		cfg:     cfg,
		client:  client,
		logger:  logger,
		pending: make(map[string]pendingAuth),
	}

	if cfg.TokenFile != "" {
		if tok, err := loadTokenFile(cfg.TokenFile); err == nil && strings.TrimSpace(tok.RefreshToken) != "" {
			c.refreshToken = strings.TrimSpace(tok.RefreshToken)
			c.userName = strings.TrimSpace(tok.UserName)
			c.tokenPersisted = true
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Warn("failed to load spotify token file", "path", cfg.TokenFile, "error", err)
		}
	}

	if c.refreshToken == "" && cfg.RefreshToken != "" {
		c.refreshToken = cfg.RefreshToken
		c.tokenPersisted = true
	}

	return c
}

// Status returns whether Spotify is configured, connected, and persisted.
func (c *Client) Status(ctx context.Context) Status {
	c.mu.RLock()
	configured := c.cfg.ClientID != ""
	connected := configured && (c.refreshToken != "" || (c.accessToken != "" && time.Now().Before(c.expiresAt)))
	userName := c.userName
	persisted := c.tokenPersisted
	authMode := "pkce"
	if c.cfg.ClientSecret != "" {
		authMode = "secret"
	}
	redirectURI := c.cfg.RedirectURI
	c.mu.RUnlock()

	if connected && userName == "" && ctx != nil {
		if name, err := c.fetchUserName(ctx); err == nil && name != "" {
			userName = name
			c.mu.Lock()
			c.userName = name
			rt := c.refreshToken
			tokenFile := c.cfg.TokenFile
			c.mu.Unlock()
			if tokenFile != "" && rt != "" {
				if err := saveTokenFile(tokenFile, persistedToken{RefreshToken: rt, UserName: name}); err != nil {
					c.logger.Warn("failed to update spotify user name in token file", "error", err)
				}
			}
		}
	}

	return Status{
		Configured:     configured,
		Connected:      connected,
		UserName:       userName,
		RedirectURI:    redirectURI,
		TokenPersisted: persisted,
		AuthMode:       authMode,
	}
}

// StartAuth generates an OAuth authorization URL and CSRF state token.
func (c *Client) StartAuth() (string, string, error) {
	if c.cfg.ClientID == "" {
		return "", "", ErrNotConfigured
	}
	if c.cfg.RedirectURI == "" {
		return "", "", fmt.Errorf("%w: redirect_uri is not configured", ErrNotConfigured)
	}

	state, err := randomBase64URL(32)
	if err != nil {
		return "", "", fmt.Errorf("generate oauth state: %w", err)
	}

	var codeVerifier string
	var codeChallenge string
	usePKCE := c.cfg.ClientSecret == ""
	if usePKCE {
		codeVerifier, err = randomBase64URL(48)
		if err != nil {
			return "", "", fmt.Errorf("generate pkce verifier: %w", err)
		}
		sum := sha256.Sum256([]byte(codeVerifier))
		codeChallenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}

	now := time.Now()
	c.mu.Lock()
	for k, entry := range c.pending {
		if now.Sub(entry.createdAt) > pendingAuthTTL {
			delete(c.pending, k)
		}
	}
	if len(c.pending) >= maxPendingAuths {
		// Evict oldest pending state to keep the map bounded.
		var oldestKey string
		var oldestTime time.Time
		for k, entry := range c.pending {
			if oldestKey == "" || entry.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = entry.createdAt
			}
		}
		if oldestKey != "" {
			delete(c.pending, oldestKey)
		}
	}
	c.pending[state] = pendingAuth{
		codeVerifier: codeVerifier,
		createdAt:    now,
	}
	c.mu.Unlock()

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURI)
	q.Set("scope", authScopes)
	q.Set("state", state)
	if usePKCE {
		q.Set("code_challenge_method", "S256")
		q.Set("code_challenge", codeChallenge)
	}

	authURL := c.cfg.AccountsBaseURL + "/authorize?" + q.Encode()
	return authURL, c.cfg.RedirectURI, nil
}

// CompleteFromURL extracts code and state from a pasted OAuth callback URL or query string.
func (c *Client) CompleteFromURL(ctx context.Context, rawURL string) (Status, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return Status{}, fmt.Errorf("%w: callback_url is required", ErrInvalidArgument)
	}

	var values url.Values
	if strings.Contains(trimmed, "://") || strings.Contains(trimmed, "?") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return Status{}, fmt.Errorf("%w: invalid callback url", ErrInvalidArgument)
		}
		values = u.Query()
	} else {
		trimmed = strings.TrimPrefix(trimmed, "?")
		var err error
		values, err = url.ParseQuery(trimmed)
		if err != nil {
			return Status{}, fmt.Errorf("%w: invalid callback parameters", ErrInvalidArgument)
		}
	}

	if oauthErr := strings.TrimSpace(values.Get("error")); oauthErr != "" {
		desc := strings.TrimSpace(values.Get("error_description"))
		if desc != "" {
			return Status{}, fmt.Errorf("%w: spotify authorization error (%s): %s", ErrInvalidArgument, oauthErr, desc)
		}
		return Status{}, fmt.Errorf("%w: spotify authorization error: %s", ErrInvalidArgument, oauthErr)
	}

	return c.CompleteCallback(ctx, values.Get("code"), values.Get("state"))
}

// CompleteCallback verifies state, exchanges the authorization code for tokens, and persists them.
func (c *Client) CompleteCallback(ctx context.Context, code, state string) (Status, error) {
	if c.cfg.ClientID == "" {
		return Status{}, ErrNotConfigured
	}
	cleanCode := strings.TrimSpace(code)
	cleanState := strings.TrimSpace(state)
	if cleanCode == "" || cleanState == "" {
		return Status{}, fmt.Errorf("%w: code and state are required", ErrInvalidArgument)
	}

	c.mu.Lock()
	entry, ok := c.pending[cleanState]
	if ok {
		delete(c.pending, cleanState)
	}
	c.mu.Unlock()

	if !ok || time.Since(entry.createdAt) > pendingAuthTTL {
		return Status{}, fmt.Errorf("%w: invalid or expired oauth state", ErrInvalidArgument)
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", cleanCode)
	form.Set("redirect_uri", c.cfg.RedirectURI)

	useBasic := c.cfg.ClientSecret != ""
	if !useBasic {
		form.Set("client_id", c.cfg.ClientID)
		form.Set("code_verifier", entry.codeVerifier)
	}

	tok, err := c.exchangeToken(ctx, form, useBasic)
	if err != nil {
		return Status{}, err
	}

	expiresIn := tok.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}

	c.mu.Lock()
	c.accessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		c.refreshToken = tok.RefreshToken
	}
	c.expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	c.userName = ""
	c.playlistCache = nil
	c.playlistAt = time.Time{}
	rt := c.refreshToken
	c.mu.Unlock()

	userName, _ := c.fetchUserName(ctx)
	persisted := false
	if c.cfg.TokenFile != "" && rt != "" {
		if err := saveTokenFile(c.cfg.TokenFile, persistedToken{RefreshToken: rt, UserName: userName}); err != nil {
			c.logger.Warn("failed to persist spotify refresh token", "path", c.cfg.TokenFile, "error", err)
		} else {
			persisted = true
		}
	}

	c.mu.Lock()
	if userName != "" {
		c.userName = userName
	}
	c.tokenPersisted = persisted
	c.mu.Unlock()

	st := c.Status(ctx)
	if !persisted && c.cfg.TokenFile != "" {
		st.Message = "Connected in memory only; refresh token could not be written to disk."
	}
	return st, nil
}

// Disconnect clears cached Spotify tokens and deletes the persisted token file if present.
func (c *Client) Disconnect() Status {
	c.mu.Lock()
	c.accessToken = ""
	c.refreshToken = ""
	c.expiresAt = time.Time{}
	c.userName = ""
	c.tokenPersisted = false
	c.playlistCache = nil
	c.playlistAt = time.Time{}
	tokenFile := c.cfg.TokenFile
	c.mu.Unlock()

	if tokenFile != "" {
		if err := os.Remove(tokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.logger.Warn("failed to remove spotify token file", "path", tokenFile, "error", err)
		}
	}
	return c.Status(context.Background())
}

// ListPlaylists returns the current user's Spotify playlists, using a short TTL cache.
func (c *Client) ListPlaylists(ctx context.Context, forceRefresh bool) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	if !forceRefresh {
		c.mu.RLock()
		if len(c.playlistCache) > 0 && time.Since(c.playlistAt) < c.cfg.PlaylistCacheTTL {
			cached := slices.Clone(c.playlistCache)
			c.mu.RUnlock()
			return cached, nil
		}
		c.mu.RUnlock()
	}

	const pageSize = 50
	const maxItems = 200

	var items []Item
	offset := 0
	for offset < maxItems {
		path := fmt.Sprintf("/v1/me/playlists?limit=%d&offset=%d", pageSize, offset)
		var resp apiPlaylistPage
		if err := c.doAPIJSON(ctx, path, &resp); err != nil {
			if offset == 0 {
				return nil, err
			}
			break
		}
		for _, pl := range resp.Items {
			if pl == nil || strings.TrimSpace(pl.URI) == "" {
				continue
			}
			items = append(items, mapPlaylist(*pl))
		}
		if len(resp.Items) == 0 || resp.Next == "" || len(items) >= maxItems {
			break
		}
		offset += len(resp.Items)
	}

	c.mu.Lock()
	c.playlistCache = slices.Clone(items)
	c.playlistAt = time.Now()
	c.mu.Unlock()

	return items, nil
}

// Search searches Spotify playlists, albums, and tracks with a cap of 10 results per type.
func (c *Client) Search(ctx context.Context, query, itemType string) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: query q is required", ErrInvalidArgument)
	}

	var apiTypes string
	switch strings.ToLower(strings.TrimSpace(itemType)) {
	case "", "all":
		apiTypes = "playlist,album,track"
	case "playlist", "album", "track":
		apiTypes = strings.ToLower(strings.TrimSpace(itemType))
	default:
		return nil, fmt.Errorf("%w: type must be all, playlist, album, or track", ErrInvalidArgument)
	}

	params := url.Values{}
	params.Set("q", q)
	params.Set("type", apiTypes)
	// Spotify 2026 Development Mode caps /v1/search limit to 10.
	params.Set("limit", "10")

	var resp apiSearchResponse
	if err := c.doAPIJSON(ctx, "/v1/search?"+params.Encode(), &resp); err != nil {
		return nil, err
	}

	var out []Item
	if resp.Playlists != nil {
		for _, pl := range resp.Playlists.Items {
			if pl == nil || strings.TrimSpace(pl.URI) == "" {
				continue
			}
			out = append(out, mapPlaylist(*pl))
		}
	}
	if resp.Albums != nil {
		for _, al := range resp.Albums.Items {
			if al == nil || strings.TrimSpace(al.URI) == "" {
				continue
			}
			out = append(out, mapAlbum(*al))
		}
	}
	if resp.Tracks != nil {
		for _, tr := range resp.Tracks.Items {
			if tr == nil || strings.TrimSpace(tr.URI) == "" {
				continue
			}
			out = append(out, mapTrack(*tr))
		}
	}
	return out, nil
}

func (c *Client) fetchUserName(ctx context.Context) (string, error) {
	var me struct {
		DisplayName string `json:"display_name"`
		ID          string `json:"id"`
	}
	if err := c.doAPIJSON(ctx, "/v1/me", &me); err != nil {
		return "", err
	}
	if name := strings.TrimSpace(me.DisplayName); name != "" {
		return name, nil
	}
	return strings.TrimSpace(me.ID), nil
}

func (c *Client) doAPIJSON(ctx context.Context, path string, dst any) error {
	token, err := c.ensureAccessToken(ctx, false)
	if err != nil {
		return err
	}

	status, body, retryAfter, err := c.getWithBearer(ctx, path, token)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		token, err = c.ensureAccessToken(ctx, true)
		if err != nil {
			return err
		}
		status, body, retryAfter, err = c.getWithBearer(ctx, path, token)
		if err != nil {
			return err
		}
	}

	if status < 200 || status >= 300 {
		return parseAPIError(status, body, retryAfter)
	}
	if dst == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode spotify response: %w", err)
	}
	return nil
}

func (c *Client) getWithBearer(ctx context.Context, path, token string) (int, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.APIBaseURL+path, nil)
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, 0, err
	}
	retryAfter := 0
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if v, err := strconv.Atoi(ra); err == nil && v > 0 {
			retryAfter = v
		}
	}
	return resp.StatusCode, body, retryAfter, nil
}

func (c *Client) ensureAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	if c.cfg.ClientID == "" {
		return "", ErrNotConfigured
	}

	c.mu.RLock()
	tok := c.accessToken
	exp := c.expiresAt
	rt := c.refreshToken
	c.mu.RUnlock()

	if !forceRefresh && tok != "" && time.Now().Add(60*time.Second).Before(exp) {
		return tok, nil
	}
	if rt == "" {
		return "", ErrNotConnected
	}

	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	c.mu.RLock()
	tok = c.accessToken
	exp = c.expiresAt
	rt = c.refreshToken
	c.mu.RUnlock()

	if !forceRefresh && tok != "" && time.Now().Add(60*time.Second).Before(exp) {
		return tok, nil
	}
	if rt == "" {
		return "", ErrNotConnected
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", rt)

	useBasic := c.cfg.ClientSecret != ""
	if !useBasic {
		form.Set("client_id", c.cfg.ClientID)
	}

	respTok, err := c.exchangeToken(ctx, form, useBasic)
	if err != nil {
		return "", err
	}

	expiresIn := respTok.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}

	c.mu.Lock()
	c.accessToken = respTok.AccessToken
	if respTok.RefreshToken != "" {
		c.refreshToken = respTok.RefreshToken
	}
	c.expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	newRT := c.refreshToken
	userName := c.userName
	rotated := respTok.RefreshToken != "" && respTok.RefreshToken != rt
	c.mu.Unlock()

	if rotated && c.cfg.TokenFile != "" && newRT != "" {
		if err := saveTokenFile(c.cfg.TokenFile, persistedToken{RefreshToken: newRT, UserName: userName}); err != nil {
			c.logger.Warn("failed to persist rotated spotify refresh token", "path", c.cfg.TokenFile, "error", err)
		} else {
			c.mu.Lock()
			c.tokenPersisted = true
			c.mu.Unlock()
		}
	}

	return respTok.AccessToken, nil
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int    `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (c *Client) exchangeToken(ctx context.Context, form url.Values, useBasic bool) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.AccountsBaseURL+"/api/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if useBasic {
		creds := base64.StdEncoding.EncodeToString([]byte(c.cfg.ClientID + ":" + c.cfg.ClientSecret))
		req.Header.Set("Authorization", "Basic "+creds)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenResponse{}, err
	}

	var parsed tokenResponse
	_ = json.Unmarshal(body, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if parsed.Error == "invalid_grant" && form.Get("grant_type") == "refresh_token" {
			c.clearTokens()
			return tokenResponse{}, ErrNotConnected
		}
		msg := strings.TrimSpace(parsed.ErrorDescription)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Error)
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return tokenResponse{}, &APIError{StatusCode: resp.StatusCode, Message: msg}
	}

	if strings.TrimSpace(parsed.AccessToken) == "" {
		return tokenResponse{}, fmt.Errorf("spotify token response missing access_token")
	}
	return parsed, nil
}

func (c *Client) clearTokens() {
	c.mu.Lock()
	c.accessToken = ""
	c.refreshToken = ""
	c.expiresAt = time.Time{}
	c.userName = ""
	c.tokenPersisted = false
	c.playlistCache = nil
	c.playlistAt = time.Time{}
	c.mu.Unlock()
}

type apiImage struct {
	URL string `json:"url"`
}

type apiOwner struct {
	DisplayName string `json:"display_name"`
}

type apiTrackRef struct {
	Total int `json:"total"`
}

type apiPlaylist struct {
	ID     string       `json:"id"`
	URI    string       `json:"uri"`
	Name   string       `json:"name"`
	Images []apiImage   `json:"images"`
	Owner  *apiOwner    `json:"owner"`
	Tracks *apiTrackRef `json:"tracks"`
	Items  *apiTrackRef `json:"items"`
}

type apiPlaylistPage struct {
	Items []*apiPlaylist `json:"items"`
	Next  string         `json:"next"`
}

type apiArtist struct {
	Name string `json:"name"`
}

type apiAlbum struct {
	ID          string      `json:"id"`
	URI         string      `json:"uri"`
	Name        string      `json:"name"`
	Images      []apiImage  `json:"images"`
	Artists     []apiArtist `json:"artists"`
	TotalTracks int         `json:"total_tracks"`
}

type apiTrack struct {
	ID      string      `json:"id"`
	URI     string      `json:"uri"`
	Name    string      `json:"name"`
	Artists []apiArtist `json:"artists"`
	Album   *apiAlbum   `json:"album"`
}

type apiSearchResponse struct {
	Playlists *struct {
		Items []*apiPlaylist `json:"items"`
	} `json:"playlists"`
	Albums *struct {
		Items []*apiAlbum `json:"items"`
	} `json:"albums"`
	Tracks *struct {
		Items []*apiTrack `json:"items"`
	} `json:"tracks"`
}

func mapPlaylist(pl apiPlaylist) Item {
	total := 0
	if pl.Tracks != nil && pl.Tracks.Total > 0 {
		total = pl.Tracks.Total
	} else if pl.Items != nil && pl.Items.Total > 0 {
		total = pl.Items.Total
	}

	var parts []string
	if pl.Owner != nil && strings.TrimSpace(pl.Owner.DisplayName) != "" {
		parts = append(parts, strings.TrimSpace(pl.Owner.DisplayName))
	}
	if total > 0 {
		parts = append(parts, formatTrackCount(total))
	}

	return Item{
		ID:         pl.ID,
		Type:       "playlist",
		URI:        pl.URI,
		Name:       pl.Name,
		Subtitle:   strings.Join(parts, " \u00b7 "),
		ImageURL:   firstImageURL(pl.Images),
		TrackCount: total,
	}
}

func mapAlbum(al apiAlbum) Item {
	var parts []string
	if names := joinArtistNames(al.Artists); names != "" {
		parts = append(parts, names)
	}
	if al.TotalTracks > 0 {
		parts = append(parts, formatTrackCount(al.TotalTracks))
	}
	return Item{
		ID:         al.ID,
		Type:       "album",
		URI:        al.URI,
		Name:       al.Name,
		Subtitle:   strings.Join(parts, " \u00b7 "),
		ImageURL:   firstImageURL(al.Images),
		TrackCount: al.TotalTracks,
	}
}

func mapTrack(tr apiTrack) Item {
	var parts []string
	if names := joinArtistNames(tr.Artists); names != "" {
		parts = append(parts, names)
	}
	imageURL := ""
	if tr.Album != nil {
		if albName := strings.TrimSpace(tr.Album.Name); albName != "" {
			parts = append(parts, albName)
		}
		imageURL = firstImageURL(tr.Album.Images)
	}
	return Item{
		ID:       tr.ID,
		Type:     "track",
		URI:      tr.URI,
		Name:     tr.Name,
		Subtitle: strings.Join(parts, " \u00b7 "),
		ImageURL: imageURL,
	}
}

func firstImageURL(images []apiImage) string {
	for _, img := range images {
		if u := strings.TrimSpace(img.URL); u != "" {
			return u
		}
	}
	return ""
}

func joinArtistNames(artists []apiArtist) string {
	names := make([]string, 0, len(artists))
	for _, a := range artists {
		if n := strings.TrimSpace(a.Name); n != "" {
			names = append(names, n)
		}
	}
	return strings.Join(names, ", ")
}

func formatTrackCount(n int) string {
	if n == 1 {
		return "1 track"
	}
	return fmt.Sprintf("%d tracks", n)
}

func parseAPIError(status int, body []byte, retryAfter int) error {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := ""
	if json.Unmarshal(body, &env) == nil {
		msg = strings.TrimSpace(env.Error.Message)
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &APIError{
		StatusCode: status,
		Message:    msg,
		RetryAfter: retryAfter,
	}
}

func randomBase64URL(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func loadTokenFile(path string) (persistedToken, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return persistedToken{}, err
	}
	var tok persistedToken
	if err := json.Unmarshal(data, &tok); err != nil {
		return persistedToken{}, err
	}
	return tok, nil
}

func saveTokenFile(path string, tok persistedToken) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(tok)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".spotify-token-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
