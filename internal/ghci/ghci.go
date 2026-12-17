// Package ghci is hac's only GitHub API client: it upserts the plan comment on a pull request
// (CI design §4.3).
package ghci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ErrForbidden means the token may not write comments (a fork PR's read-only token).
var ErrForbidden = errors.New("forbidden")

// BotLogin is the author of comments made with the workflow's GITHUB_TOKEN.
const BotLogin = "github-actions[bot]"

// Client talks to the GitHub REST API of one repository.
type Client struct {
	API, Repo, Token string
	HTTP             *http.Client
}

// FromEnv builds a client from the GitHub Actions environment; the PR number is 0 when the
// event is not a pull request.
func FromEnv(getenv func(string) string) (*Client, int, error) {
	c := &Client{API: getenv("GITHUB_API_URL"), Repo: getenv("GITHUB_REPOSITORY"), Token: getenv("GITHUB_TOKEN"),
		HTTP: &http.Client{Timeout: 30 * time.Second}}
	if c.API == "" {
		c.API = "https://api.github.com"
	}
	if c.Repo == "" || c.Token == "" {
		return nil, 0, fmt.Errorf("GITHUB_REPOSITORY and GITHUB_TOKEN must be set")
	}
	var ev struct {
		PullRequest struct {
			Number int `json:"number"`
		} `json:"pull_request"`
	}
	if p := getenv("GITHUB_EVENT_PATH"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(b, &ev); err != nil {
			return nil, 0, fmt.Errorf("GITHUB_EVENT_PATH: %w", err)
		}
	}
	return c, ev.PullRequest.Number, nil
}

type ghComment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
}

func (c *Client) do(ctx context.Context, method, url string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.API, "/")+url, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound && method != http.MethodGet {
		return fmt.Errorf("%s %s: %w (%s)", method, url, ErrForbidden, resp.Status)
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, bytes.TrimSpace(msg))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// UpsertComment updates hac's own comment on pr (the bot's comment whose body starts with
// marker) or, when create is set, adds a new one.
func (c *Client) UpsertComment(ctx context.Context, pr int, marker, body string, create bool) error {
	var own int64
	for page := 1; own == 0; page++ {
		var cs []ghComment
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", c.Repo, pr, page), nil, &cs); err != nil {
			return err
		}
		for _, cm := range cs {
			if cm.User.Login == BotLogin && strings.HasPrefix(cm.Body, marker) {
				own = cm.ID
			}
		}
		if len(cs) < 100 {
			break
		}
	}
	switch {
	case own != 0:
		return c.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/comments/%d", c.Repo, own), map[string]string{"body": body}, nil)
	case create:
		return c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", c.Repo, pr), map[string]string{"body": body}, nil)
	}
	return nil
}
