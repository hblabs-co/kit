package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// MaxRepositories caps Repositories: three pages of the API.
const MaxRepositories = 300

// Repository is one repository a token reaches.
type Repository struct {
	Owner, Name string
	Private     bool
	Archived    bool
	PushedAt    time.Time // zero when the host does not say
}

// FullName is "owner/name".
func (r Repository) FullName() string { return r.Owner + "/" + r.Name }

// Repositories lists what a token reaches, most recently pushed first: for
// a fine-grained token the repositories it was granted, for a classic one
// every repository of its account (own, as collaborator, through an
// organisation). limit is capped at MaxRepositories; 0 means that cap.
func (c *Client) Repositories(ctx context.Context, host, token string, limit int) ([]Repository, error) {
	if limit <= 0 || limit > MaxRepositories {
		limit = MaxRepositories
	}
	const perPage = 100
	out := []Repository{}
	seen := map[string]bool{}
	for page := 1; len(out) < limit; page++ {
		var rows []struct {
			Name     string `json:"name"`
			Private  bool   `json:"private"`
			Archived bool   `json:"archived"`
			PushedAt string `json:"pushed_at"`
			Owner    struct {
				Login string `json:"login"`
			} `json:"owner"`
		}
		path := fmt.Sprintf("/user/repos?sort=pushed&direction=desc&per_page=%d&page=%d", perPage, page)
		if _, err := c.do(ctx, http.MethodGet, host, token, path, nil, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			key := strings.ToLower(r.Owner.Login + "/" + r.Name)
			if r.Owner.Login == "" || r.Name == "" || seen[key] {
				continue // a repository pushed between two pages shows up twice
			}
			seen[key] = true
			repo := Repository{Owner: r.Owner.Login, Name: r.Name, Private: r.Private, Archived: r.Archived}
			if t, err := time.Parse(time.RFC3339, r.PushedAt); err == nil {
				repo.PushedAt = t.UTC()
			}
			if out = append(out, repo); len(out) == limit {
				break
			}
		}
		if len(rows) < perPage {
			break
		}
	}
	return out, nil
}
