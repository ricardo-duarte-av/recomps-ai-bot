package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

type fakeEditor struct {
	mu       sync.Mutex
	allowed  bool
	signedIn []string
	edits    []store.Entry
	done     chan struct{}
}

func (f *fakeEditor) WebCanEdit(_ context.Context, _ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.allowed
}

func (f *fakeEditor) WebSignedIn(_ context.Context, userID string) {
	f.mu.Lock()
	f.signedIn = append(f.signedIn, userID)
	f.mu.Unlock()
	f.done <- struct{}{}
}

func (f *fakeEditor) WebEdited(_ context.Context, _ string, before, after store.Entry) {
	f.mu.Lock()
	f.edits = append(f.edits, before, after)
	f.mu.Unlock()
	f.done <- struct{}{}
}

const testRepo = "https://github.com/pret/pokeemerald"

func TestEditing(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Add(ctx, store.Entry{RepoURL: testRepo, Games: []store.GameRef{{Game: "Pokémon Emerald", OriginalSystem: "Game Boy Advance"}},
		Kind: "decomp", OSes: []string{"windows"}}, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	ed := &fakeEditor{allowed: true, done: make(chan struct{}, 10)}
	s, err := New(st, zerolog.Nop(), "T", Options{PublicURL: "https://recomps.example.org/", Editor: ed})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}

	call := func(method, path, body string, headers ...string) (int, string) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	edit := `{"repo_url":"` + testRepo + `","kind":"decomp","games":[{"game":" Pokémon  Emerald Version ","original_system":"GBA"}],"oses":["windows","linux"],"extra":"File: https://x.org/f\r\n"}`

	// Signed out: can't read entries for editing or save.
	if code, _ := call("GET", "/api/entry?url="+testRepo, ""); code != 401 {
		t.Errorf("signed-out entry: %d", code)
	}
	if code, _ := call("POST", "/api/entry", edit); code != 401 {
		t.Errorf("signed-out edit: %d", code)
	}
	if code, body := call("GET", "/api/me", ""); code != 200 || body != "{\"editing\":true}\n" {
		t.Errorf("me = %d %s", code, body)
	}

	token, _ := st.CreateLoginToken(ctx, "@mod:x")
	// A login without JSON, or from another site, is refused.
	if code, _ := call("POST", "/api/login", ""); code != 415 {
		t.Errorf("login without JSON: %d", code)
	}
	if code, _ := call("POST", "/api/login", `{"token":"`+token+`"}`, "Origin", "https://evil.example"); code != 403 {
		t.Errorf("cross-site login: %d", code)
	}
	if code, body := call("POST", "/api/login", `{"token":"`+token+`"}`, "Origin", "https://recomps.example.org"); code != 200 || !strings.Contains(body, "@mod:x") {
		t.Fatalf("login = %d %s", code, body)
	}
	<-ed.done
	if code, _ := call("POST", "/api/login", `{"token":"`+token+`"}`); code != 401 {
		t.Errorf("second login with the same link: %d", code)
	}
	if code, body := call("GET", "/api/me", ""); code != 200 || !strings.Contains(body, `"user":"@mod:x"`) {
		t.Errorf("me = %d %s", code, body)
	}

	code, body := call("GET", "/api/entry?url="+testRepo, "")
	if code != 200 || !strings.Contains(body, `"oses":["windows"]`) || !strings.Contains(body, `"id":"3ds"`) {
		t.Errorf("entry = %d %s", code, body)
	}
	for _, bad := range []string{
		`{"repo_url":"` + testRepo + `","kind":"nope","games":[{"game":"a","original_system":"b"}],"oses":["linux"]}`,
		`{"repo_url":"` + testRepo + `","kind":"decomp","games":[],"oses":["linux"]}`,
		`{"repo_url":"` + testRepo + `","kind":"decomp","games":[{"game":"","original_system":"b"}],"oses":["linux"]}`,
		`{"repo_url":"` + testRepo + `","kind":"decomp","games":[{"game":"a","original_system":"b"}],"oses":["amiga"]}`,
		`{"repo_url":"` + testRepo + `","kind":"decomp","games":[{"game":"a","original_system":"b"}],"oses":[]}`,
	} {
		if code, body := call("POST", "/api/entry", bad); code != 400 {
			t.Errorf("bad edit %s: %d %s", bad, code, body)
		}
	}
	if code, _ := call("POST", "/api/entry", strings.Replace(edit, testRepo, "https://github.com/no/pe", 1)); code != 404 {
		t.Errorf("edit of a missing repo: %d", code)
	}

	if code, body := call("POST", "/api/entry", edit); code != 200 {
		t.Fatalf("edit = %d %s", code, body)
	}
	<-ed.done
	got, _ := st.GetByRepo(ctx, testRepo)
	if got.Games[0].Game != "Pokémon Emerald Version" || got.Games[0].OriginalSystem != "Game Boy Advance" ||
		strings.Join(got.OSes, ",") != "windows,linux" || got.Extra != "File: https://x.org/f" {
		t.Errorf("after edit: %+v", got)
	}
	if len(ed.edits) != 2 || ed.edits[0].Games[0].Game != "Pokémon Emerald" || ed.edits[1].Games[0].Game != "Pokémon Emerald Version" {
		t.Errorf("editor told %+v", ed.edits)
	}

	// No longer a moderator: refused.
	ed.mu.Lock()
	ed.allowed = false
	ed.mu.Unlock()
	if code, _ := call("POST", "/api/entry", edit); code != 403 {
		t.Errorf("edit by a non-moderator: %d", code)
	}

	if code, _ := call("POST", "/api/logout", "{}"); code != 200 {
		t.Errorf("logout: %d", code)
	}
	if code, _ := call("GET", "/api/entry?url="+testRepo, ""); code != 401 {
		t.Errorf("entry after logout: %d", code)
	}
}

func TestReadOnly(t *testing.T) {
	srv := newTestServer(t)
	resp, body := get(t, srv.URL+"/api/me", false)
	var me map[string]any
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &me) != nil || me["editing"] != false {
		t.Errorf("me = %d %s", resp.StatusCode, body)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/login", strings.NewReader(`{"token":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 404 {
		t.Errorf("login on a read-only page: %d", r.StatusCode)
	}
}
