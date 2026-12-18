package github

type GitHubUser struct {
	ID int64 `json:"id"`

	Login string `json:"login"`

	Name string `json:"name,omitempty"`

	Email string `json:"email,omitempty"`

	AvatarURL string `json:"avatar_url,omitempty"`

	Organizations []string `json:"organizations,omitempty"`
}

func (u *GitHubUser) IsMemberOf(allowedOrgs []string) bool {
	if len(allowedOrgs) == 0 {
		return true
	}

	for _, userOrg := range u.Organizations {
		for _, allowedOrg := range allowedOrgs {
			if userOrg == allowedOrg {
				return true
			}
		}
	}

	return false
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`

	TokenType string `json:"token_type"`

	Scope string `json:"scope"`

	Error string `json:"error,omitempty"`

	ErrorDescription string `json:"error_description,omitempty"`
}

type githubUserResponse struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

type githubOrgResponse struct {
	Login string `json:"login"`
}
