package auth

import "strings"

type SuccessPageConfig struct {
	Rules   []SuccessPageRule   `yaml:"rules,omitempty" json:"rules,omitempty"`
	Default *SuccessPageDisplay `yaml:"default,omitempty" json:"default,omitempty"`
}

type SuccessPageRule struct {
	Match              SuccessPageMatch `yaml:"match" json:"match"`
	SuccessPageDisplay `yaml:",inline"`
}

// SuccessPageMatch defines the conditions under which a rule applies.
// All specified fields must match (AND logic).
type SuccessPageMatch struct {
	Orgs  []string `yaml:"orgs,omitempty" json:"orgs,omitempty"`
	Users []string `yaml:"users,omitempty" json:"users,omitempty"`
}

type SuccessPageDisplay struct {
	Tagline string            `yaml:"tagline,omitempty" json:"tagline,omitempty"`
	Media   *SuccessPageMedia `yaml:"media,omitempty" json:"media,omitempty"`
}

type SuccessPageMedia struct {
	Type           string `yaml:"type" json:"type"`
	URL            string `yaml:"url,omitempty" json:"url,omitempty"`
	ASCIIArtBase64 string `yaml:"ascii_art_base64,omitempty" json:"ascii_art_base64,omitempty"`
}

func (c *SuccessPageConfig) Resolve(login string, orgs []string) SuccessPageDisplay {
	if c == nil {
		return SuccessPageDisplay{}
	}

	lowerLogin := strings.ToLower(login)

	for _, rule := range c.Rules {
		if rule.matches(lowerLogin, orgs) {
			return rule.SuccessPageDisplay
		}
	}

	if c.Default != nil {
		return *c.Default
	}

	return SuccessPageDisplay{}
}

func (r *SuccessPageRule) matches(lowerLogin string, orgs []string) bool {
	if len(r.Match.Orgs) > 0 && !matchesAnyOrg(orgs, r.Match.Orgs) {
		return false
	}

	if len(r.Match.Users) > 0 && !containsLower(r.Match.Users, lowerLogin) {
		return false
	}

	return true
}

func matchesAnyOrg(userOrgs, targetOrgs []string) bool {
	for _, target := range targetOrgs {
		lower := strings.ToLower(target)

		for _, org := range userOrgs {
			if strings.ToLower(org) == lower {
				return true
			}
		}
	}

	return false
}

func containsLower(haystack []string, needle string) bool {
	for _, s := range haystack {
		if strings.ToLower(s) == needle {
			return true
		}
	}

	return false
}
