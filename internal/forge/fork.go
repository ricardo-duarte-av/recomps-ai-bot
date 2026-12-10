package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ForkParent returns the repository r was forked from, as the forge reports it,
// or ok false when r isn't a fork (or its forge can't tell: cgit, SourceHut...).
// Hosts of unknown type are probed as Gitea/Forgejo, then GitLab.
func (c *Client) ForkParent(ctx context.Context, r Repo) (parent Repo, ok bool, err error) {
	token := c.hosts[r.Host].Token
	var strategies []func(context.Context, Repo, string) (string, error)
	switch r.Type {
	case GitHub:
		strategies = append(strategies, c.githubParent)
	case GitLab:
		strategies = append(strategies, c.gitlabParent)
	case Gitea, Forgejo:
		strategies = append(strategies, c.giteaParent)
	case Generic:
		return Repo{}, false, nil
	default:
		strategies = append(strategies, c.giteaParent, c.gitlabParent)
	}
	var errs []error
	for _, s := range strategies {
		web, err := s(ctx, r, token)
		if errors.Is(err, errSkip) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if web == "" {
			return Repo{}, false, nil // the forge answered: not a fork
		}
		p, err := c.ParseRepo(web)
		if err != nil {
			return Repo{}, false, fmt.Errorf("unexpected fork parent URL %q", web)
		}
		return p, true, nil
	}
	if len(errs) > 0 {
		return Repo{}, false, errs[0]
	}
	return Repo{}, false, nil
}

func (c *Client) githubParent(ctx context.Context, r Repo, token string) (string, error) {
	api := "https://api.github.com"
	if r.Host != "github.com" {
		api = "https://" + r.Host + "/api/v3"
	}
	headers := map[string]string{"X-GitHub-Api-Version": "2022-11-28"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	var repo struct {
		ID     int64 `json:"id"`
		Parent *struct {
			HTMLURL string `json:"html_url"`
		} `json:"parent"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s", api, url.PathEscape(r.Owner()), url.PathEscape(r.Name()))
	if err := c.getJSON(ctx, u, headers, &repo); err != nil {
		return "", err
	}
	if repo.ID == 0 {
		return "", errSkip
	}
	if repo.Parent == nil {
		return "", nil
	}
	return repo.Parent.HTMLURL, nil
}

func (c *Client) gitlabParent(ctx context.Context, r Repo, token string) (string, error) {
	headers := map[string]string{}
	if token != "" {
		headers["PRIVATE-TOKEN"] = token
	}
	var project struct {
		ID         int `json:"id"`
		ForkedFrom *struct {
			WebURL string `json:"web_url"`
		} `json:"forked_from_project"`
	}
	u := fmt.Sprintf("https://%s/api/v4/projects/%s", r.Host, url.PathEscape(r.Path))
	if err := c.getJSON(ctx, u, headers, &project); err != nil {
		return "", err
	}
	if project.ID == 0 {
		return "", errSkip
	}
	if project.ForkedFrom == nil {
		return "", nil
	}
	return project.ForkedFrom.WebURL, nil
}

func (c *Client) giteaParent(ctx context.Context, r Repo, token string) (string, error) {
	if strings.Count(r.Path, "/") != 1 {
		return "", errSkip
	}
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "token " + token
	}
	var repo struct {
		FullName string `json:"full_name"`
		Parent   *struct {
			HTMLURL string `json:"html_url"`
		} `json:"parent"`
	}
	u := fmt.Sprintf("https://%s/api/v1/repos/%s/%s", r.Host, url.PathEscape(r.Owner()), url.PathEscape(r.Name()))
	if err := c.getJSON(ctx, u, headers, &repo); err != nil {
		return "", err
	}
	if repo.FullName == "" {
		return "", errSkip
	}
	if repo.Parent == nil {
		return "", nil
	}
	return repo.Parent.HTMLURL, nil
}
