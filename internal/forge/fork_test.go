package forge

import (
	"context"
	"net/http"
	"testing"
)

func forkParent(t *testing.T, c *Client, url string) (string, bool) {
	t.Helper()
	r, err := c.ParseRepo(url)
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := c.ForkParent(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return p.URL(), ok
}

func TestForkParentGitea(t *testing.T) {
	mux := http.NewServeMux()
	var host string
	mux.HandleFunc("/api/v1/repos/Fork/Repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"full_name":"Fork/Repo","fork":true,"parent":{"full_name":"Orig/Repo","html_url":"https://` + host + `/Orig/Repo"}}`))
	})
	mux.HandleFunc("/api/v1/repos/Orig/Repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"full_name":"Orig/Repo","fork":false,"parent":null}`))
	})
	c, h := newTestForge(t, mux)
	host = h
	if got, ok := forkParent(t, c, "https://"+host+"/Fork/Repo"); !ok || got != "https://"+host+"/orig/repo" {
		t.Errorf("got %q, %v", got, ok)
	}
	if got, ok := forkParent(t, c, "https://"+host+"/Orig/Repo"); ok {
		t.Errorf("not a fork, got %q", got)
	}
}

func TestForkParentGitLab(t *testing.T) {
	mux := http.NewServeMux()
	var host string
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fsub%2Frepo" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":42,"forked_from_project":{"id":7,"web_url":"https://` + host + `/upstream/repo"}}`))
	})
	c, h := newTestForge(t, mux)
	host = h
	if got, ok := forkParent(t, c, "https://"+host+"/group/sub/repo"); !ok || got != "https://"+host+"/upstream/repo" {
		t.Errorf("got %q, %v", got, ok)
	}
}

func TestForkParentGitHubEnterprise(t *testing.T) {
	mux := http.NewServeMux()
	var host string
	mux.HandleFunc("/api/v3/repos/lunarlaurus/adams-ant-farm-recomp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":1,"fork":true,"parent":{"html_url":"https://` + host + `/Original/Repo"},"source":{"html_url":"https://` + host + `/Root/Repo"}}`))
	})
	c, h := newTestForge(t, mux)
	host = h
	c.hosts = map[string]Host{host: {Type: GitHub}}
	if got, ok := forkParent(t, c, "https://"+host+"/lunarlaurus/adams-ant-farm-recomp"); !ok || got != "https://"+host+"/original/repo" {
		t.Errorf("got %q, %v", got, ok)
	}
}
