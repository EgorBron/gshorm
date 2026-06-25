package gshorm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

// ────────────────────────────────────────────────────────────────────────────
// Service-account auth (server-side / CI)
// ────────────────────────────────────────────────────────────────────────────

// NewWithServiceAccount creates a DB authenticated via a service-account JSON
// key file (the downloaded credentials JSON from the Google Cloud Console).
//
//	db, err := orm.NewWithServiceAccount(ctx, "credentials.json", "SPREADSHEET_ID")
func NewWithServiceAccount(ctx context.Context, keyFile, spreadsheetID string) (*DB, error) {
	svc, err := sheets.NewService(ctx, option.WithAuthCredentialsFile(option.ServiceAccount, keyFile))
	if err != nil {
		return nil, fmt.Errorf("service account: create sheets service: %w", err)
	}
	return New(svc, spreadsheetID), nil
}

// ────────────────────────────────────────────────────────────────────────────
// OAuth2 auth (desktop / user-delegated)
// ────────────────────────────────────────────────────────────────────────────

// OAuthConfig holds the OAuth2 application credentials from the Cloud Console.
type OAuthConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string // typically "urn:ietf:wg:oauth:2.0:oob" for CLI
	TokenFile    string // where to persist the token for reuse
}

// NewWithOAuth creates a DB using a persisted user OAuth token.
// On the first run (no TokenFile yet) it prints an authorisation URL; the
// caller pastes the code and the token is saved for subsequent runs.
func NewWithOAuth(ctx context.Context, cfg OAuthConfig, spreadsheetID string) (*DB, error) {
	oauthCfg := &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURL,
		Scopes:       []string{sheets.SpreadsheetsScope},
		Endpoint:     google.Endpoint,
	}

	tok, err := loadToken(cfg.TokenFile)
	if err != nil {
		// First-run: get a new token interactively.
		tok, err = obtainToken(ctx, oauthCfg)
		if err != nil {
			return nil, err
		}
		if saveErr := saveToken(cfg.TokenFile, tok); saveErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not save token: %v\n", saveErr)
		}
	}

	ts := oauthCfg.TokenSource(ctx, tok)
	svc, err := sheets.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, fmt.Errorf("oauth: create sheets service: %w", err)
	}
	return New(svc, spreadsheetID), nil
}

func loadToken(path string) (*oauth2.Token, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var tok oauth2.Token
	if err := json.NewDecoder(f).Decode(&tok); err != nil {
		return nil, err
	}
	return &tok, nil
}

func saveToken(path string, tok *oauth2.Token) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(tok)
}

func obtainToken(ctx context.Context, cfg *oauth2.Config) (*oauth2.Token, error) {
	url := cfg.AuthCodeURL("state-token", oauth2.AccessTypeOffline)
	fmt.Printf("Visit the following URL in your browser:\n\n  %s\n\nEnter the authorisation code: ", url)
	var code string
	if _, err := fmt.Scan(&code); err != nil {
		return nil, fmt.Errorf("oauth: read code: %w", err)
	}
	return cfg.Exchange(ctx, code)
}
