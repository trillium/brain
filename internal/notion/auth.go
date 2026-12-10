package notion

import (
	"context"
	"os"
	"strings"

	"github.com/steveyegge/beads/internal/config"
)

const configKeyToken = "notion.token"

type AuthSource string

const (
	AuthSourceConfigToken AuthSource = "config_token"
	AuthSourceEnv         AuthSource = "env"
)

type ResolvedAuth struct {
	Token  string
	Source AuthSource
	// DatabaseCopy reports that the beads database still holds a notion.token,
	// as bd stored it before the key moved to config.yaml. That copy is never
	// used as the token.
	DatabaseCopy bool
}

// ConfigReader reads a Notion configuration value.
type ConfigReader interface {
	GetConfig(ctx context.Context, key string) (string, error)
}

// ResolveAuth resolves the Notion token from config.yaml, then NOTION_TOKEN.
//
// notion.token is a YAML-only secret (config.YamlOnlyKeys): the beads database
// is pushed to Dolt remotes, so the token is never read from it. reader is
// consulted only to notice a copy an older bd left there, so the caller can
// tell the user to delete it. The result is nil when there is neither a token
// nor a database copy.
func ResolveAuth(ctx context.Context, reader ConfigReader) (*ResolvedAuth, error) {
	auth := &ResolvedAuth{}
	if token := strings.TrimSpace(config.GetString(configKeyToken)); token != "" {
		auth.Token, auth.Source = token, AuthSourceConfigToken
	} else if token := strings.TrimSpace(os.Getenv("NOTION_TOKEN")); token != "" {
		auth.Token, auth.Source = token, AuthSourceEnv
	}
	if reader != nil {
		if stored, err := reader.GetConfig(ctx, configKeyToken); err == nil && strings.TrimSpace(stored) != "" {
			auth.DatabaseCopy = true
		}
	}
	if auth.Token == "" && !auth.DatabaseCopy {
		return nil, nil
	}
	return auth, nil
}
