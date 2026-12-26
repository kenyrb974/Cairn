package settings

import (
	"context"
	"regexp"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
)

// KeyGitHub holds a GitHub token, to read catalogues and releases of private
// repositories. Cairn only sends it to GitHub, and only when a person asks for
// an extension.
const KeyGitHub = "github"

var ErrGitHubToken = UserError("Ce n'est pas un jeton GitHub : il commence par github_pat_ ou ghp_.")

var githubTokenRE = regexp.MustCompile(`^(github_pat_|ghp_|gho_|ghs_|ghu_)[A-Za-z0-9_]{20,300}$`)

func (m *Manager) readGitHub(st *State, v store.Setting) error {
	st.GitHubMeta = v
	sec, err := m.open(v)
	st.GitHubToken = sec["token"]
	return err
}

// GitHubToken reads the token alone, "" without one: a command needs nothing
// else of the settings.
func (m *Manager) GitHubToken(ctx context.Context) (string, error) {
	list, err := m.Store.Settings(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range list {
		if v.Key == KeyGitHub {
			sec, err := m.open(v)
			return sec["token"], err
		}
	}
	return "", nil
}

// SaveGitHub replaces the token.
func (m *Manager) SaveGitHub(ctx context.Context, token string, version int, by string) error {
	token = strings.TrimSpace(token)
	if !githubTokenRE.MatchString(token) {
		return ErrGitHubToken
	}
	return m.save(ctx, KeyGitHub, struct{}{}, secrets{"token": token}, version, by)
}
