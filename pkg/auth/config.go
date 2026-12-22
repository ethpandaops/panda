package auth

import "time"

type Config struct {
	Enabled         bool               `yaml:"enabled"`
	IssuerURL       string             `yaml:"issuer_url,omitempty"`
	GitHub          *GitHubConfig      `yaml:"github,omitempty"`
	AllowedOrgs     []string           `yaml:"allowed_orgs,omitempty"`
	Tokens          TokensConfig       `yaml:"tokens"`
	AccessTokenTTL  time.Duration      `yaml:"access_token_ttl,omitempty"`
	RefreshTokenTTL time.Duration      `yaml:"refresh_token_ttl,omitempty"`
	SuccessPage     *SuccessPageConfig `yaml:"success_page,omitempty"`
}

type GitHubConfig struct {
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
}

type TokensConfig struct {
	SecretKey string `yaml:"secret_key"`
}
