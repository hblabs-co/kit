package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Pull request states of PullSummary.State.
const (
	PullOpen   = "open"
	PullClosed = "closed"
	PullMerged = "merged"
)

// Review decisions of PullSummary.ReviewDecision; empty when the repository
// asks for no review and nobody gave one.
const (
	DecisionApproved         = "approved"
	DecisionChangesRequested = "changes_requested"
	DecisionReviewRequired   = "review_required"
)

// Values of PullSummary.Mergeable.
const (
	MergeableYes      = "mergeable"
	MergeableConflict = "conflicting"
	MergeableUnknown  = "unknown" // GitHub has not computed it yet
)

// Values of PullSummary.Checks; empty when the head commit has no checks.
const (
	ChecksSuccess = "success"
	ChecksFailure = "failure"
	ChecksPending = "pending"
)

// MaxSearch is the most pull requests one SearchPullRequests call returns.
const MaxSearch = 100

// Person is somebody on a pull request. Login is empty for a commit author
// GitHub could not match to an account; Name and Email are empty when the
// host does not show them.
type Person struct {
	Login     string
	Name      string
	Email     string
	AvatarURL string
}

// PullReview is the latest review of one person on a pull request.
type PullReview struct {
	Person
	State string // approved | changes_requested | commented | dismissed | pending
}

// PullSummary is a pull request as a list shows it.
type PullSummary struct {
	Owner, Repo string
	Number      int
	Title       string
	URL         string
	State       string // PullOpen | PullClosed | PullMerged
	Draft       bool
	Mergeable   string
	// ReviewDecision is what the branch rules make of the reviews.
	ReviewDecision string
	Checks         string
	HeadSHA        string
	BaseRef        string
	Additions      int
	Deletions      int
	ChangedFiles   int
	Comments       int
	CreatedAt      time.Time
	UpdatedAt      time.Time
	MergedAt       time.Time // zero unless merged
	ClosedAt       time.Time // zero while open
	Author         Person
	Reviews        []PullReview // latest review per person
	// CommitAuthors are the distinct authors of the first commits, the pull
	// request's author included when they committed.
	CommitAuthors []Person
	HeadRef       string // the branch the pull request comes from
	Labels        []Label
	// Issues are the issues the pull request closes when it is merged.
	Issues    []LinkedIssue
	Assignees []Person
	// RequestedReviewers have been asked and have not reviewed yet. A team
	// has only a Name.
	RequestedReviewers []Person
}

// Label is a label of a pull request. Color is six hex digits without "#".
type Label struct {
	Name  string
	Color string
}

// LinkedIssue is an issue a pull request closes.
type LinkedIssue struct {
	Number int
	Title  string
	URL    string
	State  string // open | closed
}

// PullSearch is the answer of SearchPulls.
type PullSearch struct {
	Items []PullSummary
	// Total is how many pull requests match in all; Items holds at most the
	// limit that was asked for.
	Total int
}

const searchQuery = `query($q: String!, $n: Int!) {
  search(query: $q, type: ISSUE, first: $n) {
    issueCount
    nodes {
      ... on PullRequest {
        number title url state isDraft mergeable reviewDecision
        headRefOid headRefName baseRefName additions deletions changedFiles
        createdAt updatedAt mergedAt closedAt
        comments { totalCount }
        repository { name owner { login } }
        author { login avatarUrl ... on User { name email } }
        latestReviews(first: 20) { nodes { state author { login avatarUrl ... on User { name email } } } }
        commits(first: 30) { nodes { commit { author { name email avatarUrl user { login } } } } }
        last: commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
        labels(first: 20) { nodes { name color } }
        closingIssuesReferences(first: 10) { nodes { number title url state } }
        assignees(first: 10) { nodes { login avatarUrl name email } }
        reviewRequests(first: 10) { nodes { requestedReviewer { ... on User { login avatarUrl name email } ... on Team { teamName: name } } } }
      }
    }
  }
}`

type gqlActor struct {
	Login     string `json:"login"`
	AvatarURL string `json:"avatarUrl"`
	Name      string `json:"name"`
	Email     string `json:"email"`
}

func (a gqlActor) person() Person {
	return Person{Login: a.Login, Name: a.Name, Email: a.Email, AvatarURL: a.AvatarURL}
}

type gqlPull struct {
	Number         int        `json:"number"`
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	State          string     `json:"state"`
	IsDraft        bool       `json:"isDraft"`
	Mergeable      string     `json:"mergeable"`
	ReviewDecision string     `json:"reviewDecision"`
	HeadRefOid     string     `json:"headRefOid"`
	HeadRefName    string     `json:"headRefName"`
	BaseRefName    string     `json:"baseRefName"`
	Additions      int        `json:"additions"`
	Deletions      int        `json:"deletions"`
	ChangedFiles   int        `json:"changedFiles"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	MergedAt       *time.Time `json:"mergedAt"`
	ClosedAt       *time.Time `json:"closedAt"`
	Comments       struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
	Author        *gqlActor `json:"author"`
	LatestReviews struct {
		Nodes []struct {
			State  string    `json:"state"`
			Author *gqlActor `json:"author"`
		} `json:"nodes"`
	} `json:"latestReviews"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				Author *struct {
					Name      string `json:"name"`
					Email     string `json:"email"`
					AvatarURL string `json:"avatarUrl"`
					User      *struct {
						Login string `json:"login"`
					} `json:"user"`
				} `json:"author"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	Last struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"last"`
	Labels struct {
		Nodes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	ClosingIssues struct {
		Nodes []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			URL    string `json:"url"`
			State  string `json:"state"`
		} `json:"nodes"`
	} `json:"closingIssuesReferences"`
	Assignees struct {
		Nodes []gqlActor `json:"nodes"`
	} `json:"assignees"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *struct {
				gqlActor
				TeamName string `json:"teamName"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
}

func (p gqlPull) summary() PullSummary {
	s := PullSummary{
		Owner: p.Repository.Owner.Login, Repo: p.Repository.Name, Number: p.Number, Title: p.Title,
		URL: p.URL, State: strings.ToLower(p.State), Draft: p.IsDraft,
		Mergeable: strings.ToLower(p.Mergeable), ReviewDecision: strings.ToLower(p.ReviewDecision),
		HeadSHA: p.HeadRefOid, HeadRef: p.HeadRefName, BaseRef: p.BaseRefName,
		Additions: p.Additions, Deletions: p.Deletions, ChangedFiles: p.ChangedFiles,
		Comments: p.Comments.TotalCount, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if p.MergedAt != nil {
		s.MergedAt = *p.MergedAt
	}
	if p.ClosedAt != nil {
		s.ClosedAt = *p.ClosedAt
	}
	if p.Author != nil {
		s.Author = p.Author.person()
	}
	for _, r := range p.LatestReviews.Nodes {
		if r.Author == nil {
			continue
		}
		s.Reviews = append(s.Reviews, PullReview{Person: r.Author.person(), State: strings.ToLower(r.State)})
	}
	seen := map[string]bool{}
	for _, n := range p.Commits.Nodes {
		a := n.Commit.Author
		if a == nil {
			continue
		}
		who := Person{Name: a.Name, Email: a.Email, AvatarURL: a.AvatarURL}
		if a.User != nil {
			who.Login = a.User.Login
		}
		key := who.Login
		if key == "" {
			key = strings.ToLower(who.Email) + "\x00" + who.Name
		}
		if key == "\x00" || seen[key] {
			continue
		}
		seen[key] = true
		s.CommitAuthors = append(s.CommitAuthors, who)
	}
	for _, l := range p.Labels.Nodes {
		if l.Name != "" {
			s.Labels = append(s.Labels, Label{Name: l.Name, Color: strings.TrimPrefix(l.Color, "#")})
		}
	}
	for _, i := range p.ClosingIssues.Nodes {
		if i.Number != 0 {
			s.Issues = append(s.Issues, LinkedIssue{Number: i.Number, Title: i.Title, URL: i.URL, State: strings.ToLower(i.State)})
		}
	}
	for _, a := range p.Assignees.Nodes {
		if a.Login != "" {
			s.Assignees = append(s.Assignees, a.person())
		}
	}
	for _, r := range p.ReviewRequests.Nodes {
		switch who := r.RequestedReviewer; {
		case who == nil: // a reviewer the token may not see
		case who.Login != "":
			s.RequestedReviewers = append(s.RequestedReviewers, who.person())
		case who.TeamName != "":
			s.RequestedReviewers = append(s.RequestedReviewers, Person{Name: who.TeamName})
		}
	}
	if len(p.Last.Nodes) > 0 && p.Last.Nodes[0].Commit.StatusCheckRollup != nil {
		switch p.Last.Nodes[0].Commit.StatusCheckRollup.State {
		case "SUCCESS":
			s.Checks = ChecksSuccess
		case "FAILURE", "ERROR":
			s.Checks = ChecksFailure
		default:
			s.Checks = ChecksPending
		}
	}
	return s
}

// graphqlURL is the GraphQL endpoint next to a REST base: <base>/graphql,
// and /api/graphql on a GitHub Enterprise Server whose REST base is /api/v3.
func graphqlURL(base string) string {
	if strings.HasSuffix(base, "/api/v3") {
		return strings.TrimSuffix(base, "/v3") + "/graphql"
	}
	return base + "/graphql"
}

// SearchPulls runs a pull request search ("repo:acme/app
// sort:updated-desc", "org:acme updated:>=2026-01-31"; "is:pr" is added) and
// returns at most limit results (1..MaxSearch) in the order of the search,
// with what a list needs: state, review decision, conflicts, checks and the
// people involved, and how many match in all. It is one GraphQL request.
func (c *Client) SearchPulls(ctx context.Context, host, token, query string, limit int) (PullSearch, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return PullSearch{}, errors.New("github: empty search")
	}
	if limit < 1 || limit > MaxSearch {
		limit = MaxSearch
	}
	in := map[string]any{"query": searchQuery, "variables": map[string]any{"q": "is:pr " + query, "n": limit}}
	var out struct {
		Data struct {
			Search struct {
				IssueCount int       `json:"issueCount"`
				Nodes      []gqlPull `json:"nodes"`
			} `json:"search"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"errors"`
	}
	if _, err := c.doURL(ctx, http.MethodPost, graphqlURL(c.base(host)), token, in, &out); err != nil {
		return PullSearch{}, err
	}
	pulls := make([]PullSummary, 0, len(out.Data.Search.Nodes))
	for _, n := range out.Data.Search.Nodes {
		if n.Number == 0 { // an empty node: not a pull request, or not readable
			continue
		}
		pulls = append(pulls, n.summary())
	}
	// GraphQL answers 200 with errors. Partial data (one repository the token
	// cannot read) is still an answer; no data at all is a failure.
	if len(out.Errors) > 0 && len(pulls) == 0 {
		e := &Error{Status: http.StatusUnprocessableEntity, Message: truncate(out.Errors[0].Message, maxMessage)}
		switch out.Errors[0].Type {
		case "RATE_LIMITED":
			e.Status, e.RateLimited = http.StatusTooManyRequests, true
		case "FORBIDDEN", "INSUFFICIENT_SCOPES":
			e.Status = http.StatusForbidden
		}
		return PullSearch{}, e
	}
	total := out.Data.Search.IssueCount
	if total < len(pulls) {
		total = len(pulls)
	}
	return PullSearch{Items: pulls, Total: total}, nil
}

// SearchPullRequests is SearchPulls without the total.
func (c *Client) SearchPullRequests(ctx context.Context, host, token, query string, limit int) ([]PullSummary, error) {
	found, err := c.SearchPulls(ctx, host, token, query, limit)
	if err != nil {
		return nil, err
	}
	return found.Items, nil
}
