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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAccountsBaseURL = "https://accounts.spotify.com"
	defaultAPIBaseURL      = "https://api.spotify.com"
	authScopes             = "playlist-read-private playlist-read-collaborative playlist-modify-public playlist-modify-private user-library-read user-library-modify user-follow-read user-follow-modify user-read-recently-played user-read-currently-playing user-top-read"
	pendingAuthTTL         = 15 * time.Minute
	maxPendingAuths        = 32
	maxLibraryURIs         = 40
	maxRecentItems         = 20
	maxRecentMetaLookups   = 12
	recentMetaCacheTTL     = 15 * time.Minute
	maxRecentMetaCacheSize = 100
)

var spotifyLibraryIDRegexp = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// Config configures the Spotify OAuth and Web API client.
type Config struct {
	ClientID         string
	ClientSecret     string
	RedirectURI      string
	RefreshToken     string
	TokenFile        string
	RecentFile       string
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
	Scope        string `json:"scope,omitempty"`
}

type persistedRecent struct {
	Items []Item `json:"items"`
}

type cachedItemMeta struct {
	item      Item
	fetchedAt time.Time
}

// Client manages Spotify OAuth 2.0 (Auth Code or PKCE), token refresh, playlists, library, and search.
type Client struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger

	refreshMu       sync.Mutex
	recentPersistMu sync.Mutex
	mu              sync.RWMutex

	accessToken    string
	refreshToken   string
	expiresAt      time.Time
	userName       string
	scope          string
	tokenPersisted bool

	pending          map[string]pendingAuth
	playlistCache    []Item
	playlistAt       time.Time
	savedTracksCache []Item
	savedTracksAt    time.Time
	savedAlbumsCache []Item
	savedAlbumsAt    time.Time
	recentCache      []Item
	recentAt         time.Time
	localRecent      []Item
	recentMetaCache  map[string]cachedItemMeta
	topTracksCache   map[string][]Item
	topTracksAt      map[string]time.Time
}

// NewClient creates a Spotify API client and loads any persisted or configured refresh token.
func NewClient(cfg Config) *Client {
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	cfg.RefreshToken = strings.TrimSpace(cfg.RefreshToken)
	cfg.TokenFile = strings.TrimSpace(cfg.TokenFile)
	cfg.RecentFile = strings.TrimSpace(cfg.RecentFile)
	if cfg.RecentFile == "" && cfg.TokenFile != "" {
		cfg.RecentFile = deriveRecentFile(cfg.TokenFile)
	}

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
		cfg:             cfg,
		client:          client,
		logger:          logger,
		pending:         make(map[string]pendingAuth),
		recentMetaCache: make(map[string]cachedItemMeta),
		topTracksCache:  make(map[string][]Item),
		topTracksAt:     make(map[string]time.Time),
	}

	if cfg.TokenFile != "" {
		if tok, err := loadTokenFile(cfg.TokenFile); err == nil && strings.TrimSpace(tok.RefreshToken) != "" {
			c.refreshToken = strings.TrimSpace(tok.RefreshToken)
			c.userName = strings.TrimSpace(tok.UserName)
			c.scope = strings.TrimSpace(tok.Scope)
			c.tokenPersisted = true
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Warn("failed to load spotify token file", "path", cfg.TokenFile, "error", err)
		}
	}

	if c.refreshToken == "" && cfg.RefreshToken != "" {
		c.refreshToken = cfg.RefreshToken
		c.tokenPersisted = true
	}

	if cfg.RecentFile != "" {
		if loaded, err := loadRecentFile(cfg.RecentFile); err == nil {
			c.localRecent = sanitizeRecentItems(loaded, maxRecentItems)
		} else if !errors.Is(err, os.ErrNotExist) {
			logger.Warn("failed to load spotify recent file", "path", cfg.RecentFile, "error", err)
		}
	}

	return c
}

// Status returns whether Spotify is configured, connected, and persisted.
func (c *Client) Status(ctx context.Context) Status {
	c.mu.RLock()
	configured := c.cfg.ClientID != ""
	connected := configured && (c.refreshToken != "" || (c.accessToken != "" && time.Now().Before(c.expiresAt)))
	userName := c.userName
	scope := c.scope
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
			curScope := c.scope
			tokenFile := c.cfg.TokenFile
			c.mu.Unlock()
			if tokenFile != "" && rt != "" {
				if err := saveTokenFile(tokenFile, persistedToken{RefreshToken: rt, UserName: name, Scope: curScope}); err != nil {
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
		Scopes:         strings.Fields(scope),
		LibraryEnabled: hasLibraryScopes(scope),
		HistoryEnabled: hasHistoryScopes(scope),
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

	tokScope := strings.TrimSpace(tok.Scope)
	c.mu.Lock()
	c.accessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		c.refreshToken = tok.RefreshToken
	}
	c.expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	c.userName = ""
	c.scope = tokScope
	c.invalidateLibraryCachesLocked()
	rt := c.refreshToken
	c.mu.Unlock()

	userName, _ := c.fetchUserName(ctx)
	persisted := false
	if c.cfg.TokenFile != "" && rt != "" {
		if err := saveTokenFile(c.cfg.TokenFile, persistedToken{RefreshToken: rt, UserName: userName, Scope: tokScope}); err != nil {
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
	c.scope = ""
	c.tokenPersisted = false
	c.localRecent = nil
	c.recentMetaCache = make(map[string]cachedItemMeta)
	c.invalidateLibraryCachesLocked()
	tokenFile := c.cfg.TokenFile
	c.mu.Unlock()

	if tokenFile != "" {
		if err := os.Remove(tokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.logger.Warn("failed to remove spotify token file", "path", tokenFile, "error", err)
		}
	}
	c.removeRecentFile()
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

// ListSavedTracks returns the current user's saved Spotify tracks, using a short TTL cache.
func (c *Client) ListSavedTracks(ctx context.Context, forceRefresh bool) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	if !forceRefresh {
		c.mu.RLock()
		if len(c.savedTracksCache) > 0 && time.Since(c.savedTracksAt) < c.cfg.PlaylistCacheTTL {
			cached := slices.Clone(c.savedTracksCache)
			c.mu.RUnlock()
			return cached, nil
		}
		c.mu.RUnlock()
	}

	const pageSize = 50
	const maxItems = 100

	var items []Item
	offset := 0
	for offset < maxItems {
		path := fmt.Sprintf("/v1/me/tracks?limit=%d&offset=%d", pageSize, offset)
		var resp apiSavedTrackPage
		if err := c.doAPIJSON(ctx, path, &resp); err != nil {
			if offset == 0 {
				return nil, err
			}
			break
		}
		for _, entry := range resp.Items {
			if entry == nil || entry.Track == nil || strings.TrimSpace(entry.Track.URI) == "" {
				continue
			}
			items = append(items, mapTrack(*entry.Track))
		}
		if len(resp.Items) == 0 || resp.Next == "" || len(items) >= maxItems {
			break
		}
		offset += len(resp.Items)
	}

	c.mu.Lock()
	c.savedTracksCache = slices.Clone(items)
	c.savedTracksAt = time.Now()
	c.mu.Unlock()

	return items, nil
}

// ListSavedAlbums returns the current user's saved Spotify albums, using a short TTL cache.
func (c *Client) ListSavedAlbums(ctx context.Context, forceRefresh bool) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	if !forceRefresh {
		c.mu.RLock()
		if len(c.savedAlbumsCache) > 0 && time.Since(c.savedAlbumsAt) < c.cfg.PlaylistCacheTTL {
			cached := slices.Clone(c.savedAlbumsCache)
			c.mu.RUnlock()
			return cached, nil
		}
		c.mu.RUnlock()
	}

	const pageSize = 50
	const maxItems = 100

	var items []Item
	offset := 0
	for offset < maxItems {
		path := fmt.Sprintf("/v1/me/albums?limit=%d&offset=%d", pageSize, offset)
		var resp apiSavedAlbumPage
		if err := c.doAPIJSON(ctx, path, &resp); err != nil {
			if offset == 0 {
				return nil, err
			}
			break
		}
		for _, entry := range resp.Items {
			if entry == nil || entry.Album == nil || strings.TrimSpace(entry.Album.URI) == "" {
				continue
			}
			items = append(items, mapAlbum(*entry.Album))
		}
		if len(resp.Items) == 0 || resp.Next == "" || len(items) >= maxItems {
			break
		}
		offset += len(resp.Items)
	}

	c.mu.Lock()
	c.savedAlbumsCache = slices.Clone(items)
	c.savedAlbumsAt = time.Now()
	c.mu.Unlock()

	return items, nil
}

// RecordPlayed records a locally initiated playlist or album play so it appears in Recently Played.
func (c *Client) RecordPlayed(item Item) {
	norm, err := NormalizeLibraryURI(item.URI)
	if err != nil {
		return
	}
	kind, id, ok := splitCanonicalSpotifyURI(norm)
	if !ok || (kind != "playlist" && kind != "album") {
		return
	}

	rec := Item{
		ID:         id,
		Type:       kind,
		URI:        norm,
		Name:       strings.TrimSpace(item.Name),
		Subtitle:   strings.TrimSpace(item.Subtitle),
		ImageURL:   strings.TrimSpace(item.ImageURL),
		TrackCount: item.TrackCount,
		PlayedAt:   strings.TrimSpace(item.PlayedAt),
	}

	c.mu.Lock()

	if cached, found := c.lookupCachedContainerLocked(norm, time.Now()); found {
		rec = mergeItemFields(rec, cached)
	}
	if rec.Name == "" {
		c.mu.Unlock()
		return
	}
	if rec.PlayedAt == "" {
		rec.PlayedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}

	updated := make([]Item, 0, min(len(c.localRecent)+1, maxRecentItems))
	updated = append(updated, rec)
	for _, existing := range c.localRecent {
		if existing.URI == rec.URI {
			continue
		}
		updated = append(updated, existing)
		if len(updated) >= maxRecentItems {
			break
		}
	}
	c.localRecent = updated
	if len(c.recentCache) > 0 && time.Since(c.recentAt) < c.cfg.PlaylistCacheTTL {
		c.recentCache = mergeRecentItems(updated, c.recentCache, maxRecentItems)
	} else {
		c.recentAt = time.Time{}
	}
	c.mu.Unlock()

	c.persistLocalRecent()
}

type recentCandidate struct {
	kind     string
	id       string
	uri      string
	playedAt string
	resolved *Item
}

// ListRecentlyPlayed returns the current user's recently played playlists and albums, deduplicated by URI.
func (c *Client) ListRecentlyPlayed(ctx context.Context, forceRefresh bool) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	if !forceRefresh {
		c.mu.RLock()
		if len(c.recentCache) > 0 && time.Since(c.recentAt) < c.cfg.PlaylistCacheTTL {
			cached := slices.Clone(c.recentCache)
			c.mu.RUnlock()
			return cached, nil
		}
		c.mu.RUnlock()
	}

	var resp apiRecentlyPlayedResponse
	if err := c.doAPIJSON(ctx, "/v1/me/player/recently-played?limit=50", &resp); err != nil {
		return nil, err
	}

	maxCandidates := maxRecentItems + 10
	candidates := make([]*recentCandidate, 0, min(len(resp.Items)+1, maxCandidates))
	seenPrimary := make(map[string]struct{}, maxCandidates)

	c.mu.RLock()
	curScope := c.scope
	c.mu.RUnlock()
	if curScope == "" || hasAllScopes(curScope, []string{"user-read-currently-playing"}) {
		if curCand := c.fetchCurrentlyPlayingCandidate(ctx); curCand != nil {
			seenPrimary[curCand.uri] = struct{}{}
			candidates = append(candidates, curCand)
		}
	}

	for _, entry := range resp.Items {
		if entry == nil || entry.Context == nil {
			continue
		}
		kind, id, normURI, ok := parseSpotifyContainerRef(entry.Context.URI)
		if !ok {
			continue
		}
		if _, dup := seenPrimary[normURI]; dup {
			continue
		}

		cand := &recentCandidate{
			kind:     kind,
			id:       id,
			uri:      normURI,
			playedAt: strings.TrimSpace(entry.PlayedAt),
		}
		if kind == "album" && entry.Track != nil {
			if albItem, ok := albumItemFromTrack(entry.Track); ok && albItem.URI == normURI {
				cand.resolved = &albItem
			}
		}

		seenPrimary[normURI] = struct{}{}
		candidates = append(candidates, cand)
		if len(candidates) >= maxCandidates {
			break
		}
	}

	// Step 1: Resolve unresolved candidates from in-memory caches.
	now := time.Now()
	unresolvedPlaylists := false
	c.mu.RLock()
	for _, cand := range candidates {
		if cand.resolved != nil {
			continue
		}
		if item, found := c.lookupCachedContainerLocked(cand.uri, now); found {
			itemCopy := item
			cand.resolved = &itemCopy
		} else if cand.kind == "playlist" {
			unresolvedPlaylists = true
		}
	}
	c.mu.RUnlock()

	// Step 2: Best-effort match against the user's playlists if any playlist context is still unresolved.
	if unresolvedPlaylists && (ctx == nil || ctx.Err() == nil) {
		if pls, err := c.ListPlaylists(ctx, false); err == nil {
			byURI := make(map[string]Item, len(pls))
			for _, pl := range pls {
				if _, _, normURI, ok := parseSpotifyContainerRef(pl.URI); ok {
					pl.URI = normURI
					byURI[normURI] = pl
				} else if pl.URI != "" {
					byURI[pl.URI] = pl
				}
			}
			for _, cand := range candidates {
				if cand.resolved == nil && cand.kind == "playlist" {
					if pl, ok := byURI[cand.uri]; ok {
						plCopy := pl
						cand.resolved = &plCopy
					}
				}
			}
		}
	}

	// Step 3: Fetch remaining unresolved playlist/album metadata individually (bounded).
	lookups := 0
	for _, cand := range candidates {
		if cand.resolved != nil {
			continue
		}
		if lookups >= maxRecentMetaLookups {
			break
		}
		if ctx != nil && ctx.Err() != nil {
			break
		}
		lookups++
		item, ok := c.fetchRecentContainerMeta(ctx, cand.kind, cand.id, cand.uri)
		if ok {
			itemCopy := item
			cand.resolved = &itemCopy
		}
	}

	// Step 4: Assemble API items preserving order (skip unresolved playlists/albums rather than fabricating albums).
	apiItems := make([]Item, 0, len(candidates))
	seenFinal := make(map[string]struct{}, len(candidates))
	for _, cand := range candidates {
		if cand.resolved == nil {
			continue
		}
		chosen := *cand.resolved
		if chosen.URI == "" || chosen.Name == "" {
			continue
		}
		if _, dup := seenFinal[chosen.URI]; dup {
			continue
		}
		seenFinal[chosen.URI] = struct{}{}
		chosen.PlayedAt = cand.playedAt
		apiItems = append(apiItems, chosen)
	}

	c.mu.RLock()
	localCopy := slices.Clone(c.localRecent)
	c.mu.RUnlock()

	items := mergeRecentItems(localCopy, apiItems, maxRecentItems)

	c.mu.Lock()
	c.recentCache = slices.Clone(items)
	c.recentAt = time.Now()
	c.mu.Unlock()

	return items, nil
}

func (c *Client) fetchCurrentlyPlayingCandidate(ctx context.Context) *recentCandidate {
	var cur apiCurrentlyPlayingResponse
	if err := c.doAPIJSON(ctx, "/v1/me/player/currently-playing", &cur); err != nil {
		return nil
	}
	if cur.Context == nil {
		return nil
	}
	kind, id, normURI, ok := parseSpotifyContainerRef(cur.Context.URI)
	if !ok {
		return nil
	}
	var playedAt string
	if cur.IsPlaying || cur.Timestamp <= 0 {
		playedAt = time.Now().UTC().Format(time.RFC3339Nano)
	} else {
		playedAt = time.UnixMilli(cur.Timestamp).UTC().Format(time.RFC3339Nano)
	}
	cand := &recentCandidate{
		kind:     kind,
		id:       id,
		uri:      normURI,
		playedAt: playedAt,
	}
	if kind == "album" && cur.Item != nil {
		if albItem, ok := albumItemFromTrack(cur.Item); ok && albItem.URI == normURI {
			cand.resolved = &albItem
		}
	}
	return cand
}

func (c *Client) lookupCachedContainerLocked(normURI string, now time.Time) (Item, bool) {
	for _, pl := range c.playlistCache {
		if _, _, plNorm, ok := parseSpotifyContainerRef(pl.URI); ok && plNorm == normURI {
			pl.URI = plNorm
			return pl, true
		} else if pl.URI == normURI {
			return pl, true
		}
	}
	for _, al := range c.savedAlbumsCache {
		if _, _, alNorm, ok := parseSpotifyContainerRef(al.URI); ok && alNorm == normURI {
			al.URI = alNorm
			return al, true
		} else if al.URI == normURI {
			return al, true
		}
	}
	if cached, ok := c.recentMetaCache[normURI]; ok && now.Sub(cached.fetchedAt) < recentMetaCacheTTL {
		return cached.item, true
	}
	return Item{}, false
}

func (c *Client) fetchRecentContainerMeta(ctx context.Context, kind, id, normURI string) (Item, bool) {
	if !spotifyLibraryIDRegexp.MatchString(id) {
		return Item{}, false
	}
	var item Item
	switch kind {
	case "playlist":
		var pl apiPlaylist
		if err := c.doAPIJSON(ctx, "/v1/playlists/"+id, &pl); err != nil {
			return Item{}, false
		}
		if strings.TrimSpace(pl.Name) == "" {
			return Item{}, false
		}
		item = mapPlaylist(pl)
	case "album":
		var al apiAlbum
		if err := c.doAPIJSON(ctx, "/v1/albums/"+id, &al); err != nil {
			return Item{}, false
		}
		if strings.TrimSpace(al.Name) == "" {
			return Item{}, false
		}
		item = mapAlbum(al)
	default:
		return Item{}, false
	}
	item.ID = id
	item.Type = kind
	item.URI = normURI

	now := time.Now()
	c.mu.Lock()
	if c.recentMetaCache == nil {
		c.recentMetaCache = make(map[string]cachedItemMeta)
	}
	if len(c.recentMetaCache) >= maxRecentMetaCacheSize {
		for k, v := range c.recentMetaCache {
			if now.Sub(v.fetchedAt) >= recentMetaCacheTTL {
				delete(c.recentMetaCache, k)
			}
		}
		if len(c.recentMetaCache) >= maxRecentMetaCacheSize {
			var oldestKey string
			var oldestAt time.Time
			for k, v := range c.recentMetaCache {
				if oldestKey == "" || v.fetchedAt.Before(oldestAt) {
					oldestKey = k
					oldestAt = v.fetchedAt
				}
			}
			if oldestKey != "" {
				delete(c.recentMetaCache, oldestKey)
			}
		}
	}
	c.recentMetaCache[normURI] = cachedItemMeta{item: item, fetchedAt: now}
	c.mu.Unlock()

	return item, true
}

func splitCanonicalSpotifyURI(normURI string) (kind, id string, ok bool) {
	parts := strings.Split(normURI, ":")
	if len(parts) != 3 || parts[0] != "spotify" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func parseSpotifyContainerRef(rawURI string) (kind, id, normURI string, ok bool) {
	norm, err := NormalizeLibraryURI(rawURI)
	if err != nil {
		return "", "", "", false
	}
	k, i, ok := splitCanonicalSpotifyURI(norm)
	if !ok || (k != "playlist" && k != "album") {
		return "", "", "", false
	}
	return k, i, norm, true
}

func albumItemFromTrack(tr *apiTrack) (Item, bool) {
	if tr == nil || tr.Album == nil {
		return Item{}, false
	}
	alb := *tr.Album
	var id, normURI string
	if kind, parsedID, parsedURI, ok := parseSpotifyContainerRef(alb.URI); ok && kind == "album" {
		id = parsedID
		normURI = parsedURI
	} else {
		cleanID := strings.TrimSpace(alb.ID)
		if !spotifyLibraryIDRegexp.MatchString(cleanID) {
			return Item{}, false
		}
		id = cleanID
		normURI = "spotify:album:" + cleanID
	}
	if strings.TrimSpace(alb.Name) == "" {
		return Item{}, false
	}
	alb.ID = id
	alb.URI = normURI
	if len(alb.Artists) == 0 && len(tr.Artists) > 0 {
		alb.Artists = tr.Artists
	}
	return mapAlbum(alb), true
}

func mergeItemFields(primary, secondary Item) Item {
	if primary.Name == "" {
		primary.Name = secondary.Name
	}
	if primary.Subtitle == "" {
		primary.Subtitle = secondary.Subtitle
	}
	if primary.ImageURL == "" {
		primary.ImageURL = secondary.ImageURL
	}
	if primary.TrackCount == 0 {
		primary.TrackCount = secondary.TrackCount
	}
	return primary
}

func parsePlayedAt(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func mergeRecentItems(localItems, apiItems []Item, limit int) []Item {
	byURI := make(map[string]Item, len(localItems)+len(apiItems))
	order := make([]string, 0, len(localItems)+len(apiItems))

	insert := func(it Item) {
		if it.URI == "" || it.Name == "" {
			return
		}
		existing, exists := byURI[it.URI]
		if !exists {
			byURI[it.URI] = it
			order = append(order, it.URI)
			return
		}
		itTime, itOK := parsePlayedAt(it.PlayedAt)
		exTime, exOK := parsePlayedAt(existing.PlayedAt)
		if itOK && (!exOK || itTime.After(exTime)) {
			byURI[it.URI] = mergeItemFields(it, existing)
		} else {
			byURI[it.URI] = mergeItemFields(existing, it)
		}
	}

	for _, it := range localItems {
		insert(it)
	}
	for _, it := range apiItems {
		insert(it)
	}

	merged := make([]Item, 0, len(order))
	for _, uri := range order {
		merged = append(merged, byURI[uri])
	}

	slices.SortStableFunc(merged, func(a, b Item) int {
		ta, aOK := parsePlayedAt(a.PlayedAt)
		tb, bOK := parsePlayedAt(b.PlayedAt)
		if aOK && bOK {
			if ta.After(tb) {
				return -1
			}
			if tb.After(ta) {
				return 1
			}
			return 0
		}
		if aOK && !bOK {
			return -1
		}
		if !aOK && bOK {
			return 1
		}
		return 0
	})

	if limit > 0 && len(merged) > limit {
		merged = merged[:limit]
	}
	return merged
}

// ListTopTracks returns the current user's top tracks for the requested time_range.
func (c *Client) ListTopTracks(ctx context.Context, timeRange string, forceRefresh bool) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	tr := strings.ToLower(strings.TrimSpace(timeRange))
	if tr == "" {
		tr = "short_term"
	}
	switch tr {
	case "short_term", "medium_term", "long_term":
	default:
		return nil, fmt.Errorf("%w: time_range must be short_term, medium_term, or long_term", ErrInvalidArgument)
	}

	if !forceRefresh {
		c.mu.RLock()
		if cached, ok := c.topTracksCache[tr]; ok && len(cached) > 0 && time.Since(c.topTracksAt[tr]) < c.cfg.PlaylistCacheTTL {
			out := slices.Clone(cached)
			c.mu.RUnlock()
			return out, nil
		}
		c.mu.RUnlock()
	}

	var resp apiTopTracksResponse
	path := fmt.Sprintf("/v1/me/top/tracks?time_range=%s&limit=30", url.QueryEscape(tr))
	if err := c.doAPIJSON(ctx, path, &resp); err != nil {
		return nil, err
	}

	items := make([]Item, 0, len(resp.Items))
	for _, track := range resp.Items {
		if track == nil || strings.TrimSpace(track.URI) == "" {
			continue
		}
		items = append(items, mapTrack(*track))
	}

	c.mu.Lock()
	c.topTracksCache[tr] = slices.Clone(items)
	c.topTracksAt[tr] = time.Now()
	c.mu.Unlock()

	return items, nil
}

// ListPlaylistTracks returns up to 100 tracks inside the specified Spotify playlist.
func (c *Client) ListPlaylistTracks(ctx context.Context, playlistID string) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	cleanID := strings.TrimSpace(playlistID)
	if !spotifyLibraryIDRegexp.MatchString(cleanID) {
		return nil, fmt.Errorf("%w: invalid spotify playlist id", ErrInvalidArgument)
	}

	const pageSize = 50
	const maxItems = 100

	endpointFmt := "/v1/playlists/%s/items?limit=%d&offset=%d"
	var items []Item
	offset := 0
	for offset < maxItems {
		path := fmt.Sprintf(endpointFmt, cleanID, pageSize, offset)
		var resp apiPlaylistItemsPage
		err := c.doAPIJSON(ctx, path, &resp)
		if err != nil && offset == 0 {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				endpointFmt = "/v1/playlists/%s/tracks?limit=%d&offset=%d"
				path = fmt.Sprintf(endpointFmt, cleanID, pageSize, offset)
				err = c.doAPIJSON(ctx, path, &resp)
			}
		}
		if err != nil {
			if offset == 0 {
				return nil, err
			}
			break
		}
		for _, entry := range resp.Items {
			if entry == nil {
				continue
			}
			t := entry.Item
			if t == nil {
				t = entry.Track
			}
			if t == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(t.URI)), "spotify:track:") {
				continue
			}
			items = append(items, mapTrack(*t))
			if len(items) >= maxItems {
				break
			}
		}
		if len(resp.Items) == 0 || resp.Next == "" || len(items) >= maxItems {
			break
		}
		offset += len(resp.Items)
	}

	return items, nil
}

// ListAlbumTracks returns up to 100 tracks inside the specified Spotify album.
func (c *Client) ListAlbumTracks(ctx context.Context, albumID string) ([]Item, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	cleanID := strings.TrimSpace(albumID)
	if !spotifyLibraryIDRegexp.MatchString(cleanID) {
		return nil, fmt.Errorf("%w: invalid spotify album id", ErrInvalidArgument)
	}

	var album apiAlbumDetail
	if err := c.doAPIJSON(ctx, "/v1/albums/"+cleanID, &album); err != nil {
		return nil, err
	}

	parentAlbum := &apiAlbum{
		ID:     cleanID,
		Name:   album.Name,
		Images: album.Images,
	}

	const maxItems = 100
	var items []Item
	var next string
	offset := 0
	if album.Tracks != nil {
		for _, tr := range album.Tracks.Items {
			if tr == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(tr.URI)), "spotify:track:") {
				continue
			}
			if tr.Album == nil {
				trCopy := *tr
				trCopy.Album = parentAlbum
				items = append(items, mapTrack(trCopy))
			} else {
				items = append(items, mapTrack(*tr))
			}
			if len(items) >= maxItems {
				break
			}
		}
		next = album.Tracks.Next
		offset = len(album.Tracks.Items)
	}

	for next != "" && len(items) < maxItems {
		path := fmt.Sprintf("/v1/albums/%s/tracks?limit=50&offset=%d", cleanID, offset)
		var page apiAlbumTracksPage
		if err := c.doAPIJSON(ctx, path, &page); err != nil {
			break
		}
		for _, tr := range page.Items {
			if tr == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(tr.URI)), "spotify:track:") {
				continue
			}
			if tr.Album == nil {
				trCopy := *tr
				trCopy.Album = parentAlbum
				items = append(items, mapTrack(trCopy))
			} else {
				items = append(items, mapTrack(*tr))
			}
			if len(items) >= maxItems {
				break
			}
		}
		if len(page.Items) == 0 || page.Next == "" {
			break
		}
		next = page.Next
		offset += len(page.Items)
	}

	return items, nil
}

// NormalizeLibraryURI parses and normalizes a Spotify URI or open.spotify.com URL for library endpoints.
func NormalizeLibraryURI(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: spotify uri is required", ErrInvalidArgument)
	}

	if strings.HasPrefix(strings.ToLower(trimmed), "spotify:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) == 3 {
			return validateLibraryRef(parts[1], parts[2])
		}
		if len(parts) == 5 && strings.EqualFold(parts[1], "user") && strings.EqualFold(parts[3], "playlist") {
			return validateLibraryRef("playlist", parts[4])
		}
		return "", fmt.Errorf("%w: unsupported spotify uri format", ErrInvalidArgument)
	}

	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Host, "open.spotify.com") || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%w: unsupported spotify uri format", ErrInvalidArgument)
	}

	path := strings.Trim(u.Path, "/")
	if path == "" {
		return "", fmt.Errorf("%w: missing spotify resource path", ErrInvalidArgument)
	}
	segments := strings.Split(path, "/")
	if len(segments) > 0 && strings.HasPrefix(strings.ToLower(segments[0]), "intl-") {
		segments = segments[1:]
	}
	if len(segments) >= 4 && strings.EqualFold(segments[0], "user") && strings.EqualFold(segments[2], "playlist") {
		return validateLibraryRef("playlist", segments[3])
	}
	if len(segments) < 2 {
		return "", fmt.Errorf("%w: missing spotify resource id", ErrInvalidArgument)
	}
	return validateLibraryRef(segments[0], segments[1])
}

func validateLibraryRef(kind, id string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	cleanID := strings.TrimSpace(id)
	switch k {
	case "track", "album", "playlist", "artist", "episode", "show", "audiobook":
	default:
		return "", fmt.Errorf("%w: unsupported spotify library resource type %q", ErrInvalidArgument, kind)
	}
	if !spotifyLibraryIDRegexp.MatchString(cleanID) {
		return "", fmt.Errorf("%w: invalid spotify resource id", ErrInvalidArgument)
	}
	return "spotify:" + k + ":" + cleanID, nil
}

func normalizeLibraryURIs(rawURIs []string) ([]string, error) {
	if len(rawURIs) == 0 {
		return nil, fmt.Errorf("%w: at least one spotify uri is required", ErrInvalidArgument)
	}
	out := make([]string, 0, len(rawURIs))
	seen := make(map[string]struct{}, len(rawURIs))
	for _, raw := range rawURIs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		norm, err := NormalizeLibraryURI(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: at least one spotify uri is required", ErrInvalidArgument)
	}
	if len(out) > maxLibraryURIs {
		return nil, fmt.Errorf("%w: at most %d uris may be requested at once", ErrInvalidArgument, maxLibraryURIs)
	}
	return out, nil
}

// SaveToLibrary saves one or more Spotify items (tracks, albums, playlists, etc.) to the user's library.
func (c *Client) SaveToLibrary(ctx context.Context, uris []string) ([]string, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	normalized, err := normalizeLibraryURIs(uris)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("uris", strings.Join(normalized, ","))
	if err := c.doAPIRequest(ctx, http.MethodPut, "/v1/me/library?"+params.Encode(), nil); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.invalidateLibraryCachesLocked()
	c.mu.Unlock()
	return normalized, nil
}

// RemoveFromLibrary removes one or more Spotify items from the user's library.
func (c *Client) RemoveFromLibrary(ctx context.Context, uris []string) ([]string, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	normalized, err := normalizeLibraryURIs(uris)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("uris", strings.Join(normalized, ","))
	if err := c.doAPIRequest(ctx, http.MethodDelete, "/v1/me/library?"+params.Encode(), nil); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.invalidateLibraryCachesLocked()
	c.mu.Unlock()
	return normalized, nil
}

// CheckLibrary reports which of the given Spotify URIs are currently saved in the user's library.
func (c *Client) CheckLibrary(ctx context.Context, uris []string) (map[string]bool, error) {
	if c.cfg.ClientID == "" {
		return nil, ErrNotConfigured
	}
	normalized, err := normalizeLibraryURIs(uris)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("uris", strings.Join(normalized, ","))
	var flags []bool
	if err := c.doAPIRequest(ctx, http.MethodGet, "/v1/me/library/contains?"+params.Encode(), &flags); err != nil {
		return nil, err
	}
	result := make(map[string]bool, len(normalized))
	for i, uri := range normalized {
		if i < len(flags) {
			result[uri] = flags[i]
		}
	}
	return result, nil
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
	return c.doAPIRequest(ctx, http.MethodGet, path, dst)
}

func (c *Client) doAPIRequest(ctx context.Context, method, path string, dst any) error {
	token, err := c.ensureAccessToken(ctx, false)
	if err != nil {
		return err
	}

	status, body, retryAfter, err := c.doWithBearer(ctx, method, path, token)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		token, err = c.ensureAccessToken(ctx, true)
		if err != nil {
			return err
		}
		status, body, retryAfter, err = c.doWithBearer(ctx, method, path, token)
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

func (c *Client) doWithBearer(ctx context.Context, method, path, token string) (int, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.APIBaseURL+path, nil)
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
	oldScope := c.scope
	if s := strings.TrimSpace(respTok.Scope); s != "" {
		c.scope = s
	}
	c.expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	newRT := c.refreshToken
	userName := c.userName
	newScope := c.scope
	rotated := respTok.RefreshToken != "" && respTok.RefreshToken != rt
	scopeChanged := newScope != "" && newScope != oldScope
	c.mu.Unlock()

	if (rotated || scopeChanged) && c.cfg.TokenFile != "" && newRT != "" {
		if err := saveTokenFile(c.cfg.TokenFile, persistedToken{RefreshToken: newRT, UserName: userName, Scope: newScope}); err != nil {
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
	Scope            string `json:"scope"`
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
	c.scope = ""
	c.tokenPersisted = false
	c.localRecent = nil
	c.recentMetaCache = make(map[string]cachedItemMeta)
	c.invalidateLibraryCachesLocked()
	c.mu.Unlock()
	c.removeRecentFile()
}

func (c *Client) invalidateLibraryCachesLocked() {
	c.playlistCache = nil
	c.playlistAt = time.Time{}
	c.savedTracksCache = nil
	c.savedTracksAt = time.Time{}
	c.savedAlbumsCache = nil
	c.savedAlbumsAt = time.Time{}
	c.recentCache = nil
	c.recentAt = time.Time{}
	c.topTracksCache = make(map[string][]Item)
	c.topTracksAt = make(map[string]time.Time)
}

func hasAllScopes(scope string, required []string) bool {
	if strings.TrimSpace(scope) == "" {
		return false
	}
	have := make(map[string]struct{})
	for _, s := range strings.Fields(scope) {
		have[s] = struct{}{}
	}
	for _, req := range required {
		if _, ok := have[req]; !ok {
			return false
		}
	}
	return true
}

func hasLibraryScopes(scope string) bool {
	return hasAllScopes(scope, []string{
		"user-library-read",
		"user-library-modify",
		"playlist-modify-public",
		"playlist-modify-private",
	})
}

func hasHistoryScopes(scope string) bool {
	return hasAllScopes(scope, []string{
		"user-read-recently-played",
		"user-read-currently-playing",
		"user-top-read",
	})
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
	ID         string      `json:"id"`
	URI        string      `json:"uri"`
	Name       string      `json:"name"`
	Artists    []apiArtist `json:"artists"`
	Album      *apiAlbum   `json:"album"`
	DurationMS int         `json:"duration_ms"`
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

type apiSavedTrackPage struct {
	Items []*struct {
		Track *apiTrack `json:"track"`
	} `json:"items"`
	Next string `json:"next"`
}

type apiSavedAlbumPage struct {
	Items []*struct {
		Album *apiAlbum `json:"album"`
	} `json:"items"`
	Next string `json:"next"`
}

type apiContext struct {
	Type string `json:"type"`
	URI  string `json:"uri"`
	Href string `json:"href"`
}

type apiRecentlyPlayedResponse struct {
	Items []*struct {
		Track    *apiTrack   `json:"track"`
		PlayedAt string      `json:"played_at"`
		Context  *apiContext `json:"context"`
	} `json:"items"`
}

type apiCurrentlyPlayingResponse struct {
	Timestamp int64       `json:"timestamp"`
	IsPlaying bool        `json:"is_playing"`
	Context   *apiContext `json:"context"`
	Item      *apiTrack   `json:"item"`
}

type apiTopTracksResponse struct {
	Items []*apiTrack `json:"items"`
}

type apiPlaylistItemsPage struct {
	Items []*struct {
		Item  *apiTrack `json:"item"`
		Track *apiTrack `json:"track"`
	} `json:"items"`
	Next string `json:"next"`
}

type apiAlbumTracksPage struct {
	Items []*apiTrack `json:"items"`
	Next  string      `json:"next"`
}

type apiAlbumDetail struct {
	Name   string              `json:"name"`
	Images []apiImage          `json:"images"`
	Tracks *apiAlbumTracksPage `json:"tracks"`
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
		ID:         tr.ID,
		Type:       "track",
		URI:        tr.URI,
		Name:       tr.Name,
		Subtitle:   strings.Join(parts, " \u00b7 "),
		ImageURL:   imageURL,
		DurationMS: tr.DurationMS,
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

func deriveRecentFile(tokenFile string) string {
	trimmed := strings.TrimSpace(tokenFile)
	if trimmed == "" {
		return ""
	}
	dir := filepath.Dir(trimmed)
	if strings.HasPrefix(filepath.Base(trimmed), ".") {
		return filepath.Join(dir, ".spotify-recent.json")
	}
	return filepath.Join(dir, "spotify-recent.json")
}

func sanitizeRecentItems(items []Item, limit int) []Item {
	out := make([]Item, 0, min(len(items), limit))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		kind, id, normURI, ok := parseSpotifyContainerRef(it.URI)
		if !ok {
			continue
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			continue
		}
		if _, dup := seen[normURI]; dup {
			continue
		}
		seen[normURI] = struct{}{}
		it.ID = id
		it.Type = kind
		it.URI = normURI
		it.Name = name
		it.Subtitle = strings.TrimSpace(it.Subtitle)
		it.ImageURL = strings.TrimSpace(it.ImageURL)
		it.PlayedAt = strings.TrimSpace(it.PlayedAt)
		out = append(out, it)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func loadRecentFile(path string) ([]Item, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parsed persistedRecent
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	return parsed.Items, nil
}

func saveRecentFile(path string, items []Item) error {
	return saveJSONFile(path, persistedRecent{Items: items})
}

func (c *Client) persistLocalRecent() {
	c.recentPersistMu.Lock()
	defer c.recentPersistMu.Unlock()

	c.mu.RLock()
	path := c.cfg.RecentFile
	snapshot := slices.Clone(c.localRecent)
	c.mu.RUnlock()

	if path == "" {
		return
	}
	if err := saveRecentFile(path, snapshot); err != nil {
		c.logger.Warn("failed to persist spotify recently played", "path", path, "error", err)
	}
}

func (c *Client) removeRecentFile() {
	c.recentPersistMu.Lock()
	defer c.recentPersistMu.Unlock()

	path := c.cfg.RecentFile
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.logger.Warn("failed to remove spotify recent file", "path", path, "error", err)
	}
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
	return saveJSONFile(path, tok)
}

func saveJSONFile(path string, v any) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".spotify-*.tmp")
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
